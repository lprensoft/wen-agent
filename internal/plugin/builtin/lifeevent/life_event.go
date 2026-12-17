// Package lifeevent 是「生活事件发生器」：让角色的一天里有来自外部的输入——
// 朋友主动找她、家里来电话、同事临时叫她吃饭——而不是完全自导自演。
//
// 它搭在心跳轮次上：不自己起循环、不单独醒模型。心跳醒来时这一轮本来就要带上下文
// 与工具跑一次，代码只在那一刻按间隔与概率判断「这次要不要有件外部的事」，有就把
// 事情的性质交给模型，让模型在同一轮里想定细节、用 record_life_event 记下，并顺手
// 用既有工具应对。心跳关闭、暂停或睡着时自然没有事件；恢复后下一拍接着判断。
//
// 事件**不**直接写进别人的库。落点（人物近况、日程、现场）由角色自己在那一轮里
// 用既有工具记，插件之间不产生写依赖——这是本项目对插件间依赖的硬约定：只读、
// 接口窄到只答一个问题、双方用 Requires 绑定（见 people.Lookup）。
package lifeevent

import (
	"context"
	"fmt"
	"hash/fnv"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"wen/internal/availability"
	"wen/internal/clock"
	"wen/internal/cue"
	"wen/internal/i18n"
	"wen/internal/plugin"
	"wen/internal/prompt"
)

const (
	pluginName = "life_event"

	// heartbeatOrigin 是心跳插件发起轮次时登记的来源名（heartbeat 插件的 Name）。
	// 软耦合：这里只认这个名字，不引用心跳插件的任何类型；心跳不在了就自然没有事件。
	heartbeatOrigin = "heartbeat"

	defaultIntervalMinutes = 120
	defaultChance          = 50
	defaultDailyCap        = 3

	// windowStartHour / windowEndHour 是可能发生外部输入的时段（本地时间）。
	// 夜里不打扰：那时候该发生的事由日程与睡眠状态管，不由这里管。
	windowStartHour = 8
	windowEndHour   = 23

	// startupDelay 是刚启动后的缓冲：多半有人正要说话，那时不该有事件找上门。
	startupDelay = 10 * time.Minute

	// cueTTL 是「刚才那件事」这条开口理由的有效期。过了就该算了——两小时后
	// 再提「刚才」已经不成立。
	cueTTL = 2 * time.Hour

	// inflightTTL 是一件事从定下性质到轮次收尾的时限。心跳轮次的超时是十分钟，
	// 过时还没收尾就作罢，下一次心跳重新决定。
	inflightTTL = 10 * time.Minute

	// recentWindow 是注入「最近发生的事」时往回看多久。
	recentWindow = 6 * time.Hour

	// maxInjected 一次最多注入几条。
	maxInjected = 3

	// eventRetentionDays 是事件表按日期保留的天数：够「她的一天」回看一段日子，
	// 又不会让 state.json 随日子无限长下去。
	eventRetentionDays = 90

	// maxKept 落盘时最多保留多少条旧事件，兜住一天多件时的总条数。
	maxKept = 600

	// maxTextRunes 事件正文最多留多少字。
	maxTextRunes = 120

	// chatQuiet 是「对方最近来过」的静音时长：这么久内有人跟她说话，
	// 就不要把她叫走——那正是「你正在跟她聊，她却被朋友叫走」的那一幕。
	chatQuiet = 15 * time.Minute

	// cueSource 是本插件在开口理由公告板上的来源名。
	cueSource = pluginName
)

// kinds 是外部输入的几种性质。落盘用中文规范形式，模型看到的是按语言给的候选。
var kinds = prompt.NewEnum(
	prompt.Text("prompt.life_event.kind.friend", "朋友的消息"),
	prompt.Text("prompt.life_event.kind.call", "一通电话"),
	prompt.Text("prompt.life_event.kind.invite", "临时找上门的邀约"),
	prompt.Text("prompt.life_event.kind.past", "旧关系冒头"),
	prompt.Text("prompt.life_event.kind.outside", "外面来的一件事"),
)

