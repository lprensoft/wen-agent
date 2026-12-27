package agent

import (
	"context"
	"fmt"
	"strings"

	"wen/internal/clock"
	"wen/internal/i18n"
	"wen/internal/llm"
	"wen/internal/plugin"
	"wen/internal/prompt"
	"wen/internal/session"
	"wen/internal/usage"
)

// EstimateHistoryTokens 估算一组消息的 token 总量（粗略值，供状态展示与预算裁剪）。
func EstimateHistoryTokens(msgs []llm.Message) int {
	total := 0
	for _, m := range msgs {
		total += estimateTokens(m)
	}
	return total
}

// EstimateStoredTokens 估算一段会话历史的 token 总量，会话注记不计入。
// 状态展示与压缩判据都该用它，别在调用处各自摊平一遍 StoredMessage。
func EstimateStoredTokens(stored []session.StoredMessage) int {
	return EstimateHistoryTokens(messagesOf(stored))
}

// messagesOf 剥掉存储层的附加字段，只留下消息本身。
// 会话注记不在其中：它从不发给模型，计进用量会让状态与压缩判据都虚高。
func messagesOf(stored []session.StoredMessage) []llm.Message {
	out := make([]llm.Message, 0, len(stored))
	for _, m := range stored {
		if m.Kind == session.KindNotice {
			continue
		}
		out = append(out, m.Message)
	}
	return out
}

// compactPromptZH 是压缩器的基础要求。
//
// 「用中文输出」那一条随语言换：摘要是 pinned 的、永不裁剪，一份语言不对的摘要会
// 一直留在上下文最前面，而且此后每次压缩都把它再抄一遍。
const compactPromptZH = `你是一个对话压缩器。请将下面的对话历史压缩成一份结构化摘要，要求：
- 保留：用户的核心诉求与目标、已确认的事实与结论、重要的工具调用及其关键结果、未完成的任务与待办事项
- 时间一律写成具体日期：原文里的「今天」「明天」「昨天」「下周」这类说法，按它所在的日界线（「（以下是 …… 的对话）」那一行）换算成日期再写，摘要里不要留下这些相对说法
- 未完成的待办要写清是哪一天说的、期限在哪一天；已经兑现或已经过期的，不要再写成待办
- 丢弃：寒暄客套、重复内容、已被后续纠正的失败中间过程
- 用中文输出，条理清晰、尽量精炼，直接输出摘要本身，不要额外说明
`

// compactExtrasHeader 引入插件追加的摘要要求。基础要求是按任务型对话写的（「寒暄客套」
// 被列为丢弃项），而角色扮演这类对话里关系性的内容恰恰长那个样子；追加项声明为优先，
// 与提示词注入「靠后的覆盖靠前的」是同一条约定。
const compactExtrasHeaderZH = "\n补充要求（与上面的要求冲突时以这里为准）：\n"

const compactHistoryHeaderZH = "\n对话历史：\n"

// buildCompactPrompt 拼出完整的压缩提示词：基础要求 + 插件追加的要求 + 历史正文。
func buildCompactPrompt(lang string, extras []string, history string) string {
	var b strings.Builder
	b.WriteString(prompt.T(lang, "prompt.core.compact", compactPromptZH))
	if len(extras) > 0 {
		b.WriteString(prompt.T(lang, "prompt.core.compact.extras", compactExtrasHeaderZH))
		for _, e := range extras {
			b.WriteString(e)
			b.WriteString("\n")
		}
	}
	b.WriteString(prompt.T(lang, "prompt.core.compact.history", compactHistoryHeaderZH))
	b.WriteString(history)
	return b.String()
}

// summaryPrefixZH 是摘要消息的开头，它会落盘、留在会话里。切换语言不重写已有的
// 摘要——那是当时的事实，改掉反而对不上摘要正文的语言。
const summaryPrefixZH = "以下是之前对话内容的压缩摘要：\n\n"

