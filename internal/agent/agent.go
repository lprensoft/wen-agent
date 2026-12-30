package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"wen/internal/clock"
	"wen/internal/i18n"
	"wen/internal/llm"
	"wen/internal/plugin"
	"wen/internal/prompt"
	"wen/internal/session"
	"wen/internal/usage"
)

type EventType string

const (
	EventDelta        EventType = "delta"         // 助手文本增量
	EventThinking     EventType = "thinking"      // 思考内容增量
	EventToolStart    EventType = "tool_start"    // 开始执行工具
	EventToolResult   EventType = "tool_result"   // 工具执行结果
	EventCompactStart EventType = "compact_start" // 自动压缩开始
	EventCompactDelta EventType = "compact_delta" // 自动压缩摘要增量
	EventCompactDone  EventType = "compact_done"  // 自动压缩结束（Error 非空表示失败）
	EventPrompt       EventType = "prompt"        // 本次 LLM 调用的完整请求体（仅在开启提示词追踪时发出）
	EventMedia        EventType = "media"         // 助手这一轮发出去的图片（已落盘，界面按引用取）
	EventDone         EventType = "done"          // 本轮请求结束
	EventError        EventType = "error"
)

// AutoCompactThreshold 会话上下文占用达到窗口的该比例时触发自动压缩。
const AutoCompactThreshold = 0.90

// Event 是 Agent 运行过程中对外发布的事件（server 将其转为 SSE 帧）。
type Event struct {
	Type       EventType       `json:"type"`
	Content    string          `json:"content,omitempty"`
	ToolCallID string          `json:"tool_call_id,omitempty"`
	ToolName   string          `json:"tool_name,omitempty"`
	ToolArgs   json.RawMessage `json:"tool_args,omitempty"`
	ToolResult string          `json:"tool_result,omitempty"`
	Error      string          `json:"error,omitempty"`
	Prompt     json.RawMessage `json:"prompt,omitempty"` // EventPrompt 专用：序列化后的请求体
	Media      []llm.ImagePart `json:"media,omitempty"`  // EventMedia 专用：已落盘的图片引用
	Audio      []llm.FilePart  `json:"audio,omitempty"`  // EventMedia 专用：已落盘的语音引用
	// Retryable 与 RetryOf 只用于 EventError：失败前没执行过工具、且会话末尾
	// 仍是失败那一轮的用户消息时，界面可以据此安全重试。RetryOf 是那条用户
	// 消息的时间戳（RFC3339Nano），为空表示原消息还没落盘，可按原请求重发。
	Retryable bool   `json:"retryable,omitempty"`
	RetryOf   string `json:"retry_of,omitempty"`
}

// turnInput 是一轮对话的输入：普通发送带正文与附件，重试只带原消息的时间戳。
type turnInput struct {
	userInput string
	images    []llm.ImagePart
	files     []llm.FilePart
	retryOf   string
}

// turnAttempt 记录一轮已发生的副作用，供失败时判断能否提供重试。
type turnAttempt struct {
	toolsRan   bool
	userTS     string // 本轮用户消息落盘时间戳；重试时为原消息的时间戳
	retryStale bool   // 重试目标已失效：不再提供重试
}

type Options struct {
	Model        string
	Temperature  float64
	MaxTokens    int
	SystemPrompt string
	// Lang 是这个进程发给模型的文本用哪门语言（zh / en / …）。空串按中文处理。
	// 启动时定死、整轮之间不变，因此 system 前缀仍是逐字节稳定的缓存前缀。
	Lang          string
	MaxTurns      int
	Workdir       string // 工具的工作目录，写入环境块
	Thinking      string // 思考模式：off 或强度档位
	ContextLength int    // 模型上下文窗口（token），超出预算时裁剪最旧轮次
}

// ModelOptions 是可热切换的模型参数（与 SystemPrompt/MaxTurns/Workdir 等进程级配置分开）。
type ModelOptions struct {
	Model         string
	Temperature   float64
	MaxTokens     int
	Thinking      string
	ContextLength int
}

// ModelTarget 是模型链中的一项：primary 在最前，fallback 依次跟随。
type ModelTarget struct {
	Provider llm.Provider
	Options  ModelOptions
	// Label 只用于日志与状态展示，如 "deepseek / deepseek-chat"。
	Label string
	// ProviderName 是提供商的配置名，只用于展示与用量记账，不参与请求。
	// 账本要能回答「这个月是哪家花的钱」，而 Provider 本身不带名字。
	ProviderName string
}

type Agent struct {
	mu           sync.RWMutex // 保护模型链、可选目标与 opts（模型可运行时切换）
	targets      []ModelTarget
	helperTarget *ModelTarget
	bgTarget     *ModelTarget
	plugins      *plugin.Manager
	store        *session.Store
	opts         Options
	// noticeSink 是会话注记的实时出口（见 notice.go）。同受 mu 保护：
	// 它由 server 在启动时装一次，而注记从插件的后台 goroutine 上写出。
	noticeSink NoticeSink
	// turnSink 是一轮结束的实时出口（见 turn.go）。与 noticeSink 同样由 server
	// 启动时装一次，从发起轮次的 goroutine 上调用。
	turnSink TurnSink

	// usageLedger 是用量账本。单独用一把原子指针而不是复用 mu：它只在启动装配时
	// 写一次、此后纯读，不该与模型热切换抢锁，也不该让记账阻塞快照。
	usageLedger atomic.Pointer[usage.Ledger]
	// usageBudget 是本月的预算判定，与账本同法注入。nil 表示不判定（不拦）。
	usageBudget atomic.Pointer[usage.Budget]
	// usageWarned 让「账本写不进去」只提示一次。磁盘满、目录被删这类故障会一直存在，
	// 每请求刷一条同样的日志只会把真正的问题淹掉。
	usageWarned atomic.Bool

	// 每会话一把轮次锁：同一会话的对话轮次与压缩互斥，防止交错写历史，
	// 以及压缩的 Replace 覆盖并发轮次刚 Append 的消息。
	lockMu    sync.Mutex
	turnLocks map[string]*sync.Mutex
}

func New(provider llm.Provider, plugins *plugin.Manager, store *session.Store, opts Options) *Agent {
	if opts.MaxTurns <= 0 {
		opts.MaxTurns = 20
	}
	a := &Agent{plugins: plugins, store: store, opts: opts, turnLocks: map[string]*sync.Mutex{}}
	a.targets = []ModelTarget{{Provider: provider, Options: modelOptionsOf(opts)}}
	return a
}

func modelOptionsOf(o Options) ModelOptions {
	return ModelOptions{
		Model:         o.Model,
		Temperature:   o.Temperature,
		MaxTokens:     o.MaxTokens,
		Thinking:      o.Thinking,
		ContextLength: o.ContextLength,
	}
}

// unlockTurn 释放会话轮次锁，并在真正解锁之后通知插件。顺序不能反：OnTurnEnd
// 在锁内执行，依赖「会话已空」立刻重试的后台工作要等这里。
func (a *Agent) unlockTurn(ctx context.Context, l *sync.Mutex, sessionID string) {
	l.Unlock()
	if plugin.TurnVetoFrom(ctx) != nil {
		ctx = plugin.WithTurnVeto(ctx, nil) // 空闲通知可能另起一轮
	}
	a.plugins.NotifySessionIdle(ctx, sessionID)
}

// turnLock 返回该会话的轮次锁（惰性创建）。
func (a *Agent) turnLock(sessionID string) *sync.Mutex {
	a.lockMu.Lock()
	defer a.lockMu.Unlock()
	l, ok := a.turnLocks[sessionID]
	if !ok {
		l = &sync.Mutex{}
		a.turnLocks[sessionID] = l
	}
	return l
}

// snapshot 取一份当前模型链与配置。一轮请求全程使用同一份快照，
// 避免长流中途被切换导致模型与上下文（尤其思考块签名）错配。
func (a *Agent) snapshot() ([]ModelTarget, *ModelTarget, *ModelTarget, Options) {
	a.mu.RLock()
	defer a.mu.RUnlock()
	targets := append([]ModelTarget(nil), a.targets...)
	return targets, cloneTarget(a.helperTarget), cloneTarget(a.bgTarget), a.opts
}

func cloneTarget(t *ModelTarget) *ModelTarget {
	if t == nil {
		return nil
	}
	copy := *t
	return &copy
}

// prependTarget 按实际提供商名和模型 ID 去重，保留首次出现的顺序。
func prependTarget(role *ModelTarget, primary []ModelTarget) []ModelTarget {
	if role == nil || role.Provider == nil {
		return primary
	}
	out := make([]ModelTarget, 0, len(primary)+1)
	out = append(out, *role)
	for _, t := range primary {
		if !slices.ContainsFunc(out, func(prev ModelTarget) bool { return sameTarget(prev, t) }) {
			out = append(out, t)
		}
	}
	return out
}

func sameTarget(a, b ModelTarget) bool {
	if a.Options.Model != b.Options.Model {
		return false
	}
	if a.ProviderName != "" && b.ProviderName != "" {
		return a.ProviderName == b.ProviderName
	}
	// 未命名时只认可同一实例。接口的底层值可能不可比较，不能直接比较接口。
	p := reflect.ValueOf(a.Provider)
	return p.Kind() == reflect.Pointer && !p.IsNil() && p == reflect.ValueOf(b.Provider)
}