// Plugin 是生活事件发生器。
type Plugin struct {
	mu sync.RWMutex

	lang     string      // 进程语言，注入片段与状态行据此取用
	base     string      // 插件专属持久化目录
	clock    clock.Clock // 进程时钟；评测时是手动时间线
	sessions plugin.SessionQuery

	interval time.Duration // 两次事之间的最短间隔
	chance   int           // 到点后真正发生的概率（百分比）
	dailyCap int           // 一天最多发生几件

	st state // 落盘的状态

	// inflight 是已经在心跳轮次里定了性质、等这一轮收尾才落盘的事，按会话分开：
	// 并发的心跳可能落在不同会话上，一件事只属于它那一个会话。只在内存里：
	// 进程重启后那一轮本来就没收尾。
	inflight map[string]*inflightEvent

	// saveMu 串行化落盘：取快照、写临时文件、替换文件是一件事，不能被两次保存插空。
	saveMu sync.Mutex
}

// inflightEvent 是正在进行的一件事：这一轮里模型用 record_life_event 写下经过，
// 轮次成功结束才提交进事件表并推进排期。
type inflightEvent struct {
	ev       Event
	text     string
	recorded bool
	// active 表示本轮 TurnPrompt 确实把它注入给了模型。只有 active 的事件才在
	// 轮次收尾时提交——一轮没带上事件的心跳不该把上一轮失败留下的记录顺手收尾。
	active bool
	// activeAt 是激活的时刻，用来把激活状态绑定到具体轮次：收尾时的轮次开始时刻
	// 必须不晚于它，否则说明是上一轮残留的激活（如插件被禁用后重新启用），不能提交。
	activeAt time.Time
}

// New 建一个生活事件插件。
func New() *Plugin {
	return &Plugin{inflight: map[string]*inflightEvent{}}
}

func (p *Plugin) Name() string     { return pluginName }
func (p *Plugin) Category() string { return plugin.CategoryPersona }

func (p *Plugin) Description() string {
	return "生活事件：她的一天里会有来自外部的事——朋友的消息、家里来的电话、临时找上门的邀约；" +
		"随心跳轮次发生，同一轮里由角色决定发生了什么并应对"
}

// Requires 硬依赖 roleplay 与 people：没有人格就没有「她的一天」，没有人物清单
// 就无从让「朋友主动找她」。心跳不在依赖里：它是软耦合，心跳关着时事件自然不发生，
// 重新打开后恢复。
func (p *Plugin) Requires() []string { return []string{"roleplay", "people"} }

func (p *Plugin) ConfigFields() []plugin.ConfigField {
	return []plugin.ConfigField{
		{
			Key: "interval_minutes", Label: "两次事之间的最短间隔（分钟）", Type: plugin.FieldInt,
			Description: "外部输入之间至少隔这么久，实际节奏还受心跳限制：心跳关闭、暂停或睡着时不会有事件。" +
				"间隔太短会显得她的生活被随时打断，太长则一天里什么都没发生。",
			Default: defaultIntervalMinutes,
			Min:     plugin.IntPtr(30),
			Max:     plugin.IntPtr(720),
		},
		{
			Key: "chance", Label: "到点后真正发生的概率（%）", Type: plugin.FieldInt,
			Description: "每次心跳到点时按这个概率决定这件事是不是真的发生；没发生就再等下一轮。",
			Default:     defaultChance,
			Min:         plugin.IntPtr(5),
			Max:         plugin.IntPtr(100),
		},
		{
			Key: "daily_cap", Label: "一天最多发生几件", Type: plugin.FieldInt,
			Description: "一天里外部输入的件数上限。过了上限就等到第二天——这是防止生活变成任务的硬约束。",
			Default:     defaultDailyCap,
			Min:         plugin.IntPtr(1),
			Max:         plugin.IntPtr(12),
		},
	}
}