// summaryAnchorZH 是摘要末尾的时间锚。摘要是 pinned 的、永不参与裁剪，因此它里面的
// 时段描述会一直留在上下文里；不带锚的话，那些描述会被当成「现在」。
const summaryAnchorZH = "\n\n（以上对话发生在 %s 之前）"

// minSummarizeTokens 以下的分组不单独调模型生成摘要，原文原样保留。
// 一两轮对话的摘要信息量不会超过原文，却要付一次真实的模型调用。
const minSummarizeTokens = 1500

// groupSeparator 在流式播放多组摘要时插入，避免它们在界面上糊成一段。
const groupSeparator = "\n\n———\n\n"

// Compact 将 session 历史压缩为摘要消息。
// 摘要生成过程通过 emit 以 delta 事件流式发布，结束时发布 done 或 error。
// 与对话轮次共用轮次锁：压缩的 Replace 与并发轮次的 Append 竞态会丢消息。
func (a *Agent) Compact(ctx context.Context, sessionID string, emit func(Event)) {
	l := a.turnLock(sessionID)
	l.Lock()
	defer a.unlockTurn(ctx, l, sessionID)
	primary, helper, _, opts := a.snapshot()
	if err := a.compact(ctx, primary, helper, opts, sessionID, emit); err != nil {
		emit(Event{Type: EventError, Error: err.Error()})
		return
	}
	emit(Event{Type: EventDone})
}

// CompactTurn 供插件以编程方式压缩会话（经 InitContext.Compact 暴露）。
// 与 RunTurn 相同的不排队语义：会话忙时立即返回 plugin.ErrSessionBusy。
func (a *Agent) CompactTurn(ctx context.Context, sessionID string) error {
	l := a.turnLock(sessionID)
	if !l.TryLock() {
		return plugin.ErrSessionBusy
	}
	defer a.unlockTurn(ctx, l, sessionID)
	primary, helper, _, opts := a.snapshot()
	return a.compact(ctx, primary, helper, opts, sessionID, func(Event) {})
}

// scopeGroup 是历史中属于同一可见域的一段消息。
type scopeGroup struct {
	tag  string
	msgs []session.StoredMessage
	est  int // 该组的估算 token 量
}

// groupByTag 按可见域标签分组，组内保持原顺序。
//
// 组序按标签「最后一次出现」升序：当前活跃的可见域因此排在最后，压缩之后
// 「最后一条带标签消息」仍然指向它，依靠历史推导可见域状态的插件不会因压缩而反转。
func groupByTag(history []session.StoredMessage) []scopeGroup {
	idx := map[string]int{} // 标签 -> 在 groups 中的位置
	var groups []scopeGroup
	lastSeen := map[string]int{}
	for i, m := range history {
		g, ok := idx[m.Tag]
		if !ok {
			idx[m.Tag] = len(groups)
			g = len(groups)
			groups = append(groups, scopeGroup{tag: m.Tag})
		}
		groups[g].msgs = append(groups[g].msgs, m)
		if m.Kind != session.KindNotice {
			groups[g].est += estimateTokens(m.Message) // 注记不占上下文，不进压缩判据
		}
		lastSeen[m.Tag] = i
	}
	// 按最后出现位置排序
	for i := 1; i < len(groups); i++ {
		for j := i; j > 0 && lastSeen[groups[j-1].tag] > lastSeen[groups[j].tag]; j-- {
			groups[j-1], groups[j] = groups[j], groups[j-1]
		}
	}
	return groups
}

// largestGroup 返回估算 token 最多的分组下标。
func largestGroup(groups []scopeGroup) int {
	best := 0
	for i, g := range groups {
		if g.est > groups[best].est {
			best = i
		}
	}
	return best
}

// scopeForTag 构造「只读该标签与共享内容、写入该标签」的可见域，供压缩期间的插件回调
// 使用（决定归档落哪个目录、提炼出的记忆写哪个库）。这里是收紧的：提炼某个可见域的
// 记忆时，不该把别的可见域的内容混进去。
func scopeForTag(tag string) plugin.Scope {
	if tag == "" {
		return plugin.Scope{}
	}
	return plugin.Scope{Write: tag, Read: []string{tag}}
}