// SetModel 热切换单个 provider 与模型参数，下一次请求生效；进行中的请求不受影响。
func (a *Agent) SetModel(p llm.Provider, m ModelOptions) {
	a.SetModelTargets([]ModelTarget{{Provider: p, Options: m}})
}

// SetModelTargets 热切换整条模型链（第一项是主模型）。进行中的请求不受影响。
func (a *Agent) SetModelTargets(targets []ModelTarget) {
	a.SetModelRoles(targets, nil, nil)
}

// SetModelRoles 同时切换主链与可选模型。会话窗口始终由主模型决定。
func (a *Agent) SetModelRoles(primary []ModelTarget, helper, bg *ModelTarget) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.targets = append([]ModelTarget(nil), primary...)
	a.helperTarget = cloneTarget(helper)
	a.bgTarget = cloneTarget(bg)
	if len(primary) > 0 {
		m := primary[0].Options
		a.opts.Model = m.Model
		a.opts.Temperature = m.Temperature
		a.opts.MaxTokens = m.MaxTokens
		a.opts.Thinking = m.Thinking
		a.opts.ContextLength = m.ContextLength
	}
}

// Options 返回当前生效配置的副本。
func (a *Agent) Options() Options {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.opts
}

// SetUsageLedger 注入用量账本。只在启动装配阶段调用一次；nil 表示不记账，
// 此时所有记录点都是 no-op（测试与不落盘的用法即如此）。
func (a *Agent) SetUsageLedger(l *usage.Ledger) {
	a.usageLedger.Store(l)
}

// SetUsageBudget 注入本月预算判定。与账本一样只在启动装配时写一次；nil 表示不判定。
func (a *Agent) SetUsageBudget(b *usage.Budget) {
	a.usageBudget.Store(b)
}

// BudgetStatus 返回当前预算快照；没有预算时返回 nil。
func (a *Agent) BudgetStatus(now time.Time) *usage.BudgetStatus {
	b := a.usageBudget.Load()
	if b == nil {
		return nil
	}
	st := b.Status(now)
	return &st
}

// budgetBlocked 问一次「这一轮还能不能花」，被拦时返回带本地化文案的错误。
//
// 返回的错误同时包住 plugin.ErrBudgetExceeded 与 usage.ErrBudgetExceeded：
// 插件按前者决定「这一拍算过去了」（心跳不回滚 lastBeat），核心按后者识别预算问题。
//
// started 表示这一轮是否已经发出过模型请求。工具在响应之后执行，因此「轮次中途
// 被拦」的轮次可能已经动过外部世界；请求发出后失败（还没拿到响应）也算——那一笔
// 用量可能已经入账，发起方不能再把任务当作「没有发生」回滚重跑，见
// plugin.BudgetStoppedMidTurn。
func (a *Agent) budgetBlocked(ctx context.Context, interactive, started bool) error {
	b := a.usageBudget.Load()
	if b == nil {
		return nil
	}
	st, blocked := b.Blocked(clock.Now(ctx), interactive)
	if !blocked {
		return nil
	}
	return &budgetError{
		msg:         a.budgetExceededText(st),
		errs:        []error{plugin.ErrBudgetExceeded, usage.ErrBudgetExceeded},
		turnStarted: started,
	}
}

// budgetExceededText 按真正到限的那个维度写文案。
//
// 只设了金额上限时不能报「已用 0 / 上限 0 tokens」：那句话既不是原因，也看不出
// 该去调哪一项。两个维度都设了就连金额一起报，用户才知道离哪个上限更近。
func (a *Agent) budgetExceededText(st usage.BudgetStatus) string {
	lang := a.opts.Lang
	switch {
	case st.LimitTokens <= 0 && st.LimitCost > 0:
		return i18n.Tf(lang, "usage.err.budget_exceeded_cost",
			"本月金额预算已达上限（%s %.2f / %.2f），请在设置里调整预算或等待下月",
			st.Currency, st.SpentCost, st.LimitCost)
	case st.LimitCost > 0:
		return i18n.Tf(lang, "usage.err.budget_exceeded_both",
			"本月用量已达上限（已用 %d / 上限 %d tokens，金额 %s %.2f / %.2f），请在设置里调整预算或等待下月",
			st.SpentTokens, st.LimitTokens, st.Currency, st.SpentCost, st.LimitCost)
	}
	return i18n.Tf(lang, "usage.err.budget_exceeded",
		"本月用量已达上限（已用 %d / 上限 %d tokens），请在设置里调整预算或等待下月",
		st.SpentTokens, st.LimitTokens)
}

// budgetError 是一轮被预算拦下时交给调用方的错误。文案是给人看的，
// 两个哨兵错误交给 errors.Is 判断。
//
// turnStarted 记录这次拦截发生在轮次已经开始之后（首次模型响应已经拿到，工具可能
// 已经执行过）。插件侧靠它区分「回滚待办」与「当作已执行」，见
// plugin.BudgetStoppedMidTurn。
type budgetError struct {
	msg         string
	errs        []error
	turnStarted bool
}

func (e *budgetError) Error() string { return e.msg }

// TurnStarted 报告这一轮是否已经开始过。plugin.BudgetStoppedMidTurn 靠它做判别。
func (e *budgetError) TurnStarted() bool { return e.turnStarted }

// Unwrap 返回两个来源的哨兵错误：插件认 plugin.ErrBudgetExceeded，
// 核心认 usage.ErrBudgetExceeded。
func (e *budgetError) Unwrap() []error { return e.errs }

// recordUsage 把一次模型调用的实测用量记进账本。
//
// 记账是旁路：写不进去只记一条日志，绝不让它失败掉一轮对话——钱已经花掉了，
// 少一行账不该连回复一起丢掉。
func (a *Agent) recordUsage(ctx context.Context, kind, provider, model string, u *llm.Usage) {
	if u == nil {
		return
	}
	origin := plugin.TurnOriginFrom(ctx)
	// 辅助调用不带发起方时来自核心自己（记忆提炼、标题这类），不能归到网页前台：
	// 账本要能回答「后台的哪些活花了多少」，混进前台就等于永远查不出来源。但交互
	// 轮次里的辅助调用不是后台：失败转译那句台词是有人在等的（translateFailure 带着
	// 交互标记进来），只看 Kind 会把它错记成内部开销。
	if kind == usage.KindHelper && origin == "" && !plugin.IsInteractive(ctx) {
		origin = "internal"
	}
	e := usage.Entry{
		TS:         clock.Now(ctx),
		Kind:       kind,
		Origin:     origin,
		Provider:   provider,
		Model:      model,
		Prompt:     u.PromptTokens,
		Completion: u.CompletionTokens,
		Cached:     u.CachedTokens,
		CacheWrite: u.CacheWriteTokens,
	}
	// 有预算时走 Budget.Record：它把「追加账本」与「累加已用」放在同一个原子边界里，
	// 并发的重扫因此不会把同一笔记两次。没写进账本的那一笔照样计入已用——钱已经花掉
	// 了，预算要按实际花费拦；写失败在状态里由 WriteFailed 交代。
	var err error
	if b := a.usageBudget.Load(); b != nil {
		err = b.Record(e)
	} else {
		ledger := a.usageLedger.Load()
		if ledger == nil {
			return
		}
		err = ledger.Append(e)
	}
	if err != nil && a.usageWarned.CompareAndSwap(false, true) {
		i18n.Logf(a.opts.Lang, "log.agent.usage_write_failed", "agent: 写入用量账本失败: %v", err)
	}
}

// Complete 按交互标记选取模型做一次一问一答的辅助调用：不带工具、不启用思考、不写入任何会话。
// 供插件完成提炼、归类这类内部工作，与用户对话相互独立。
func (a *Agent) Complete(ctx context.Context, prompt string) (string, error) {
	return a.complete(ctx, prompt, nil)
}

// CompleteImages 与 Complete 相同，只是随提示词附带图片。供插件做看图归类、生成
// 画面描述这类非交互辅助工作；插件负责在用户显式开启的功能里调用。
func (a *Agent) CompleteImages(ctx context.Context, prompt string, images []llm.ImagePart) (string, error) {
	return a.complete(ctx, prompt, images)
}