// Init 需要一个可写目录；没有则拒绝启用。可重入：SetConfig 会在运行时重新 Init，
// 此时可能有 in-flight 的 TurnPrompt / Execute 正在读这些字段，全部由 mu 保护。
// 不起循环：事件由心跳轮次驱动。
func (p *Plugin) Init(ictx plugin.InitContext, cfg map[string]any) error {
	if ictx.StateDir == "" {
		return fmt.Errorf("%s", i18n.T(ictx.Lang, "plugin.life_event.no_state_dir",
			"没有可用的持久化目录，无法保存生活事件"))
	}
	dir := ictx.StateDir
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}

	p.mu.Lock()
	// 同一状态目录的热重载接着内存里的最新状态：事件收尾可能已经更新内存、只是
	// 落盘还排在保存锁上，磁盘上的旧值不能把这次提交盖掉。换目录或重新启用才读盘。
	hot := ictx.Reload && p.base != "" && p.base == dir
	p.lang = ictx.Lang
	p.base = dir
	p.clock = ictx.Clock
	p.sessions = ictx.Sessions
	p.interval = time.Duration(plugin.CfgInt(cfg, "interval_minutes", defaultIntervalMinutes)) * time.Minute
	p.chance = plugin.CfgInt(cfg, "chance", defaultChance)
	p.dailyCap = plugin.CfgInt(cfg, "daily_cap", defaultDailyCap)
	if p.inflight == nil || !hot {
		// 停用后重新启用或换了状态目录：上一轮留下的内存记录不再可信（热重载则
		// 保留，运行中的那一轮还靠它收尾）。
		p.inflight = map[string]*inflightEvent{}
	}
	p.mu.Unlock()

	if !hot {
		p.loadState()
	}

	// 启动缓冲：刚起来的那十分钟多半有人正要说话，那时不该有事件找上门。热重载
	// 不是重新开始，不该把正在等的那一拍再往后推。
	now := p.nowTime()
	p.mu.Lock()
	p.recoverCapLocked(now)
	// 保留期在启动与重载时也生效：心跳长期关着、没有新事件时，过期记录不会
	// 因为 trimEvents 只在收尾调用而一直留在盘上。
	p.st.Events = trimEvents(p.st.Events, now)
	if !hot && (p.st.NextAt.IsZero() || p.st.NextAt.Before(now)) {
		p.st.NextAt = now.Add(startupDelay)
	}
	p.mu.Unlock()
	p.saveState()
	return nil
}

// Tools 提供 record_life_event：让模型在同一次心跳里记下事情的具体经过。
func (p *Plugin) Tools() []plugin.Tool { return []plugin.Tool{&recordTool{p: p}} }

// SystemPrompt 注入判据，全是静态内容。
func (p *Plugin) SystemPrompt() string { return guideFor(p.langOf()) }

// TurnPrompt 在心跳轮次里判断这次要不要有件外部的事；任何轮次都会带上最近发生
// 的事（按本轮可读域过滤）。
//
// 事件只搭在心跳上：别的轮次（前台对话、其他插件发起的轮次）不改排期，也不生成
// 事件——她正跟人说话时不该被一件凭空发生的事打断。
func (p *Plugin) TurnPrompt(ctx context.Context, ev plugin.TurnEvent) (string, error) {
	s := p.snapshot()
	now := clock.NowOr(ctx, p.nowTime)
	if plugin.TurnOriginFrom(ctx) == heartbeatOrigin {
		if block, ok := p.heartbeatBlock(ev, now, s.sessions); ok {
			return block, nil
		}
	}
	lines := recentLines(s.lang, s.st.Events, now, ev.Scope)
	if len(lines) == 0 {
		return "", nil
	}
	return stateHeaderFor(s.lang) + "\n" + strings.Join(lines, "\n"), nil
}