func (a *Agent) compact(ctx context.Context, primary []ModelTarget, helper *ModelTarget, opts Options, sessionID string, emit func(Event)) error {
	_, history, err := a.store.Get(sessionID)
	if err != nil {
		return fmt.Errorf("load session: %w", err)
	}
	if len(history) == 0 {
		return fmt.Errorf("%s", i18n.T(a.opts.Lang, "agent.compact.err.empty", "会话为空，无需压缩"))
	}

	groups := groupByTag(history)
	// 无论体量如何，token 最多的那一组必须真的被压缩：否则上下文已超阈值却什么都没减少，
	// 自动压缩会在其后的每一轮空转重试，每次还白付一次模型调用。
	biggest := largestGroup(groups)

	summaryTargets := prependTarget(helper, primary)
	out := make([]session.StoredMessage, 0, len(history))
	emitted := false
	for i, g := range groups {
		if i != biggest && g.est < minSummarizeTokens {
			// 原样保留（整组保留，tool 配对不受影响）。也不广播 OnCompact：
			// 原文没有丢失，不存在「信息即将消失」的时机。
			out = append(out, g.msgs...)
			continue
		}
		if emitted {
			emit(Event{Type: EventDelta, Content: groupSeparator})
		}
		// 本组的可见域进 ctx：插件据此决定归档落哪个目录、记忆写哪个库、摘要该守哪些要求
		gctx := plugin.WithScope(ctx, scopeForTag(g.tag))
		// 每组只征询一次插件、读取一次附件。所有候选共享实际发送的消息。
		extras := a.plugins.CompactPrompts(gctx)
		images, labels, retained, files, media := a.summaryMedia(sessionID, opts.Lang, g.msgs)
		promptText := buildCompactPrompt(opts.Lang, extras, serializeHistoryWithLabels(opts.Lang, g.msgs, labels))
		if len(images) > 0 {
			promptText += "\n\n" + prompt.T(opts.Lang, "prompt.core.compact.images",
				"随本条消息附带的图片，按历史里图片编号的先后顺序给出。")
		}

		input := llm.Message{Role: llm.RoleUser, Content: promptText, Images: images}
		targets := compactTargets(opts.Lang, summaryTargets, primary, helper, estimateTokens(input))
		summary, err := a.summarize(ctx, targets, opts, input, emit)
		if err != nil {
			return err
		}
		emitted = true

		// 历史即将被物理删除，先广播给插件（可借此归档），其注记随摘要一并留在会话里
		notes := a.plugins.NotifyCompact(gctx, plugin.CompactEvent{
			SessionID: sessionID,
			Scope:     g.tag,
			History:   messagesOf(g.msgs),
			Summary:   summary,
		})
		// 摘要是 pinned 的、永不参与裁剪，因此它里面的时段描述会一直留在上下文里。
		// 不带时间锚的话，那些描述会被当成「现在」，压缩越多这种错位越顽固。
		now := clock.Now(ctx)
		content := prompt.T(opts.Lang, "prompt.core.summary_prefix", summaryPrefixZH) + summary +
			prompt.Tf(opts.Lang, "prompt.core.summary_anchor", summaryAnchorZH, formatNow(opts.Lang, now))
		if len(notes) > 0 {
			content += "\n\n" + strings.Join(notes, "\n")
		}
		// 文件正文已经被摘要吸收，只把引用留在摘要消息上；否则每轮都会为了
		// 保住路径而留下整段原文，压缩越跑越不降。
		out = append(out, session.StoredMessage{
			Message: llm.Message{Role: llm.RoleUser, Content: content, Files: files},
			Kind:    session.KindSummary,
			Tag:     g.tag,
			Media:   media,
			Audio:   summaryAudioRefs(g.msgs),
			TS:      now,
		})
		// 摘要预算装不下的图片，其原消息必须保留：图片里的信息还没有变成文字，
		// 随摘要一起删掉就等于永久丢失。这些消息排在摘要之后，下一轮仍能被模型看到。
		out = append(out, retained...)
	}

	if err := a.store.Replace(sessionID, out); err != nil {
		return err
	}
	// 旧的实测用量对应压缩前的上下文，清除以免误导
	_ = a.store.SetUsage(sessionID, nil)
	return nil
}