func (a *Agent) complete(ctx context.Context, prompt string, images []llm.ImagePart) (string, error) {
	targets, helper, _, opts := a.snapshot()
	if !plugin.IsInteractive(ctx) {
		targets = prependTarget(helper, targets)
	}
	var lastErr error
	for i, t := range targets {
		if t.Provider == nil {
			continue
		}
		// 闸门按 ctx 的交互标记判定：插件无人值守发起的辅助调用是后台，而失败转译
		// （translateFailure 带着交互标记进来）是有人在等的一句台词——skip_background
		// 的意思是「后台先停，人还能继续用」，把前台承诺的那句转译拦掉正好相反。
		// 一问一答没有「中途」：被拦时这一轮什么都没做。
		if err := a.budgetBlocked(ctx, plugin.IsInteractive(ctx), false); err != nil {
			return "", err
		}
		out, u, err := a.completeOne(ctx, t, prompt, images)
		if err == nil {
			a.recordUsage(ctx, usage.KindHelper, t.ProviderName, t.Options.Model, u)
			return out, nil
		}
		// 失败前已经拿到实测用量时也要入账：这次请求的钱同样花掉了。
		a.recordUsage(ctx, usage.KindHelper, t.ProviderName, t.Options.Model, u)
		lastErr = err
		if !llm.IsTransientError(err) || ctx.Err() != nil {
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

func (a *Agent) completeOne(ctx context.Context, t ModelTarget, prompt string, images []llm.ImagePart) (string, *llm.Usage, error) {
	events, err := t.Provider.ChatStream(ctx, llm.ChatRequest{
		Model:       t.Options.Model,
		Messages:    []llm.Message{{Role: llm.RoleUser, Content: prompt, Images: images}},
		Temperature: t.Options.Temperature,
		MaxTokens:   t.Options.MaxTokens,
		Thinking:    "off",
	})
	if err != nil {
		return "", nil, err
	}
	var out strings.Builder
	var u *llm.Usage
	for ev := range events {
		switch ev.Type {
		case llm.EventContentDelta:
			out.WriteString(ev.Content)
		case llm.EventUsage:
			u = ev.Usage
		case llm.EventError:
			return "", u, ev.Err
		}
	}
	if err := ctx.Err(); err != nil {
		return "", u, err
	}
	return out.String(), u, nil
}

const titleMaxRunes = 30

// Run 处理一条用户消息：写入 session、驱动工具循环、通过 emit 实时发布事件。
// 返回前一定会 emit 一个 done 或 error 事件。
// 前台轮次排队等锁：用户在等着，报忙不如稍等（同会话并发本就是双开页面这类边缘情况）。
func (a *Agent) Run(ctx context.Context, sessionID, userInput string, emit func(Event)) {
	a.runForeground(ctx, sessionID, turnInput{userInput: userInput}, emit)
}

// RunWithImages 与 Run 相同，但本轮用户消息额外携带图片。图片会先写进会话
// 附件目录，消息里只保存文件引用；后续轮次由 run 按需读回。
func (a *Agent) RunWithImages(ctx context.Context, sessionID, userInput string, images []llm.ImagePart, emit func(Event)) {
	a.RunWithMedia(ctx, sessionID, userInput, images, nil, emit)
}

// RunWithMedia 与 Run 相同，本轮用户消息可同时携带图片与普通文件。文件与图片
// 一样先落盘、消息里只留引用，正文里由 run 留一行路径说明。
func (a *Agent) RunWithMedia(ctx context.Context, sessionID, userInput string, images []llm.ImagePart, files []llm.FilePart, emit func(Event)) {
	a.runForeground(ctx, sessionID, turnInput{userInput: userInput, images: images, files: files}, emit)
}

// RunRetry 重试一次失败的轮次：不删除历史，也不重新落盘附件。它在轮次锁内
// 确认会话末尾仍是 retryOf 指向的那条用户消息后，复用原消息与原附件重新执行。
func (a *Agent) RunRetry(ctx context.Context, sessionID, retryOf string, emit func(Event)) {
	if retryOf == "" {
		emit(Event{Type: EventError, Error: retryStaleError(a.Options().Lang).Error()})
		return
	}
	a.runForeground(ctx, sessionID, turnInput{retryOf: retryOf}, emit)
}

func (a *Agent) runForeground(ctx context.Context, sessionID string, in turnInput, emit func(Event)) {
	l := a.turnLock(sessionID)
	l.Lock()
	defer a.unlockTurn(ctx, l, sessionID)
	attempt := &turnAttempt{userTS: in.retryOf}
	_, err := a.run(ctx, sessionID, in, attempt, emit)
	if err == nil {
		emit(Event{Type: EventDone})
		return
	}
	ev := Event{Type: EventError, Error: err.Error()}
	// 只在失败前没执行过工具、且失败对应的用户消息仍留在会话末尾时给重试入口：
	// 否则重发可能把已经做过的事再做一遍，或把已经继续的对话重来一次。
	if !attempt.toolsRan && !attempt.retryStale {
		if attempt.userTS == "" {
			ev.Retryable = true
		} else if a.tailIsUserTurn(sessionID, attempt.userTS) {
			ev.Retryable = true
			ev.RetryOf = attempt.userTS
		}
	}
	emit(ev)
}

// tailIsUserTurn 确认会话最后一条有效消息仍是 tsText 指向的普通用户消息。
func (a *Agent) tailIsUserTurn(sessionID, tsText string) bool {
	ts, err := time.Parse(time.RFC3339Nano, tsText)
	if err != nil {
		return false
	}
	_, history, err := a.store.Get(sessionID)
	if err != nil || len(history) == 0 {
		return false
	}
	last := history[len(history)-1]
	return last.Role == llm.RoleUser && last.Kind == "" && last.Origin == "" && last.TS.Equal(ts)
}

func retryStaleError(lang string) error {
	return errors.New(i18n.T(lang, "agent.err.retry_stale", "这一轮对话已经变化，无法重试，请重新发送"))
}

func retryAttachmentMissingError(lang string) error {
	return errors.New(i18n.T(lang, "agent.err.retry_attachment_missing", "重试失败：原消息的附件已丢失或损坏，请重新发送"))
}

// TryWithSessionIdle 在会话空闲时执行 fn，并在执行期间持有该会话的轮次锁；
// 会话正有轮次执行时直接跳过并返回 false。清理会话这类不该打断进行中轮次的
// 操作经它与轮次串行化，避免刚落下真人消息的会话被并发删除。
func (a *Agent) TryWithSessionIdle(sessionID string, fn func() error) (bool, error) {
	l := a.turnLock(sessionID)
	if !l.TryLock() {
		return false, nil
	}
	defer l.Unlock()
	if err := fn(); err != nil {
		return true, err
	}
	return true, nil
}

// RunTurn 供插件以编程方式发起一轮完整对话（经 InitContext.RunTurn 暴露），返回助手的最终文本。
// 后台轮次不排队：会话忙时立即返回 plugin.ErrSessionBusy，由发起方决定跳过或重试——
// 后台任务堆在锁上排队只会在解锁瞬间连环轰炸会话。
func (a *Agent) RunTurn(ctx context.Context, sessionID, input string) (string, error) {
	l := a.turnLock(sessionID)
	if !l.TryLock() {
		return "", plugin.ErrSessionBusy
	}
	defer a.unlockTurn(ctx, l, sessionID)
	return a.run(ctx, sessionID, turnInput{userInput: input}, &turnAttempt{}, func(Event) {})
}

// RunTurnWithImages 与 RunTurn 相同，但本轮用户消息额外携带图片。供 IM 通道
// 把用户发来的图片交给模型；忙时同样立即返回 ErrSessionBusy。
func (a *Agent) RunTurnWithImages(ctx context.Context, sessionID, input string, images []llm.ImagePart) (string, error) {
	l := a.turnLock(sessionID)
	if !l.TryLock() {
		return "", plugin.ErrSessionBusy
	}
	defer a.unlockTurn(ctx, l, sessionID)
	return a.run(ctx, sessionID, turnInput{userInput: input, images: images}, &turnAttempt{}, func(Event) {})
}

// RunTurnWithMedia 与 RunTurnWithImages 相同，并额外携带普通文件。文件先写进
// 会话附件目录，正文里只留一行路径说明，后续轮次按需读取。
func (a *Agent) RunTurnWithMedia(ctx context.Context, sessionID, input string, images []llm.ImagePart, files []llm.FilePart) (string, error) {
	l := a.turnLock(sessionID)
	if !l.TryLock() {
		return "", plugin.ErrSessionBusy
	}
	defer a.unlockTurn(ctx, l, sessionID)
	return a.run(ctx, sessionID, turnInput{userInput: input, images: images, files: files}, &turnAttempt{}, func(Event) {})
}

func (a *Agent) run(ctx context.Context, sessionID string, in turnInput, attempt *turnAttempt, emit func(Event)) (final string, runErr error) {
	if attempt == nil {
		attempt = &turnAttempt{}
	}
	userInput, images, files, retryOf := in.userInput, in.images, in.files, in.retryOf
	// 预算闸门放在最前面：连用户消息都不该落盘——一轮被拦下的对话在历史里留下
	// 一条没有回复的消息，比直接说「到上限了」更让人困惑。模型链与设置都还没读，
	// 这一条不花任何请求。轮次还没开始，被拦时发起方可以安全地回滚待办。
	// 落盘前还有第二道（见裁决可见域之后）：这一条只挡「进来时就已经超了」。
	if err := a.budgetBlocked(ctx, plugin.IsInteractive(ctx), false); err != nil {
		return "", err
	}
	startedAt := clock.Now(ctx)
	// 本轮所在的会话：后台轮次没有入站消息可依附，插件（如媒体出口）靠它找到
	// 「这条消息该发给谁」。
	ctx = plugin.WithSessionID(ctx, sessionID)
	// 工具在轮次中把图片发给对方之后，经这里落盘并记进本轮。图片只能挂在
	// assistant 消息上，而带 tool_use 的那条在工具执行前就已落盘（store 只追加），
	// 所以先攒着，附到下一条 assistant 上——顺序正好是先图后话。
	var pendingMedia []llm.ImagePart
	mediaSent := false
	ctx = plugin.WithReplyMedia(ctx, func(img llm.ImagePart) error {
		name, err := a.store.PutImage(sessionID, img.MediaType, img.Data)
		if err != nil {
			return err
		}
		ref := llm.ImagePart{Name: name, MediaType: img.MediaType, Size: len(img.Data)}
		pendingMedia = append(pendingMedia, ref)
		mediaSent = true
		emit(Event{Type: EventMedia, Media: []llm.ImagePart{ref}})
		return nil
	})
	// 出站语音与图片同形：工具执行中发出，落盘后攒着附到下一条 assistant 消息。
	var pendingAudio []llm.FilePart
	audioSent := false
	ctx = plugin.WithReplyAudio(ctx, func(f llm.FilePart) error {
		stored, err := a.store.PutFile(sessionID, f.FileName(), f.Data)
		if err != nil {
			return err
		}
		mt := f.MediaType
		if mt == "" {
			mt = "audio/mpeg"
		}
		ref := llm.FilePart{Name: f.FileName(), Stored: stored, MediaType: mt, Size: len(f.Data)}
		pendingAudio = append(pendingAudio, ref)
		audioSent = true
		emit(Event{Type: EventMedia, Audio: []llm.FilePart{ref}})
		return nil
	})
	// 轮次没走完（护栏终止、模型报错）就没有下一条 assistant 可挂，图片与语音已在
	// 消息通道送出去了，只是进不了会话——留一行日志，不为此造一条空消息。
	defer func() {
		if len(pendingMedia) > 0 {
			i18n.Logf(a.opts.Lang, "log.agent.media_unrecorded",
				"agent: 本轮发出的 %d 张图片没能记进会话（轮次未收尾）", len(pendingMedia))
		}
		if len(pendingAudio) > 0 {
			i18n.Logf(a.opts.Lang, "log.agent.audio_unrecorded",
				"agent: 本轮发出的 %d 条语音没能记进会话（轮次未收尾）", len(pendingAudio))
		}
	}()

	primary, helper, bg, opts := a.snapshot()
	targets := primary
	if !plugin.IsInteractive(ctx) {
		targets = prependTarget(bg, primary)
	}

	meta, history, err := a.store.Get(sessionID)
	if err != nil {
		return "", fmt.Errorf("load session: %w", err)
	}

	// 重试先在历史末尾找到 error 事件指回的那条用户消息：它必须仍是普通用户
	// 消息（非一次性输入、非后台发起）且时间戳完全一致。找到后把它从历史里
	// 摘出来当成本轮输入，连同原附件引用一起复用；不匹配则拒绝，绝不改动历史。
	var reused *session.StoredMessage
	var reusedImages []llm.ImagePart
	if retryOf != "" {
		ts, perr := time.Parse(time.RFC3339Nano, retryOf)
		if perr != nil || len(history) == 0 {
			attempt.retryStale = true
			return "", retryStaleError(opts.Lang)
		}
		last := history[len(history)-1]
		if last.Role != llm.RoleUser || last.Kind != "" || last.Origin != "" || !last.TS.Equal(ts) {
			attempt.retryStale = true
			return "", retryStaleError(opts.Lang)
		}
		reused = &last
		userInput = last.Content
		images = nil
		files = nil
		history = history[:len(history)-1]
		attempt.userTS = last.TS.Format(time.RFC3339Nano)
		// 重试要发给模型的附件必须真的读得到：缺图少文件会让同一句话的含义
		// 悄悄变掉，因此不沿用历史组装的「读不到就跳过」，而是明确报错。
		if len(last.Images) > 0 {
			reusedImages = make([]llm.ImagePart, 0, len(last.Images))
			for _, img := range last.Images {
				if img.Name == "" {
					attempt.retryStale = true
					return "", retryAttachmentMissingError(opts.Lang)
				}
				data, rerr := a.store.ReadImage(sessionID, img.Name)
				// 空文件与大小不符（原记录有 Size 时）都按附件损坏处理：模型适配层
				// 会跳过空图片，静默少一张图同样会改变原请求的含义。
				if rerr != nil || len(data) == 0 || (img.Size > 0 && len(data) != img.Size) {
					attempt.retryStale = true
					return "", retryAttachmentMissingError(opts.Lang)
				}
				img.Data = data
				reusedImages = append(reusedImages, img)
			}
		}
		for _, f := range last.Files {
			if f.Stored == "" {
				attempt.retryStale = true
				return "", retryAttachmentMissingError(opts.Lang)
			}
			path, ferr := a.store.FilePath(sessionID, f.Stored)
			if ferr != nil {
				attempt.retryStale = true
				return "", retryAttachmentMissingError(opts.Lang)
			}
			info, serr := os.Stat(path)
			if serr != nil || info.IsDir() || info.Size() == 0 || (f.Size > 0 && info.Size() != int64(f.Size)) {
				attempt.retryStale = true
				return "", retryAttachmentMissingError(opts.Lang)
			}
		}
	}

	// 裁决本轮可见域。一轮只裁一次并全程从 ctx 取：若在工具执行阶段再裁一次，
	// 同一轮的 assistant 与 tool 结果可能落到不同标签，tool_use / tool_result 会被永久拆散。
	ev := plugin.TurnEvent{SessionID: sessionID, UserInput: userInput}
	veto := plugin.TurnVetoFrom(ctx)
	if veto != nil {
		ctx = plugin.WithTurnVeto(ctx, nil) // 后续回调发起的新轮次有自己的投递条件
	}
	scope := a.plugins.DecideScope(ctx, ev)
	if veto != nil {
		if err := veto.Check(opts.Lang, plugin.TurnOriginFrom(ctx), scope); err != nil {
			return "", err
		}
	}
	ctx = plugin.WithScope(ctx, scope)
	ev.Scope = scope
	if reused != nil && reused.Tag != scope.Write {
		attempt.retryStale = true
		return "", retryStaleError(opts.Lang)
	}

	ephemeral := plugin.IsEphemeralInput(ctx)

	// 第二道预算闸门，落在用户消息落盘之前：入口检查到这里之间隔着加载历史与
	// 裁决可见域，并发的会话可能刚好把额度用光。此刻标题没写、图片与文件没存、
	// 历史里也没有本轮的用户消息——被拦的一轮依旧什么都没做，后台发起方可以
	// 安全回滚待办后重试，不会在会话里留下一条重复的用户消息。
	if err := a.budgetBlocked(ctx, plugin.IsInteractive(ctx), false); err != nil {
		return "", err
	}

	// 首条用户消息生成标题（连同它所属的可见域一起记下）。
	// 一次性输入不参与命名：心跳提示词不该成为会话标题。
	hasImages := len(images) > 0
	hasFiles := len(files) > 0
	if reused != nil {
		hasImages = len(reused.Images) > 0
		hasFiles = len(reused.Files) > 0
	}
	if meta.Title == "" && !ephemeral {
		title := []rune(userInput)
		if len(title) == 0 && hasImages {
			title = []rune(i18n.T(opts.Lang, "agent.title.image", "图片"))
		}
		if len(title) == 0 && hasFiles {
			title = []rune(i18n.T(opts.Lang, "agent.title.file", "文件"))
		}
		if len(title) > titleMaxRunes {
			title = title[:titleMaxRunes]
		}
		_ = a.store.SetTitleTagged(sessionID, string(title), scope.Write)
	}

	origin := plugin.TurnOriginFrom(ctx)
	// 轮次从这里开始：抓下此刻启用的收尾观察者。中途被禁用但尚未停止的插件仍要
	// 收到这一轮的收尾，否则已经执行过的工具无法结算。
	ctx = a.plugins.WithTurnScope(ctx)
	// 图片先落盘，消息里只留引用；本轮请求用的副本仍带原始字节。重试直接
	// 复用原消息的附件引用，不重新落盘，否则每重试一次就多一份孤儿附件。
	var refs []llm.ImagePart
	var fileRefs []llm.FilePart
	// 记录本轮新建的附件；用户消息成功落盘前任何一步失败都统一删掉，避免
	// 留下无人引用的孤儿文件（重试时前端会按原内容重新上传一份）。
	var createdImages, createdFiles []string
	attachmentsKept := false
	defer func() {
		if attachmentsKept {
			return
		}
		for _, name := range createdImages {
			_ = a.store.RemoveImage(sessionID, name)
		}
		for _, name := range createdFiles {
			_ = a.store.RemoveFile(sessionID, name)
		}
	}()
	if reused != nil {
		refs = reused.Images
		fileRefs = reused.Files
	} else {
		refs = make([]llm.ImagePart, 0, len(images))
		for _, img := range images {
			name, err := a.store.PutImage(sessionID, img.MediaType, img.Data)
			if err != nil {
				return "", fmt.Errorf("%s: %w", i18n.T(opts.Lang, "agent.err.save_image", "保存聊天图片失败"), err)
			}
			createdImages = append(createdImages, name)
			refs = append(refs, llm.ImagePart{Name: name, MediaType: img.MediaType, Size: len(img.Data)})
		}
		// 文件同样先落盘，消息里只留引用。路径不落盘：每次组装上下文时按当前
		// 会话目录解析，导出/导入或搬机器后仍然指向正确位置。
		var savedFiles []string
		var err error
		fileRefs, savedFiles, err = a.saveFiles(sessionID, files, opts.Lang)
		createdFiles = append(createdFiles, savedFiles...)
		if err != nil {
			return "", err
		}
	}
	userMsg := llm.Message{Role: llm.RoleUser, Content: userInput, Images: refs, Files: fileRefs}
	userKind := ""
	if ephemeral {
		userKind = session.KindEphemeral
	}
	if reused == nil {
		userTS := clock.Now(ctx)
		if plugin.IsInteractive(ctx) {
			// 只有真人交互的轮次才算「活跃」：机器自发的轮次若也计入，
			// 以最近活跃会话为落点的后台功能会不断自我续命。消息与活跃时间
			// 在同一次会话锁内写完，条件清理不会只看到半截状态。
			stored := session.StoredMessage{Message: userMsg, Kind: userKind, Tag: scope.Write, Origin: origin, TS: userTS}
			if err := a.store.AppendInteractive(sessionID, stored, startedAt); err != nil {
				return "", err
			}
		} else if err := a.appendKindAt(sessionID, userMsg, scope.Write, origin, userKind, userTS); err != nil {
			return "", err
		}
		attempt.userTS = userTS.Format(time.RFC3339Nano)
	}
	// 消息已经落盘（或重试复用原消息），附件从此归会话所有，失败也不能回滚。
	attachmentsKept = true
	// 重试没有新消息要追加，但真人点下重试同样算一次交互。
	if reused != nil && plugin.IsInteractive(ctx) {
		_ = a.store.SetLastActive(sessionID, startedAt)
	}

	// 组装上下文，分稳定段与易变段两层：
	//   system（环境块 + 工具约定 + 历史约定 + 启用插件的提示词片段 + 可选配置提示词）
	//   + 历史 + 本轮状态 + 本条
	// 易变的内容（当前时间、插件的每轮片段）**不进 system**，而是拼在本轮输入之前。
	// 一处改动解决两件事：模型判断「现在」时不必跨几千 token 主动比对，
	// 且 system 与历史成为整轮之间字节一致的前缀，提示词缓存才可能命中。
	msgs := make([]llm.Message, 0, len(history)+2)
	parts := []string{envContext(opts.Lang, opts.Workdir), toolRulesFor(opts.Lang), historyRulesFor(opts.Lang)}
	parts = append(parts, a.plugins.SystemPrompts()...)
	if opts.SystemPrompt != "" {
		parts = append(parts, opts.SystemPrompt)
	}
	msgs = append(msgs, llm.Message{Role: llm.RoleSystem, Content: strings.Join(parts, "\n\n")})
	// pinned 与 msgs 一一对应，标记预算裁剪时不能丢的消息（system 与压缩摘要）
	pinned := []bool{true}
	// 历史里补上时间的信号，两种：日期翻篇处标一行绝对日期（dayMark），隔得久的地方
	// 标一行间隔（gapNote）。原文不变，只改发出去的副本。
	//
	// 落点分两种。用户消息直接前置，这是既有做法。角色自己开口的那一轮没有用户消息可
	// 依附——心跳注入的提示是一次性输入，后续上下文里已被剔掉——于是单独插一条程序
	// 标注。那类主动开口的话此前一点时间信号都没有，而「昨天说的明天」多半正是那么说
	// 出口的：第二天读到它时，没有任何东西表明那句话不是刚说的。
	var lastTS time.Time
	var markedDay string
	// pending 是还没找到落点的标注。工具结果那几条中间插不得：Anthropic 侧连续的
	// user 消息会合并成一条，tool_result block 必须排在最前，中间夹一段文字就把它们
	// 拆散了。跨零点的那种轮次因此把标注顺延到下一个能插的位置——历史正好以工具结果
	// 结尾时（轮次被中断）就丢掉，那种残缺的尾巴不值得为它多开一条路径。
	var pending string
	breakable := true // 上一条消息有没有还挂着的工具调用
	for _, h := range visibleHistory(history, scope) {
		m := h.Message
		a.hydrateImages(sessionID, &m, opts.Lang)
		// 文件说明单独成一条消息，不拼进用户消息或摘要正文：它只是访问线索，
		// 预算不够时应当能先被裁掉。磁盘上的 Files 引用不受影响。
		if m.Role == llm.RoleUser && len(m.Files) > 0 {
			if fnote := a.fileNote(sessionID, m.Files, opts.Lang); fnote != "" {
				msgs = append(msgs, llm.Message{Role: llm.RoleUser, Content: fnote})
				pinned = append(pinned, false)
			}
		}
		note := pending
		pending = ""
		if !h.TS.IsZero() {
			// 日界线按每条消息自己的时间戳生成，不能被「时间不倒退」的条件吞掉：
			// 压缩后旧图片消息排在今天的摘要之后，它仍需要自己的日期，否则原文里
			// 的「明天」会被当成今天。
			if d := h.TS.Format("2006-01-02"); d != markedDay {
				markedDay = d
				note += dayMark(opts.Lang, h.TS) + "\n"
			}
			// 间隔与「最近一条消息」只取最大值；重排到后面的旧消息不推进 lastTS，
			// 否则下一轮状态块会把刚发生的对话说成十几小时前。
			if lastTS.IsZero() || !h.TS.Before(lastTS) {
				note += gapNote(opts.Lang, lastTS, h.TS)
				lastTS = h.TS
			}
		}
		switch {
		case note == "":
		case m.Role == llm.RoleUser:
			m.Content = note + m.Content
		case m.Role == llm.RoleTool || !breakable:
			pending = note
		default:
			msgs = append(msgs, llm.Message{Role: llm.RoleUser, Content: strings.TrimRight(note, "\n")})
			pinned = append(pinned, false)
		}
		breakable = len(m.ToolCalls) == 0
		msgs = append(msgs, m)
		pinned = append(pinned, h.Kind == session.KindSummary)
	}
	// 本轮状态块拼在用户输入前面，落盘的那条（userMsg）保持原样不受影响
	wireUser := userMsg
	if reused != nil {
		wireUser.Images = reusedImages
	} else if len(images) > 0 {
		wireUser.Images = make([]llm.ImagePart, len(refs))
		for i, img := range images {
			wireUser.Images[i] = img
			wireUser.Images[i].Name = refs[i].Name
			wireUser.Images[i].Size = refs[i].Size
		}
	}
	var sinceLast time.Duration
	if !lastTS.IsZero() {
		sinceLast = startedAt.Sub(lastTS)
	}
	filePrefix := ""
	if note := a.fileNote(sessionID, fileRefs, opts.Lang); note != "" {
		filePrefix = note + "\n\n"
	}
	wireUser.Content = turnStateBlock(opts.Lang, startedAt, sinceLast, a.plugins.TurnPrompts(ctx, ev)) +
		"\n\n" + filePrefix + userMsg.Content
	msgs = append(msgs, wireUser)
	pinned = append(pinned, false)

	var guard toolGuard
	toolsRan := false
	// 轮次从这里起已经落盘了本轮用户输入并注入过程序侧的状态块：失败时由插件观察
	// 者决定怎样处置。ToolsRan 标明失败前是否已经执行过工具（可能改过外部世界），
	// 入口被预算拦下与可见域否决都发生在此之前，不会走到这里。
	defer func() {
		if runErr == nil {
			return
		}
		a.plugins.NotifyTurnAbort(ctx, plugin.TurnAbortEvent{
			SessionID:   sessionID,
			Origin:      origin,
			Interactive: plugin.IsInteractive(ctx),
			UserInput:   userInput,
			HasMedia:    mediaSent || audioSent,
			ToolsRan:    toolsRan,
			Err:         runErr,
			StartedAt:   startedAt,
			EndedAt:     clock.Now(ctx),
		})
	}()
	// started 表示这一轮已经拿到过模型响应：工具在响应之后执行，于是中途被预算拦下
	// 的轮次可能已经动过外部世界，发起方不能再把任务当作「没有发生」回滚。它同时是
	// stream 里复查预算的前提：首次请求的检查点在前面落盘之前，那里被拦不会留下痕迹；
	// 此后每次请求（含换备用模型）都要重查，见 stream。
	started := false
	for turn := 0; turn < opts.MaxTurns; turn++ {
		r, err := a.stream(ctx, targets, opts, msgs, pinned, started, emit)
		if err != nil {
			// 失败尝试的用量由 stream 在每次 streamOne 之后就地入账（见那里的注释）：
			// 这里再记一次会把最后一笔失败记两遍。
			// 给插件一个把失败转成正常回复的机会（如角色扮演场景把内容拦截
			// 演成一句走神）。转译成功即按正常轮次收尾，原始错误进会话注记。
			// 本轮已经发出去的图片要挂在转译出来的那条 assistant 消息上，
			// 否则图片一路送到了、会话里却没有它。
			text, ok := a.translateFailure(ctx, sessionID, scope.Write, origin, r.content, err, pendingMedia, pendingAudio, emit)
			if !ok {
				return "", err
			}
			pendingMedia = nil
			pendingAudio = nil
			a.endTurn(ctx, plugin.TurnEndEvent{
				SessionID:   sessionID,
				Origin:      origin,
				Interactive: true, // 转译只发生在真人在场的轮次
				UserInput:   userInput,
				FinalText:   text,
				HasMedia:    mediaSent || audioSent,
				StartedAt:   startedAt,
				EndedAt:     clock.Now(ctx),
			})
			return text, nil
		}
		// 拿到响应了：这一轮从这里开始可能已经做过事（工具紧接着执行）。
		started = true
		if r.usage != nil {
			// 记录实测用量（供 /status 展示与自动压缩判断）
			_ = a.store.SetUsage(sessionID, &session.Usage{
				PromptTokens:     r.usage.PromptTokens,
				CompletionTokens: r.usage.CompletionTokens,
				CachedTokens:     r.usage.CachedTokens,
				CacheWriteTokens: r.usage.CacheWriteTokens,
			})
			// 账本按「每次请求」记：一轮里的多次模型响应各自入账，而不只留末尾一次。
			a.recordUsage(ctx, usage.KindTurn, r.provider, r.model, r.usage)
		}

		// reasoning 一并持久化并留在上下文里：带工具调用时 DeepSeek 要求回传，
		// Anthropic 则要求原样回传带签名的思考块（reasoningBlocks）
		assistant := llm.Message{
			Role:            llm.RoleAssistant,
			Content:         r.content,
			Reasoning:       r.reasoning,
			ReasoningBlocks: r.blocks,
			ResponsesItems:  r.rawItems,
			ResponsesOrigin: r.rawOrigin,
			ToolCalls:       r.toolCalls,
		}
		// 本轮已经发出去的图片与语音挂在 assistant 消息上：只给界面看，不进模型上下文
		media := pendingMedia
		pendingMedia = nil
		audio := pendingAudio
		pendingAudio = nil
		// 落盘用脱敏后的副本：含只应在当轮出现的内容的工具只在当轮把原文给模型，
		// 后续轮次从历史里读到的是替身。当轮内存里的 assistant 保持原文。
		storedAssistant := a.redactStoredAssistant(ctx, assistant)
		if err := a.appendMedia(ctx, sessionID, storedAssistant, scope.Write, origin, media, audio); err != nil {
			return "", err
		}
		msgs = append(msgs, assistant)
		pinned = append(pinned, false)

		// 过程通知：每轮模型响应的完整思考链与工具调用批次（发起方装了回调才有）。
		// 工具通知只带名字——参数与结果可能载有隐私，转发与否不该由核心替接收方决定。
		if noteFn := plugin.TurnNotesFrom(ctx); noteFn != nil {
			if strings.TrimSpace(r.reasoning) != "" {
				noteFn(plugin.TurnNote{Kind: plugin.NoteThinking, Text: r.reasoning})
			}
			if len(r.toolCalls) > 0 {
				names := make([]string, 0, len(r.toolCalls))
				for _, call := range r.toolCalls {
					names = append(names, call.Name)
				}
				noteFn(plugin.TurnNote{Kind: plugin.NoteToolCalls, Tools: names})
			}
		}

		if len(r.toolCalls) == 0 {
			// 无工具调用，本轮结束
			a.maybeAutoCompact(ctx, primary, helper, opts, sessionID, r.usage, emit)
			a.endTurn(ctx, plugin.TurnEndEvent{
				SessionID:   sessionID,
				Origin:      origin,
				Interactive: plugin.IsInteractive(ctx),
				UserInput:   userInput,
				FinalText:   r.content,
				HasMedia:    mediaSent || audioSent,
				StartedAt:   startedAt,
				EndedAt:     clock.Now(ctx),
			})
			return r.content, nil
		}

		for _, call := range r.toolCalls {
			emit(Event{Type: EventToolStart, ToolCallID: call.ID, ToolName: call.Name, ToolArgs: call.Arguments})
			// 护栏先看一眼：重复的调用不执行，把「不要再提交」当场告诉模型
			result := guard.check(a.opts.Lang, call)
			if result == "" {
				var (
					done bool
					ran  bool
				)
				result, done, ran = a.execute(ctx, call)
				// 只有真的找到并执行了工具才算「已经做过事」：不存在的工具被拒
				// 不代表外部世界被改过，失败的轮次据此决定能否安全重试。
				if ran {
					toolsRan = true
					attempt.toolsRan = true
				}
				if done {
					guard.done(call)
				}
			} else {
				i18n.Logf(a.opts.Lang, "log.agent.tool_blocked", "agent: 拦下重复的工具调用 %s（本轮第 %d 次拦截）", call.Name, guard.hits)
			}
			emit(Event{Type: EventToolResult, ToolCallID: call.ID, ToolName: call.Name, ToolResult: result})

			// 当轮给模型的是原文；写进会话历史的那一份按工具的历史脱敏能力处理。
			toolMsg := llm.Message{Role: llm.RoleTool, Content: result, ToolCallID: call.ID}
			storedToolMsg := toolMsg
			storedToolMsg.Content = a.redactToolResult(ctx, call, result)
			if err := a.append(ctx, sessionID, storedToolMsg, scope.Write, origin); err != nil {
				return "", err
			}
			msgs = append(msgs, toolMsg)
			pinned = append(pinned, false)
		}

		// 护栏拦了几次仍不收尾：这一轮不会再有进展，结束它。走的是失败路径而不是
		// 「就地收尾」——前台由 FailureTranslator 演成一句走神，后台的发起方（心跳、
		// 日程）据此记一次失败并按自己的节奏重来，两边都比返回一句空话强。
		if guard.exhausted() {
			i18n.Logf(a.opts.Lang, "log.agent.tool_loop_abort", "agent: 会话 %s 的轮次因工具反复调用被中止", sessionID)
			return "", toolLoopError(a.opts.Lang)
		}
	}
	return "", fmt.Errorf("reached max_turns (%d) without a final answer", opts.MaxTurns)
}

// turnResult 是一次 LLM 调用的完整产出。
type turnResult struct {
	content   string
	reasoning string
	blocks    []llm.ReasoningBlock
	// rawItems/rawOrigin 是 Responses API 本次输出的原始 Item 与来源；只由该协议
	// 填充，随助手消息落盘，下一轮在来源一致时原样回放。
	rawItems  json.RawMessage
	rawOrigin string
	toolCalls []llm.ToolCall
	usage     *llm.Usage
	// provider/model 是本次尝试实际命中的那一项（不是主模型）：用量与失败都该
	// 记在真正被调用的模型上，否则备用模型顶上来的钱会记到主模型头上。
	provider string
	model    string
	// emitted 表示界面上已经看到过正文或思考增量。此时失败不能再换模型，
	// 否则两家的输出会拼在一轮里。
	emitted bool
}

// stream 按模型链发起一次 LLM 调用。只在尚未输出任何内容、且错误属于瞬态故障时
// 切换到下一个模型；全部失败后把最后一个错误交回上层，由现有失败收尾处理
// （交互轮次交给 FailureTranslator，后台轮次交给发起方）。
//
// started 表示这一轮此前已经拿到过响应（工具因此可能已经执行过）；attempted 表示
// 本次 stream 已经向某个模型发出过请求。两者都是这里复查预算的前提——首次请求不
// 在这里拦（检查点在 run 落盘用户消息之前），此后每次请求（工具循环的下一轮，或
// 主模型失败后换备用模型）都要重新问一次。
func (a *Agent) stream(ctx context.Context, targets []ModelTarget, opts Options, msgs []llm.Message, pinned []bool, started bool, emit func(Event)) (turnResult, error) {
	var lastErr error
	var last turnResult
	// attempted 记的是「已经发出过请求」，不是「拿到过响应」：主模型可能先上报用量
	// 再返回可重试错误，那一笔钱已经入账，备用模型不能因此免费放行。
	attempted := false
	for i, t := range targets {
		if t.Provider == nil {
			continue
		}
		// 后台轮次在轮次中途的每次请求前重新问一次预算：一轮工具循环会发出好几次
		// 请求，中途用尽就该停下；主模型失败后换备用模型也一样——失败那次可能已经
		// 花掉额度。首次请求的检查点在 run 落盘用户消息之前：那时被拦还什么都没写，
		// 回滚重试不会重复；放在这里则会留下一条没有回复的会话记录。前台一轮允许
		// 走完——用户正等着一个完整答复，半途报「到上限了」比多花这一轮更糟。
		//
		// 已经发出过请求却在这里被拦，错误必须报成「轮次已开始」：调度器据此不回滚
		// 任务，额度恢复后不会把同一件事再做一遍（那一笔请求的钱也已经花掉了）。
		if !plugin.IsInteractive(ctx) && (started || attempted) {
			if err := a.budgetBlocked(ctx, false, true); err != nil {
				return last, err
			}
		}
		attempted = true
		r, err := a.streamOne(ctx, t.Provider, withTargetOptions(opts, t.Options), msgs, pinned, emit)
		// 无论成败都先记下这次尝试命中的模型，再决定是否重试：失败那一笔同样
		// 落在真正被调用的那一项上。
		r.provider = t.ProviderName
		r.model = t.Options.Model
		last = r
		if err == nil {
			return r, nil
		}
		// 失败尝试报过用量就地入账：备用链还会接着往下走，这一笔的钱已经花掉了；
		// 等到上层再记就只能记住最后一笔。成功那笔仍由 run 记（它还要更新
		// session.Meta.LastUsage），这里只管失败。
		a.recordUsage(ctx, usage.KindTurn, t.ProviderName, t.Options.Model, r.usage)
		lastErr = err
		if !llm.IsTransientError(err) || ctx.Err() != nil || r.emitted {
			return r, err
		}
		if i+1 < len(targets) {
			i18n.Logf(opts.Lang, "log.agent.fallback", "agent: %s 调用失败，改用 %s：%v",
				targetLabel(t, i), targetLabel(targets[i+1], i+1), err)
		}
	}
	if lastErr == nil {
		lastErr = fmt.Errorf("%s", i18n.T(opts.Lang, "agent.err.no_model_target", "没有可用的模型"))
	}
	return last, lastErr
}

func withTargetOptions(opts Options, m ModelOptions) Options {
	opts.Model = m.Model
	opts.Temperature = m.Temperature
	opts.MaxTokens = m.MaxTokens
	opts.Thinking = m.Thinking
	opts.ContextLength = m.ContextLength
	return opts
}

func targetLabel(t ModelTarget, i int) string {
	if t.Label != "" {
		return t.Label
	}
	if t.Options.Model != "" {
		return t.Options.Model
	}
	return fmt.Sprintf("#%d", i+1)
}

// streamOne 是单次模型调用；fallback 的选择由 stream 负责。
func (a *Agent) streamOne(ctx context.Context, provider llm.Provider, opts Options, msgs []llm.Message, pinned []bool, emit func(Event)) (turnResult, error) {
	var r turnResult
	// 未声明窗口时保持原有请求，已知窗口按该候选自己的预算裁剪。
	if opts.ContextLength > 0 {
		msgs = trimToBudget(opts, msgs, pinned)
	}
	req := llm.ChatRequest{
		Model:       opts.Model,
		Messages:    msgs,
		Tools:       a.toolSpecs(),
		Temperature: opts.Temperature,
		MaxTokens:   opts.MaxTokens,
		Thinking:    opts.Thinking,
	}
	// 调试用：发出本次调用的完整请求体。序列化失败不影响对话，静默跳过即可
	if promptTraceEnabled(ctx) {
		if raw, err := marshalPromptTrace(req); err == nil {
			emit(Event{Type: EventPrompt, Prompt: raw})
		}
	}
	events, err := provider.ChatStream(ctx, req)
	if err != nil {
		return turnResult{}, err
	}

	preview := plugin.ReplyPreviewFrom(ctx)
	for ev := range events {
		switch ev.Type {
		case llm.EventContentDelta:
			r.emitted = true
			r.content += ev.Content
			emit(Event{Type: EventDelta, Content: ev.Content})
			if preview != nil {
				preview(r.content) // 本次响应到目前为止的全文，见 plugin.WithReplyPreview
			}
		case llm.EventReasoningDelta:
			r.emitted = true
			r.reasoning += ev.Content
			emit(Event{Type: EventThinking, Content: ev.Content})
		case llm.EventToolCalls:
			r.toolCalls = ev.ToolCalls
		case llm.EventReasoning:
			r.blocks = ev.Reasoning
		case llm.EventUsage:
			r.usage = ev.Usage
		case llm.EventDone:
			if len(ev.RawItems) > 0 {
				r.rawItems = ev.RawItems
				r.rawOrigin = ev.RawOrigin
			}
		case llm.EventError:
			// 半截产出随错误一起交回：内容不作数（调用方不落盘），
			// 但界面上增量已经流出去了，失败善后需要知道这一点。
			return r, ev.Err
		}
	}
	if err := ctx.Err(); err != nil {
		// 带着已经收到的用量返回：用户取消时那一次请求的钱也已经花掉了，
		// 上层（stream）据此入账。注意这里通常拿不到 usage——OpenAI 的实现在
		// 取消时根本不会补发 usage 事件，能记到的是取消前已经发过的那一笔。
		return r, err
	}
	return r, nil
}

// translateFailure 在模型调用失败后给插件一个把失败转成一句正常回复的机会
// （经 Manager.TranslateFailure，单所有者）。成功时：文本以增量事件送出、以正常
// 助手消息落盘（带本轮可见域标签），原始错误转入会话注记——注记只给人看、
// 永不进模型上下文，真相因此不丢。
//
// 只在真人在场的轮次尝试：后台轮次没人看，转译白费一次模型调用，还会把失败
// 伪装成成功、干扰发起方（如心跳按报错跳过本拍）的判断。用户主动取消（ctx
// 已作废）也不转译——那不是失败，而且转译自己也需要这个 ctx。
//
// partial 是失败前已经流出去的半截文本：它不落盘（与失败路径一致），但界面上
// 已经显示了，转译文本得另起一段接在后面，避免两段话粘成一句。
//
// media 是本轮在失败前已经发出去的图片：转译既然把这一轮按成功收尾，图片就得
// 跟着落进会话，否则消息通道收到了、网页界面却看不到。
func (a *Agent) translateFailure(ctx context.Context, sessionID, tag, origin, partial string, cause error, media []llm.ImagePart, audio []llm.FilePart, emit func(Event)) (string, bool) {
	if !plugin.IsInteractive(ctx) || ctx.Err() != nil {
		return "", false
	}
	text, ok := a.plugins.TranslateFailure(ctx, plugin.TurnFailure{SessionID: sessionID, Err: cause})
	if !ok || text == "" {
		return "", false
	}
	out := text
	if strings.TrimSpace(partial) != "" {
		out = "\n\n" + text
	}
	emit(Event{Type: EventDelta, Content: out})
	if err := a.appendMedia(ctx, sessionID, llm.Message{Role: llm.RoleAssistant, Content: text}, tag, origin, media, audio); err != nil {
		// 落不了盘就退回原始错误：界面已经流出的台词与历史会不一致，
		// 但那是磁盘故障级别的场景，一致性让位于把问题报出来。
		return "", false
	}
	note := i18n.Tf(a.opts.Lang, "agent.notice.failure_translated",
		"本轮模型调用失败，回复由插件转译生成。原始错误：%s", cause.Error())
	if err := a.AppendNotice(ctx, sessionID, note); err != nil {
		i18n.Logf(a.opts.Lang, "log.agent.notice_failed", "写失败转译注记失败: %v", err)
	}
	return text, true
}

// maybeAutoCompact 在上下文占用达到窗口阈值时自动压缩会话。
//
// 判据取「实测用量」与「全量历史估算」的较大者。实测用量只反映本轮实际发出的、
// 已按可见域过滤过的上下文；只看它的话，一个上下文很小的可见域会让整个会话永不触发
// 压缩，而其它可见域的历史仍在无限增长、记忆提炼也永不发生。偏早压缩无害——压缩本来
// 就是上下文溢出时的保底手段。
func (a *Agent) maybeAutoCompact(ctx context.Context, primary []ModelTarget, helper *ModelTarget, opts Options, sessionID string, usage *llm.Usage, emit func(Event)) {
	if opts.ContextLength <= 0 {
		return
	}
	used := 0
	if usage != nil {
		used = usage.PromptTokens + usage.CompletionTokens
	}
	if _, history, err := a.store.Get(sessionID); err == nil {
		if est := EstimateHistoryTokens(messagesOf(history)); est > used {
			used = est
		}
	}
	if float64(used) < float64(opts.ContextLength)*AutoCompactThreshold {
		return
	}
	emit(Event{Type: EventCompactStart})
	wrapped := func(ev Event) {
		if ev.Type == EventDelta {
			emit(Event{Type: EventCompactDelta, Content: ev.Content})
		}
	}
	if err := a.compact(ctx, primary, helper, opts, sessionID, wrapped); err != nil {
		emit(Event{Type: EventCompactDone, Error: err.Error()})
		return
	}
	emit(Event{Type: EventCompactDone})
}

// estimateTokens 粗略估算消息 token 数：UTF-8 字节数 / 3
// （中文约 1 字 1 token，对英文略偏高，作为安全裕量）。
func estimateTokens(m llm.Message) int {
	n := len(m.Content) + len(m.Reasoning) + len(m.ResponsesItems)
	for _, tc := range m.ToolCalls {
		n += len(tc.Name) + len(tc.Arguments)
	}
	// 图片按固定预算估：真实视觉 token 随尺寸与 detail 变化，这里只求给裁剪
	// 留出余量，不能按字节数算——2 MB 的图会被估成几十万 token。
	return n/3 + 8 + len(m.Images)*1500
}

// hydrateImages 把历史消息里的图片引用读回内存。读不出来的图片直接丢掉并记日志，
// 不让一张损坏的附件拖垮整段历史。
func (a *Agent) hydrateImages(sessionID string, m *llm.Message, lang string) {
	if len(m.Images) == 0 {
		return
	}
	kept := make([]llm.ImagePart, 0, len(m.Images))
	for _, img := range m.Images {
		if len(img.Data) == 0 && img.Name != "" {
			data, err := a.store.ReadImage(sessionID, img.Name)
			if err != nil {
				i18n.Logf(lang, "log.agent.image_load_failed", "agent: 读取聊天图片 %s 失败（已跳过）: %v", img.Name, err)
				continue
			}
			img.Data = data
		}
		if len(img.Data) == 0 {
			continue
		}
		kept = append(kept, img)
	}
	m.Images = kept
}

// saveFiles 把本轮文件写进会话附件目录，返回只含落盘引用的副本。落盘名是
// 相对会话的，路径在组装上下文时才解析，导出/导入或换机器后仍然有效。
func (a *Agent) saveFiles(sessionID string, files []llm.FilePart, lang string) ([]llm.FilePart, []string, error) {
	if len(files) == 0 {
		return nil, nil, nil
	}
	refs := make([]llm.FilePart, 0, len(files))
	created := make([]string, 0, len(files))
	for _, f := range files {
		stored, err := a.store.PutFile(sessionID, f.Name, f.Data)
		if err != nil {
			return nil, created, fmt.Errorf("%s: %w", i18n.T(lang, "agent.err.save_file", "保存聊天文件失败"), err)
		}
		created = append(created, stored)
		refs = append(refs, llm.FilePart{
			Name:      f.FileName(),
			Stored:    stored,
			MediaType: f.MediaType,
			Size:      len(f.Data),
		})
	}
	return refs, created, nil
}

// fileNote 按当前会话目录把文件引用解析成绝对路径，生成给模型看的说明。
// 读不到路径只记日志并跳过该文件，不让一条坏引用拖垮整轮上下文。
func (a *Agent) fileNote(sessionID string, files []llm.FilePart, lang string) string {
	if len(files) == 0 {
		return ""
	}
	lines := make([]string, 0, len(files))
	for _, f := range files {
		if f.Stored == "" {
			continue
		}
		path, err := a.store.FilePath(sessionID, f.Stored)
		if err != nil {
			i18n.Logf(lang, "log.agent.file_path_failed", "agent: 解析聊天文件路径失败（已跳过）: %v", err)
			continue
		}
		lines = append(lines, i18n.Tf(lang, "agent.file.received",
			"用户发来文件「%s」（%s，%s），已保存到 %s。",
			f.FileName(), f.MediaType, humanFileSize(f.Size), path))
	}
	return strings.Join(lines, "\n")
}

func humanFileSize(n int) string {
	switch {
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%.1f KB", float64(n)/(1<<10))
	default:
		return fmt.Sprintf("%d B", n)
	}
}

// inputBudget 为输出和协议开销预留空间。
func inputBudget(contextLength, maxTokens int) int {
	return contextLength - maxTokens - 2048
}

// trimToBudget 在超出上下文预算时，从最旧的对话轮次（以 user 消息开头）开始整轮丢弃，
// 始终保留 system 消息与最近的轮次，保证 tool_calls 与 tool 结果不会被拆散。
//
// pinned 与 msgs 一一对应，标记不可丢弃的消息；含被钉住消息的轮次会被跳过，继续找
// 更近的轮次来丢。压缩摘要要钉住：它代表的是一大段已被物理删除的历史，丢掉它等于
// 永久失忆，代价远高于丢一轮普通对话。pinned 可以为 nil（等同全部不钉）。
func trimToBudget(opts Options, msgs []llm.Message, pinned []bool) []llm.Message {
	// 预留后预算不足时，所有可丢弃的旧轮次都要裁掉。
	budget := inputBudget(opts.ContextLength, opts.MaxTokens)
	total := 0
	for _, m := range msgs {
		total += estimateTokens(m)
	}
	if total <= budget || len(msgs) < 2 {
		return msgs
	}

	isPinned := func(i int) bool { return i < len(pinned) && pinned[i] }
	// msgs[0] 为 system，永不参与裁剪；其后按 user 消息切分轮次
	turns := turnStarts(msgs)

	drop := make([]bool, len(msgs))
	// 末项是哨兵，倒数第二项才是当前轮起点。
	for ti := 0; ti+2 < len(turns) && total > budget; ti++ {
		start, end := turns[ti], turns[ti+1]
		skip := false
		for i := start; i < end; i++ {
			if isPinned(i) {
				skip = true
				break
			}
		}
		if skip {
			continue
		}
		for i := start; i < end; i++ {
			drop[i] = true
			total -= estimateTokens(msgs[i])
		}
	}

	out := make([]llm.Message, 0, len(msgs))
	for i, m := range msgs {
		if !drop[i] {
			out = append(out, m)
		}
	}
	return out
}

// turnStarts 返回各轮次在 msgs 中的起始下标，末尾附上 len(msgs) 作为哨兵。
// 轮次以 user 消息为界；msgs[0] 是 system，不算在内。
func turnStarts(msgs []llm.Message) []int {
	var starts []int
	for i := 1; i < len(msgs); i++ {
		// 第一条无论角色都作为首轮起点：历史可能以非 user 消息开头
		if len(starts) == 0 || msgs[i].Role == llm.RoleUser {
			starts = append(starts, i)
		}
	}
	if len(starts) == 0 {
		return nil
	}
	return append(starts, len(msgs))
}

// toolSpecs 每次请求时从启用插件动态生成工具声明（运行时开关天然生效）。
func (a *Agent) toolSpecs() []llm.ToolSpec {
	enabled := a.plugins.EnabledTools()
	specs := make([]llm.ToolSpec, 0, len(enabled))
	for _, t := range enabled {
		specs = append(specs, llm.ToolSpec{
			Name:        t.Name(),
			Description: t.Description(),
			Schema:      t.Schema(),
		})
	}
	return specs
}

// execute 跑一个工具。第二个返回值报告这次调用是否已经「用掉了」：成功，或者失败
// 但明确不可重试（可能已送达、被用户拒绝、参数错误）都为真，同名同参的重试会被
// 护栏拦下；可安全重试的失败（超时、临时连接失败）为假，模型可以用原参数再试。
// 第三个返回值报告是否真的找到了工具并开始执行：不存在的工具不算已执行。
func (a *Agent) execute(ctx context.Context, call llm.ToolCall) (string, bool, bool) {
	tool, ok := a.plugins.FindTool(call.Name)
	if !ok {
		return fmt.Sprintf("error: unknown tool %q", call.Name), true, false
	}
	result, err := tool.Execute(ctx, call.Arguments)
	if err != nil {
		// 错误也作为结果反馈给模型；有部分输出时一并保留（命令非零退出、超时）。
		msg := fmt.Sprintf("error: %v", err)
		if result != "" {
			msg = result + "\n" + msg
		}
		retryable := plugin.IsRetryable(err)
		if retryable {
			// 模型受系统提示约束，不会主动重试同一个调用；可重试的失败必须明说。
			msg += prompt.T(a.opts.Lang, "prompt.core.tool_guard.retryable", guardRetryableZH)
		}
		return msg, !retryable, true
	}
	if result == "" {
		result = "(empty output)"
	}
	return result, true, true
}

// redactStoredAssistant 返回写进会话历史的助手消息副本：实现了 ToolHistoryRedactor
// 的工具调用参数会被换成不含正文的替身。参数一旦改写过，原始 ResponsesItems 就不能
// 再原样回放——里面同样存着 function_call.arguments，会绕过这里的改写——因此连同
// 来源一起清掉，后续由改写后的 ToolCalls 重建。没有工具需要脱敏时原样返回。
//
// 脱敏能力按全部已注册工具给出，独立于插件此刻是否启用：工具声明与执行仍受开关
// 控制，但已经发出的提示可能让模型调用刚被关闭的工具，落盘前仍须脱敏。
func (a *Agent) redactStoredAssistant(ctx context.Context, m llm.Message) llm.Message {
	if len(m.ToolCalls) == 0 {
		return m
	}
	redactors := a.plugins.ToolRedactors()
	if len(redactors) == 0 {
		return m
	}
	var masked []llm.ToolCall
	for i, call := range m.ToolCalls {
		red, ok := redactors[call.Name]
		if !ok {
			continue
		}
		args := red.RedactArgs(ctx, call.Arguments)
		if bytes.Equal(args, call.Arguments) {
			continue
		}
		if masked == nil {
			masked = make([]llm.ToolCall, len(m.ToolCalls))
			copy(masked, m.ToolCalls)
		}
		masked[i].Arguments = args
	}
	if masked == nil {
		return m
	}
	m.ToolCalls = masked
	m.ResponsesItems = nil
	m.ResponsesOrigin = ""
	return m
}

// redactToolResult 返回写进会话历史的工具回执：实现了 ToolHistoryRedactor 的工具
// 可以把其中的正文换成替身。当轮内存里的结果保持原文；脱敏能力同样取自全部已注册
// 工具，不随启用开关变化。
func (a *Agent) redactToolResult(ctx context.Context, call llm.ToolCall, result string) string {
	red, ok := a.plugins.ToolRedactors()[call.Name]
	if !ok {
		return result
	}
	return red.RedactResult(ctx, call.Arguments, result)
}

// append 落盘一条消息。tag 是本轮的可见域标签，一轮内的 user / assistant / tool
// 消息必须使用同一个值，否则 tool_use 与 tool_result 会被过滤拆散。
// origin 是本轮的发起方（同样整轮一致），空串 = 前台界面。
func (a *Agent) append(ctx context.Context, sessionID string, msg llm.Message, tag, origin string) error {
	return a.appendKind(ctx, sessionID, msg, tag, origin, "")
}

// appendMedia 落盘一条带出站图片的消息。media 是助手这一轮发出去的图片引用，
// 只给界面看（见 session.StoredMessage.Media），不随历史进入模型上下文。
func (a *Agent) appendMedia(ctx context.Context, sessionID string, msg llm.Message, tag, origin string, media []llm.ImagePart, audio []llm.FilePart) error {
	return a.store.Append(sessionID, session.StoredMessage{
		Message: msg, Tag: tag, Origin: origin, Media: media, Audio: audio, TS: clock.Now(ctx),
	})
}

// appendKind 用 ctx 里的钟给消息盖时间戳。历史里的「距上一条消息」与日界线都由
// 这些时间戳推出来，因此只要换了钟，「隔了三天再开口」就不必另写一套逻辑。
func (a *Agent) appendKind(ctx context.Context, sessionID string, msg llm.Message, tag, origin, kind string) error {
	return a.appendKindAt(sessionID, msg, tag, origin, kind, clock.Now(ctx))
}

// appendKindAt 用给定的时间戳落盘：本轮之后要按这个时间戳认出这条用户消息
// （见 RunRetry），不能落盘时取一次、事后又取一次。
func (a *Agent) appendKindAt(sessionID string, msg llm.Message, tag, origin, kind string, ts time.Time) error {
	return a.store.Append(sessionID, session.StoredMessage{Message: msg, Kind: kind, Tag: tag, Origin: origin, TS: ts})
}