// heartbeatBlock 是心跳轮次里的判断。返回 true 表示这一轮要应对一件刚发生的事，
// 返回的块交给模型；返回 false 表示这一轮没有事件，由调用方退到最近发生的事。
//
// 成功在轮次收尾（OnTurnEnd）时落盘；失败时看这一轮有没有执行过工具：还没执行过
// 工具就连事情都没发生，下一拍按当时的状态重新判断；已经执行过工具的失败由
// OnTurnAbort 照样收尾，避免下一拍把同一件事再做一遍。收尾前旧事留着，避免重复生成。
func (p *Plugin) heartbeatBlock(ev plugin.TurnEvent, now time.Time, sessions plugin.SessionQuery) (string, bool) {
	p.mu.Lock()
	p.pruneInflightLocked(now, ev.SessionID)
	// 这一轮还没有确认投递：OnTurnEnd 只提交确实注入过的那一轮，避免一轮没带上
	// 事件的心跳把上次失败留下的记录顺手收尾。下面所有不注入的分支都保持 false。
	if inf := p.inflight[ev.SessionID]; inf != nil {
		inf.active = false
		inf.activeAt = time.Time{}
	}
	changed := p.recoverCapLocked(now)
	waiting := now.Before(p.st.NextAt)
	p.mu.Unlock()
	if changed {
		p.saveState()
	}
	if waiting {
		return "", false
	}

	// 「现在方不方便」与插件状态无关：夜里不发生，忙着不谈，正在跟人说话也别把她
	// 叫走。不满足时不动状态——下一拍心跳再判断，条件过去了就自然接上。
	// 重试一件没收尾的事也要走一遍这些条件：不能因为上一轮留下了 inflight 就
	// 绕过夜间静默、忙碌与每日上限。
	if !canDeliverNow(now, sessions) {
		return "", false
	}

	p.mu.Lock()
	// 从这里起的结果都要落盘：上限已满、概率未中、以及定下一件事。
	if p.st.dayCount(now) >= p.dailyCap {
		// 当天没有名额了：没收尾的那件事今天不会再发生，丢掉它，按上限排到次日。
		delete(p.inflight, ev.SessionID)
		p.st.LastCheck = now
		p.st.NextAt = windowStartOf(now.AddDate(0, 0, 1))
		p.st.WaitForDailyCap = true
		p.mu.Unlock()
		p.saveState()
		return "", false
	}
	// 先看这一轮是不是在接一件没收尾的事。同一会话、范围盖得住就沿用原来的性质，
	// 不重复掷骰、也不换一件——那一轮模型已经看见过它。
	if inf := p.inflight[ev.SessionID]; inf != nil {
		if inf.ev.Domain == ev.Scope.Write && ev.Scope.CoversRead(inf.ev.Read) {
			inf.active = true
			inf.activeAt = now
			// 上一轮模型可能已经记下经过，却在别的环节失败了：这一轮重新给出一整块
			// 判据，记过的文本留着，也允许它再记一次（工具按「这一轮还没记」判断）。
			inf.recorded = false
			e, lang := inf.ev, p.lang
			p.mu.Unlock()
			return eventBlock(lang, e), true
		}
		delete(p.inflight, ev.SessionID)
	}
	last := p.st.LastCheck
	if roll01(rollSeed(now, last, "chance")) >= float64(p.chance)/100 {
		p.st.LastCheck = now
		p.st.NextAt = clampToWindow(normalNextAt(now, last, p.interval))
		p.st.WaitForDailyCap = false
		p.mu.Unlock()
		p.saveState()
		return "", false
	}
	// 中签：只定性质，具体经过交给这一轮的模型去想定并记下。
	e := Event{
		ID:      eventID(now),
		At:      now,
		Kind:    pickKind(rollSeed(now, last, "kind")),
		Domain:  ev.Scope.Write,
		Session: ev.SessionID,
		Read:    cloneRead(ev.Scope.Read),
	}
	if p.inflight == nil {
		p.inflight = map[string]*inflightEvent{}
	}
	p.inflight[ev.SessionID] = &inflightEvent{ev: e, active: true, activeAt: now}
	lang := p.lang
	p.mu.Unlock()
	return eventBlock(lang, e), true
}