// compactTargets 在去重之后逐项过滤，防止窗口不足的辅助模型从备用链再次入选。
func compactTargets(lang string, candidates, primary []ModelTarget, helper *ModelTarget, promptTokens int) []ModelTarget {
	targets := make([]ModelTarget, 0, len(candidates))
	helperExcluded := false
	for i, t := range candidates {
		if t.Provider == nil {
			continue
		}
		if t.Options.ContextLength > 0 {
			budget := inputBudget(t.Options.ContextLength, t.Options.MaxTokens)
			if budget <= 0 || promptTokens > budget {
				if i == 0 && helper != nil && helper.Provider != nil {
					helperExcluded = true
					i18n.Logf(lang, "log.agent.compact_skip_helper", "agent: 辅助模型 %s 的输入预算为 %d，本组估算为 %d，改用主模型压缩", targetLabel(t, i), budget, promptTokens)
				}
				continue
			}
		}
		targets = append(targets, t)
	}
	if len(targets) > 0 {
		return targets
	}
	if !helperExcluded {
		return primary
	}
	// 估算可能偏高，仍给主链一次机会，但不从备用项重新引入已排除的辅助模型。
	for _, t := range primary {
		if !sameTarget(t, *helper) {
			targets = append(targets, t)
		}
	}
	if len(targets) == 0 && len(primary) > 0 {
		// 唯一的主模型也兼任辅助模型。
		return primary[:1]
	}
	return targets
}

// summarize 让模型把一组消息压成一段摘要，过程以 delta 事件流式发布。
// 与对话轮次相同：只有尚未输出摘要增量时才切换到备用模型。
func (a *Agent) summarize(ctx context.Context, targets []ModelTarget, opts Options, input llm.Message, emit func(Event)) (string, error) {
	var lastErr error
	for i, t := range targets {
		if t.Provider == nil {
			continue
		}
		// 压缩也花真钱，与轮次同一道闸门。前台（手动压缩、自动压缩都在用户眼前）
		// 按交互判定：skip_background 策略下不该把这次拦住。压缩没有「中途」：
		// 被拦时这一轮什么都没做，发起方可以安全回滚。
		if err := a.budgetBlocked(ctx, plugin.IsInteractive(ctx), false); err != nil {
			return "", err
		}
		summary, u, emitted, err := a.summarizeOne(ctx, t.Provider, withTargetOptions(opts, t.Options), input, emit)
		if err == nil {
			// 压缩也是真实花钱的调用，记在真正成功的那一项上。
			a.recordUsage(ctx, usage.KindCompact, t.ProviderName, t.Options.Model, u)
			return summary, nil
		}
		// 失败前已经拿到实测用量时也要入账：这次压缩请求同样花了钱。
		a.recordUsage(ctx, usage.KindCompact, t.ProviderName, t.Options.Model, u)
		lastErr = err
		if !llm.IsTransientError(err) || ctx.Err() != nil || emitted {
			return "", err
		}
		if i+1 < len(targets) {
			i18n.Logf(opts.Lang, "log.agent.fallback", "agent: %s 调用失败，改用 %s：%v",
				targetLabel(t, i), targetLabel(targets[i+1], i+1), err)
		}
	}
	if lastErr == nil {
		lastErr = fmt.Errorf("%s", i18n.T(opts.Lang, "agent.err.no_model_target", "没有可用的模型"))
	}
	return "", lastErr
}