// OnTurnEnd 在轮次成功结束后收尾。心跳轮次里如果定下了一件事，就在这里把它落盘、
// 占掉当天的名额并推进下一次的排期；没有主动说出口（空回复且没发图）时投一条
// 开口理由，让下一拍心跳有机会提它。
//
// 本方法在轮次收尾的同步路径上被调用，必须快速返回。
func (p *Plugin) OnTurnEnd(ctx context.Context, ev plugin.TurnEndEvent) {
	if ev.Origin != heartbeatOrigin {
		return
	}
	now := ev.EndedAt
	if now.IsZero() {
		now = clock.NowOr(ctx, p.nowTime)
	}
	p.finishEvent(ev.SessionID, now, ev.FinalText, ev.HasMedia, ev.StartedAt)
}

// OnTurnAbort 处理心跳轮次中途失败：只有已经执行过工具的失败才算这件事已经发生。
// 工具可能已经更新过人物、日程，重试会把同一件事再做一遍；记下这一件并推进排期，
// 不再让下一拍重新要求模型记录和应对。还没执行过工具的失败保持未收尾，下一拍接着试。
func (p *Plugin) OnTurnAbort(ctx context.Context, ev plugin.TurnAbortEvent) {
	if ev.Origin != heartbeatOrigin {
		return
	}
	if !ev.ToolsRan {
		// 这一轮已经结束了，激活标记必须当场清掉：不清的话插件中途被禁用再启用时，
		// 残留的激活会让另一轮根本没有注入事件的心跳在收尾时把它提交掉。
		p.mu.Lock()
		if inf := p.inflight[ev.SessionID]; inf != nil {
			inf.active = false
			inf.activeAt = time.Time{}
		}
		p.mu.Unlock()
		return
	}
	now := ev.EndedAt
	if now.IsZero() {
		now = clock.NowOr(ctx, p.nowTime)
	}
	p.finishEvent(ev.SessionID, now, "", ev.HasMedia, ev.StartedAt)
}

// finishEvent 收尾这一轮确实注入过的未收尾事件：落盘、占掉当天的名额并推进下一次
// 的排期；没有主动说出口（空回复且没发图）时投一条开口理由，让下一拍心跳有机会
// 提它。
//
// 本方法在轮次收尾的同步路径上被调用，必须快速返回。
func (p *Plugin) finishEvent(sessionID string, now time.Time, finalText string, hasMedia bool, turnStarted time.Time) {
	p.mu.Lock()
	inf := p.inflight[sessionID]
	if inf == nil || !inf.active {
		p.mu.Unlock()
		return
	}
	if !activatedForTurn(inf, turnStarted, now) {
		// 激活不属于这一轮（插件被禁用后重新启用留下的旧激活）：丢掉，避免跨轮误提交。
		delete(p.inflight, sessionID)
		p.mu.Unlock()
		return
	}
	delete(p.inflight, sessionID)
	e := inf.ev
	e.Text = inf.text
	if e.Text == "" {
		i18n.Logf(p.lang, "log.life_event.no_text",
			"life_event: 模型没有记下事件的具体经过，事件以性质保存")
	}
	last := p.st.LastCheck
	p.st.LastEvent = e.At
	p.st.Events = append(p.st.Events, e)
	p.st.Events = trimEvents(p.st.Events, now)
	// 跨日要重新数：先按旧日期算今天已有的件数，再一起更新日期与计数。
	if p.st.Day != now.Format(dateLayout) {
		p.st.Day = now.Format(dateLayout)
		p.st.DayCount = 0
	}
	p.st.DayCount++
	// 排下一次：这一拍过去了，下一拍按间隔往后走。
	p.st.LastCheck = now
	p.st.NextAt = clampToWindow(normalNextAt(now, last, p.interval))
	p.st.WaitForDailyCap = false
	p.mu.Unlock()
	p.saveState()

	if strings.TrimSpace(finalText) == "" && !hasMedia {
		p.postCue(now, e)
	}
}

// trimEvents 丢掉超过保留期的事件，并兜住总条数上限。返回新切片而不是原地改写：
// 并发读取可能还持有旧数组，原地截断会撞上数据竞争。
func trimEvents(events []Event, now time.Time) []Event {
	cutoff := now.AddDate(0, 0, -eventRetentionDays)
	out := make([]Event, 0, len(events))
	for _, ev := range events {
		if !ev.At.IsZero() && ev.At.Before(cutoff) {
			continue
		}
		out = append(out, ev)
	}
	if len(out) > maxKept {
		out = out[len(out)-maxKept:]
	}
	return out
}

// activatedForTurn 判断 inflight 的激活是否属于这一轮：轮次开始时刻已知时，
// 激活必须发生在这轮开始之后；没带轮次时刻的调用退回按时效判断。
func activatedForTurn(inf *inflightEvent, turnStarted, now time.Time) bool {
	if inf == nil || !inf.active {
		return false
	}
	if turnStarted.IsZero() {
		return !inf.activeAt.IsZero() && now.Sub(inf.activeAt) <= inflightTTL
	}
	return !inf.activeAt.Before(turnStarted)
}

// StatusLines 报一行今天有几件事。没有事件就不报——「一切如常」不值得占一行。
func (p *Plugin) StatusLines(lang string) []string {
	s := p.snapshot()
	now := p.nowTime()
	n := s.st.dayCount(now)
	if n == 0 {
		return nil
	}
	latest := ""
	if len(s.st.Events) > 0 {
		latest = kinds.For(lang, s.st.Events[len(s.st.Events)-1].Kind)
	}
	return []string{i18n.Tf(lang, "plugin.life_event.status.line", "🕊 生活：今天 %d 件事（最近：%s）", n, latest)}
}

// postCue 投一条开口理由：这件事已经发生，但角色没有主动说出口。
// 理由带过期时刻——过了有效期就该算了。
func (p *Plugin) postCue(now time.Time, ev Event) {
	lang := p.langOf()
	text := ""
	var sourceScope *plugin.Scope
	if ev.Text != "" {
		sourceScope = &plugin.Scope{Write: ev.Domain, Read: ev.Read}
		text = prompt.Tf(lang, "prompt.life_event.cue", "刚才%s：%s", kinds.For(lang, ev.Kind), ev.Text)
	} else {
		text = prompt.Tf(lang, "prompt.life_event.cue.bare", "刚才有件事：%s", kinds.For(lang, ev.Kind))
	}
	cue.Post(cue.Cue{
		Source:      cueSource,
		Key:         ev.ID,
		Domain:      ev.Domain,
		Text:        text,
		Expire:      now.Add(cueTTL),
		SourceScope: sourceScope,
	})
}

// ---------- 排期 ----------

// recoverCapLocked 处理「当天重新有了名额」：日上限被调高后，昨天按上限推到
// 明天的排期应恢复到常规间隔。跨日就清掉这个标记。返回是否改动了状态。
func (p *Plugin) recoverCapLocked(now time.Time) bool {
	if !p.st.WaitForDailyCap {
		return false
	}
	if p.st.Day != now.Format(dateLayout) {
		p.st.WaitForDailyCap = false
		return true
	}
	if p.st.dayCount(now) >= p.dailyCap {
		return false
	}
	next := clampToWindow(normalNextAt(now, p.st.LastCheck, p.interval))
	if p.st.NextAt.IsZero() || next.Before(p.st.NextAt) {
		p.st.NextAt = next
	}
	p.st.WaitForDailyCap = false
	return true
}

// pruneInflightLocked 丢掉这个会话过时的未收尾事件：那一轮早已没有收尾，留着只会
// 挡住新判断。只看当前会话：别的会话的轮次可能仍在进行，不该被这里顺手删掉。
func (p *Plugin) pruneInflightLocked(now time.Time, sessionID string) {
	inf := p.inflight[sessionID]
	if inf != nil && now.Sub(inf.ev.At) > inflightTTL {
		delete(p.inflight, sessionID)
	}
}

// normalNextAt 的抖动只往后推，保留配置承诺的最短间隔。
func normalNextAt(now, lastCheck time.Time, interval time.Duration) time.Time {
	jitter := 0.5 * roll01(rollSeed(now, lastCheck, "jitter"))
	return now.Add(interval + time.Duration(float64(interval)*jitter))
}

// inWindow 判断此刻是否可能发生外部输入。
func inWindow(now time.Time) bool {
	h := now.Hour()
	return h >= windowStartHour && h < windowEndHour
}