func (a *Agent) summarizeOne(ctx context.Context, provider llm.Provider, opts Options, input llm.Message, emit func(Event)) (string, *llm.Usage, bool, error) {
	events, err := provider.ChatStream(ctx, llm.ChatRequest{
		Model:       opts.Model,
		Messages:    []llm.Message{input},
		Temperature: opts.Temperature,
		MaxTokens:   opts.MaxTokens,
		Thinking:    "off", // 压缩追求速度，不启用思考
	})
	if err != nil {
		return "", nil, false, err
	}
	var summary strings.Builder
	var u *llm.Usage
	emitted := false
	for ev := range events {
		switch ev.Type {
		case llm.EventContentDelta:
			emitted = true
			summary.WriteString(ev.Content)
			emit(Event{Type: EventDelta, Content: ev.Content})
		case llm.EventUsage:
			u = ev.Usage
		case llm.EventError:
			return "", u, emitted, ev.Err
		}
	}
	if err := ctx.Err(); err != nil {
		return "", u, emitted, err
	}
	if strings.TrimSpace(summary.String()) == "" {
		return "", u, emitted, fmt.Errorf("%s", i18n.T(opts.Lang, "agent.compact.err.empty_summary", "摘要生成失败：模型返回为空"))
	}
	return summary.String(), u, emitted, nil
}

// serializeHistory 把消息序列化为可读文本，工具结果做截断避免超长。
//
// 日期翻篇处插一行日界线。消息的时间戳本来就落了盘，此前一条都没交给压缩器——
// 它看到的是一堵没有任何时间信息的对话墙，于是原文里的「明天」只能原样抄进摘要。
// 而摘要是 pinned 的、永不裁剪，一条不带日期的待办就此永久留在上下文最前面，
// 每天以同样的措辞重新出现。要求摘要写绝对日期，前提是先把日期给它。
// 一次性输入（心跳提示词等）不进摘要：它们是机器注入的模板文案，不是对话内容。
func serializeHistory(lang string, msgs []session.StoredMessage) string {
	return serializeHistoryWithLabels(lang, msgs, nil)
}

// summaryMedia 选出随摘要请求一起发送的图片，并给历史里的每张图一个编号标签。
// 图片是随机文件名，只给名字对模型没有意义；按出现顺序编号、随请求附带原图，
// 摘要才能把「那张图里有什么」写进去。超出数量或总字节预算的图明确标成未附带，
// 不假装它们已经被看过。
//
// 文件不随摘要请求发送，但文件引用要跟着摘要消息留下：正文被摘要吸收后，
// 引用仍然能解析出路径，模型不会失去访问线索。只把引用搬过去、不保留整段
// 原文——否则带附件的历史永远压不下去，每轮都会重新触发压缩。
//
// 助手发出去的图片同理：它不进模型请求，但引用要留下，否则压缩一次那些照片
// 就从会话里消失了（文件还在磁盘上，只是没人指得到）。
func (a *Agent) summaryMedia(sessionID, lang string, msgs []session.StoredMessage) ([]llm.ImagePart, map[string]string, []session.StoredMessage, []llm.FilePart, []llm.ImagePart) {
	const maxImages = 8
	const maxBytes = 10 << 20
	labels := map[string]string{}
	omitted := map[string]bool{}
	var out []llm.ImagePart
	total := 0
	n := 0
	for _, m := range msgs {
		for _, img := range m.Images {
			n++
			ref := fmt.Sprintf("#%d", n)
			if len(out) >= maxImages || total+img.Size > maxBytes {
				labels[img.Name] = ref + prompt.T(lang, "prompt.core.compact.image_omitted", "，未随摘要附带")
				omitted[img.Name] = true
				continue
			}
			data, err := a.store.ReadImage(sessionID, img.Name)
			if err != nil {
				i18n.Logf(lang, "log.agent.image_load_failed", "agent: 读取聊天图片 %s 失败（已跳过）: %v", img.Name, err)
				labels[img.Name] = ref + prompt.T(lang, "prompt.core.compact.image_omitted", "，未随摘要附带")
				continue
			}
			if len(out) >= maxImages || total+len(data) > maxBytes {
				labels[img.Name] = ref + prompt.T(lang, "prompt.core.compact.image_omitted", "，未随摘要附带")
				omitted[img.Name] = true
				continue
			}
			img.Data = data
			out = append(out, img)
			total += len(data)
			labels[img.Name] = ref + prompt.T(lang, "prompt.core.compact.image_attached", "，已随摘要附带")
		}
	}
	// 只有预算装不下的图片需要保留整条消息；文件改成只搬引用。
	retain := make(map[int]bool)
	for i, m := range msgs {
		for _, img := range m.Images {
			if omitted[img.Name] {
				retain[i] = true
				break
			}
		}
	}
	var retained []session.StoredMessage
	var files []llm.FilePart
	var media []llm.ImagePart
	seenFile := make(map[string]bool)
	seenMedia := make(map[string]bool)
	for i, m := range msgs {
		if retain[i] {
			retained = append(retained, m)
			continue
		}
		for _, f := range m.Files {
			key := f.Stored
			if key == "" {
				key = f.Name + "\x00" + f.MediaType
			}
			if seenFile[key] {
				continue
			}
			seenFile[key] = true
			files = append(files, f)
		}
		for _, img := range m.Media {
			if img.Name == "" || seenMedia[img.Name] {
				continue
			}
			seenMedia[img.Name] = true
			media = append(media, img)
		}
	}
	return out, labels, retained, files, media
}

// summaryAudioRefs 把被压缩掉的助手消息里的出站语音引用搬到摘要消息上，
// 避免压缩一次语音气泡就从会话里消失。引用不进模型上下文。
func summaryAudioRefs(msgs []session.StoredMessage) []llm.FilePart {
	var out []llm.FilePart
	seen := make(map[string]bool)
	for _, m := range msgs {
		for _, f := range m.Audio {
			key := f.Stored
			if key == "" {
				key = f.Name
			}
			if key == "" || seen[key] {
				continue
			}
			seen[key] = true
			out = append(out, f)
		}
	}
	return out
}

func serializeHistoryWithLabels(lang string, msgs []session.StoredMessage, labels map[string]string) string {
	var b strings.Builder
	var day string
	for _, m := range msgs {
		if m.Kind == session.KindEphemeral || m.Kind == session.KindNotice {
			continue
		}
		if !m.TS.IsZero() {
			if d := m.TS.Format("2006-01-02"); d != day {
				day = d
				fmt.Fprintln(&b, dayMark(lang, m.TS))
			}
		}
		switch m.Role {
		case llm.RoleUser:
			fmt.Fprintf(&b, prompt.T(lang, "prompt.core.transcript.user", "用户: %s\n"), m.Content)
			for _, img := range m.Images {
				if label, ok := labels[img.Name]; ok {
					fmt.Fprintf(&b, prompt.T(lang, "prompt.core.transcript.image_labeled", "[图片 %s]\n"), label)
					continue
				}
				fmt.Fprintf(&b, prompt.T(lang, "prompt.core.transcript.image", "[图片: %s]\n"), img.Name)
			}
			for _, f := range m.Files {
				fmt.Fprintf(&b, prompt.T(lang, "prompt.core.transcript.file", "[文件: %s（%s）]\n"),
					f.Name, humanFileSize(f.Size))
			}
		case llm.RoleAssistant:
			if m.Content != "" {
				fmt.Fprintf(&b, prompt.T(lang, "prompt.core.transcript.assistant", "助手: %s\n"), m.Content)
			}
			for _, tc := range m.ToolCalls {
				fmt.Fprintf(&b, prompt.T(lang, "prompt.core.transcript.tool_call", "[助手调用工具 %s，参数 %s]\n"),
					tc.Name, truncateRunes(lang, string(tc.Arguments), 200))
			}
		case llm.RoleTool:
			fmt.Fprintf(&b, prompt.T(lang, "prompt.core.transcript.tool_result", "[工具结果] %s\n"),
				truncateRunes(lang, m.Content, 500))
		}
	}
	return b.String()
}

func truncateRunes(lang, s string, max int) string {
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	return string(r[:max]) + prompt.T(lang, "prompt.core.compact.truncated", "…(截断)")
}