// windowStartOf 给出某一天窗口开始的那一刻。
func windowStartOf(day time.Time) time.Time {
	return time.Date(day.Year(), day.Month(), day.Day(), windowStartHour, 0, 0, 0, day.Location())
}

// clampToWindow 把时刻挪进允许发生的时段：太早推到当天窗口开始，太晚推到第二天。
func clampToWindow(t time.Time) time.Time {
	start := windowStartOf(t)
	end := time.Date(t.Year(), t.Month(), t.Day(), windowEndHour, 0, 0, 0, t.Location())
	switch {
	case t.Before(start):
		return start
	case !t.Before(end):
		return windowStartOf(t.AddDate(0, 0, 1))
	}
	return t
}

// ---------- 小工具 ----------

// settings 是一次调用期间使用的配置快照。
type settings struct {
	lang     string
	sessions plugin.SessionQuery
	st       state
}

// snapshot 取一份快照：SetConfig 会在运行时重新 Init，而 TurnPrompt 可能正在跑。
func (p *Plugin) snapshot() settings {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return settings{lang: p.lang, sessions: p.sessions, st: p.st}
}

// langOf 取进程语言。
func (p *Plugin) langOf() string {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.lang
}

// nowTime 返回本插件视角的「现在」：注入钟优先，否则系统时间。
func (p *Plugin) nowTime() time.Time {
	p.mu.RLock()
	c := p.clock
	p.mu.RUnlock()
	if c != nil {
		return c.Now()
	}
	return time.Now()
}

// canDeliverNow 看此刻方不方便把一件事送到她面前：夜里不发生，忙着不谈，
// 正在跟人说话也别把她叫走。
func canDeliverNow(now time.Time, sessions plugin.SessionQuery) bool {
	if !inWindow(now) {
		return false
	}
	if st, ok := availability.Current(now); ok && st.Level >= availability.Heavy {
		return false
	}
	if sessions != nil {
		if last, err := sessions.LastInteraction(); err == nil && !last.IsZero() &&
			now.Sub(last) < chatQuiet {
			return false
		}
	}
	return true
}

// cloneRead 拷贝可读范围，区分「不限制」（nil）与「空白名单」（空列表）：
// 两者含义相反，不能合并。
func cloneRead(read []string) []string {
	if read == nil {
		return nil
	}
	return slices.Clone(read)
}

// pickKind 按种子挑一种性质。
func pickKind(seed string) string {
	zh := kinds.ZHValues()
	if len(zh) == 0 {
		return ""
	}
	i := int(roll01(seed) * float64(len(zh)))
	if i >= len(zh) {
		i = len(zh) - 1
	}
	return zh[i]
}

// rollSeed 派生一个稳定的种子：同一条时间线上同样的时刻，同样的结果。
func rollSeed(now time.Time, last time.Time, tag string) string {
	return fmt.Sprintf("%s|%d|%d", tag, now.UnixNano(), last.UnixNano())
}

// roll01 给一个 [0,1) 的确定性随机数。
func roll01(seed string) float64 {
	h := fnv.New64a()
	_, _ = h.Write([]byte(seed))
	return float64(h.Sum64()%100000) / 100000.0
}

// eventID 给一件事一个跨域唯一的键。
func eventID(now time.Time) string {
	return fmt.Sprintf("%d", now.UnixNano())
}

// condense 把模型写的东西收成一句话：压掉多余空白，截断过长的一段。
func condense(s string) string {
	s = strings.Join(strings.Fields(strings.ReplaceAll(s, "\r\n", " ")), " ")
	if s == "" {
		return ""
	}
	r := []rune(s)
	if len(r) > maxTextRunes {
		return string(r[:maxTextRunes]) + "…"
	}
	return s
}

var (
	_ plugin.TurnPrompter      = (*Plugin)(nil)
	_ plugin.TurnObserver      = (*Plugin)(nil)
	_ plugin.TurnAbortObserver = (*Plugin)(nil)
	_ plugin.StatusReporter    = (*Plugin)(nil)
)
