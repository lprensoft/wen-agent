// Package heartbeat 按可动态调整的间隔定时唤醒模型，在最近活跃的会话上跑一轮心跳对话。
//
// 心跳轮次带上系统提示词与全部启用插件的提示词（RunTurn 的天然组装），输出直接落进
// 目标会话。心跳自身不算「活跃」：落点判定只看真人交互的轮次，否则心跳会不断自我续命。
// 动态心跳开启时，节奏由模型自己定：它在对话里用 set_heartbeat_interval 说下次隔多久
// 再开口——该等还是该催，模型在上下文里看得比任何外部判定都清楚。无人聊天时另有一个
// 内置的衰减定时器每 15 分钟把间隔放缓一档，直到最慢间隔：那时没有新的对话可判断，
// 机械退避就够了，为此再打一次模型是白花钱。
//
// 心跳同时是「开口理由」公告板（internal/cue）的消费方：别的插件投递了值得主动
// 说的事（如天气刚下起雨）时，下一拍提前到最快间隔，理由随心跳提示词一并交给模型
// ——主动开口从纯时间驱动变成有事可说的理由驱动。
package heartbeat

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"wen/internal/atomicfile"
	"wen/internal/availability"
	"wen/internal/clock"
	"wen/internal/cue"
	"wen/internal/i18n"
	"wen/internal/plugin"
	"wen/internal/prompt"
)

// 配置默认值。
const (
	defBaseMinutes = 30
	defMinMinutes  = 5
	defMaxMinutes  = 120
)

// defaultPrompt 是心跳提示词的默认值，用户可在设置页改成任何内容。
const defaultPrompt = `【心跳】这是一次定时唤醒，当前没有新的用户消息。请回顾本会话的进展：
- 若有未完成的任务、值得跟进的事项或需要主动提醒用户的内容，直接说给用户听；
- 若确实无事可说，用一句简短的话表明你还在即可，不要编造进展。
若你判断下次该早些或晚些再开口，用 set_heartbeat_interval 定下时间；
对方要去睡或长时间离开时，用 pause_heartbeat 暂停到合适的时候再醒。`

// defaultContexts 是情境提示词的默认值：内置一个「生活」情境作范例——角色扮演
// 场景下让角色在无人时过自己的日子，同时示范配置格式。用户可改可删；清空保存后
// 就没有情境（FieldText 的空串是合法取值，不会长回来）。
//
// 「过自己的日子」不是新机制：心跳轮次本来就带全部启用插件的工具，场景、心情这类
// 状态模型顺手就能更新，缺的只是一句引导。措辞对工具存在与否不作假设——有就用，
// 没有这句话自然落空。
const defaultContexts = `[生活]
【心跳】这是一次定时唤醒，没有新的用户消息。先过自己的日子，再决定要不要开口：
- 回想从上次到现在你自己在做什么、此刻在哪、心情与状态如何——你的生活在对话之外
  也在继续。有可以记录场景、心情、身体状态的工具就顺手把变化更新进去，变化的幅度
  要与实际过去的时间相称。有日程表时你此刻在做什么以[今日安排]为准，不另编行程；
  尚未排定时不要宣布今天的行程。
- 然后看有没有值得对对方说的：惦记的事、答应过的跟进、刚发生的变化。有就自然地
  说，像随手给人发消息那样，一两句就好，不必汇报你刚更新的状态。
- 没有就保持安静，输出空回复即可。不编造进展，不为了说话而说话。
下次该早些或晚些醒就用 set_heartbeat_interval 定；对方要睡或长时间离开、或者你自己
困了要睡时，用 pause_heartbeat 暂停到合适的时候。`

// beatTimeout 是单次心跳轮次的时长上限。
const beatTimeout = 10 * time.Minute

// decayEvery 是空闲衰减定时器的周期：无人聊天时每次触发都把间隔放缓一档。
const decayEvery = 15 * time.Minute

// decaySlack 容忍 ticker 抖动：定时器可能比计划时刻早几毫秒触发，不能因此把这一轮
// 检查当成「还没到」而跳过。虚拟时间没有抖动，但两条路径用同一套判据。
const decaySlack = time.Second

// busyRetryDelay 是心跳撞上会话忙、且还有理由待说时的重试间隔。不能立刻重试
// （会话还锁着，会打转），也不能等常规间隔（临期提醒会过期）。真人轮次收尾时
// 会清掉它，让会话一空出来就重试。
const busyRetryDelay = 30 * time.Second

// Plugin 是心跳插件。有状态：Init 会被反复调用（SetConfig），所有字段由 mu 保护，
// 重入时先停掉上一轮循环再起新的。
type Plugin struct {
	mu sync.Mutex

	// clock 非 nil 表示时间由外部推进（评测）。单独一把锁：nowTime 会在持有
	// p.mu 的路径里被调用，共用 p.mu 会自锁。
	clockMu sync.Mutex
	clock   clock.Clock
	// manual 为真时不启自己的循环，后台工作由 RunBackground 驱动。
	manual bool

	// 配置（Init 写入）
	lang     string // 进程语言，注入片段与工具文本据此取用
	base     time.Duration
	minIv    time.Duration
	maxIv    time.Duration
	prompt   string
	dynamic  bool
	contexts map[string]string // 情境名 → 覆盖用的心跳提示词

	// 能力与路径（Init 写入）
	stateDir   string
	runTurn    plugin.RunTurnFunc
	newSession plugin.NewSessionFunc
	sessions   plugin.SessionQuery // 只读：挑选最近活跃的会话
	compactPct int                 // 睡着时整理上下文的门槛（占自动压缩点的百分比），0 = 不整理
	compact    plugin.CompactFunc
	status     plugin.StatusFunc
	notice     plugin.NoticeFunc

	// 运行状态
	cur        time.Duration // 当前心跳间隔（持久化到 state.json）
	adjusted   bool          // cur 是动态判定调整出来的，而非基础间隔的副本
	lastActive time.Time     // 最近一次真人交互轮次的时间
	lastBeat   time.Time
	// lastBeatAt 是上一次心跳真正发生的时刻。lastBeat 是倒计时起点，真人开口会把它
	// 重置到那一刻、重启补跳又会把它拽进宽限期，都不能代表「上次心跳」。提示词里的
	// 「距上次心跳」只认这个值。
	lastBeatAt time.Time
	// firstBeatAt 是首次启用那一拍的截止时刻；零值表示首拍已经发生或没有待发的首拍。
	// 它独立于 lastBeat：公告板提前唤醒按 lastBeat+minIv 算，不能因为首拍把 lastBeat
	// 回拨到过去而绕过用户设的最快间隔。
	firstBeatAt time.Time
	lastDecay   time.Time // 上一次空闲衰减检查的计划时刻（按 decayEvery 推进，不跟随实际处理时刻）
	// clockGen 每收到一次倒计时重设就加一，即使新时刻没有前移（延迟到达的轮次
	// 结束通知会带早于本次尝试的时间戳）。撞忙结果回来时凭它认出「这次尝试的
	// 起点已经不是当前倒计时」，不去回滚别人刚定下的节奏。
	clockGen uint64
	// stateSeq 给每次状态快照编号（p.mu 内递增）；提交由 stateWriteMu 串行，
	// 只有编号更新的快照能落盘，避免先取快照、后写盘的旧状态覆盖新状态。
	stateSeq     uint64
	stateWriteMu sync.Mutex
	stateWritten uint64
	// beatRetryAt 是会话忙跳过、且目标会话还有可读理由待说时的下一次重试时刻；
	// beatRetrySession 是那次撞忙的会话，OnSessionIdle 凭它认出「锁真的放开了」。
	// 只在内存里：重启后公告板本就空了，没有要重试的理由。
	beatRetryAt      time.Time
	beatRetrySession string
	// pendingResetSession / pendingResetAt：远程 IM 的真人轮次在轮次锁内收尾，
	// 此时重置倒计时会连带清掉撞忙重试，让心跳立刻再撞一次。先把「该重置到何时」
	// 记下，等 OnSessionIdle 在解锁之后执行。
	pendingResetSession string
	pendingResetAt      time.Time
	// sessionIdleGen 记录每个会话锁释放过几次。撞忙的结果回到 beatAt 时，若这一
	// 次尝试期间已经收到解锁通知，说明会话可能已经空了，不该再等满退避。
	sessionIdleGen map[string]uint64
	curContext     string    // 当前情境（模型经工具切换，持久化）
	pausedUntil    time.Time // 暂停到某时刻（模型经工具设定；真人一说话即清除）
	pausedAt       time.Time // 暂停设于何时（重启后判断暂停是否仍有效要用）
	// 本轮心跳从公告板取走的开口理由：TurnPrompt 在可见域裁决之后按可读域领取，
	// 轮次失败时由 settleCues 放回。单独一把锁，TurnPrompt 不在 p.mu 内。
	cueMu     sync.Mutex
	takenCues []cue.Cue
	// 可见域按会话保存，不存成全局一份：并发会话按**结束**顺序回调，而活跃度按
	// **开始**时间排序，全局一份会被先开始、后结束的会话覆盖掉真正的目标会话。
	// 调度时用 LastActive 选中的会话去查，查不到按不限制处理。
	cueScopes   map[string]plugin.Scope
	cueFallback plugin.Scope // 没有会话身份可依附时的兜底（升级前的行为：不限制）
	// 这段暂停里角色自己也在睡（见 sleep.go）。asleep 与 sleepCompacted 持久化，
	// compactRetryAt 只在内存里——重启丢掉的只是一次重试的等待。
	asleep         bool
	sleepCompacted bool
	compactRetryAt time.Time
	// sleepGen 是这一觉的代号：每结束或开始一段暂停就加一。睡着时的整理在锁外跑，
	// 回来时凭它认出「还是不是同一觉」，旧任务不往新一觉上回写状态。
	sleepGen uint64
	// budgetPaused 表示上一拍因为本月用量预算用尽而没有发出。它只在内存里，也不
	// 参与调度时刻：预算用尽的那一拍已经算过去了，下一拍仍按正常间隔。下一次成功
	// 的轮次或用户调高预算后它自然清掉，状态行据此说明「后台为什么安静」。
	budgetPaused bool

	unsubAvail func() // 撤销对忙碌公告板的订阅
	// 忙碌的来去（见 busyHoldoffAt）：上次看到的忙到何时，以及忙实际结束于何时。
	busySeen    bool
	busyUntil   time.Time
	busyEndedAt time.Time

	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup
	wake   chan struct{}
}

func New() *Plugin { return &Plugin{} }

// nowTime 返回心跳视角的「现在」：注入钟优先，否则系统时间。
// 单独用 clockMu，便于在持有 p.mu 的路径里调用。
func (p *Plugin) nowTime() time.Time {
	p.clockMu.Lock()
	c := p.clock
	p.clockMu.Unlock()
	if c != nil {
		return c.Now()
	}
	return time.Now()
}

func (p *Plugin) Name() string { return "heartbeat" }

func (p *Plugin) Category() string { return plugin.CategoryBackground }

func (p *Plugin) Description() string {
	return "定时唤醒模型在最近活跃的会话上执行心跳提示词，节奏可由模型自己按对话情况设定"
}

func (p *Plugin) SystemPrompt() string { return "" }

// TurnPrompt 把当前的主动开口节奏亮给模型。工具描述里写了「话题正热就调短」，
// 但普通对话轮次里模型此前根本看不到当前间隔——看不见现状，判据就永远不会触发，
// 实测它只在「去睡了」「等一小时」这类对话里有明确文本信号的时刻才调节奏。
// 固定节奏时不注入：调整会被工具拒绝，亮出来只会诱导模型去调。
func (p *Plugin) TurnPrompt(ctx context.Context, ev plugin.TurnEvent) (string, error) {
	// 真人轮次的可见域在裁决后就记下，不等轮次收尾：用户在生成中途点停止时
	// Agent 直接返回、不会再走 OnTurnEnd，而人格状态在轮次开始时就已经切过。
	if plugin.IsInteractive(ctx) {
		p.observeCueScope(ev.SessionID, plugin.ScopeFrom(ctx), clock.Now(ctx))
	}
	p.mu.Lock()
	lang, cur, dynamic := p.lang, p.cur, p.dynamic
	var paused string
	if until := p.pausedUntil.Sub(clock.Now(ctx)); until > 0 {
		paused = p.pauseStateLocked(plugin.IsInteractive(ctx), until)
	}
	p.mu.Unlock()
	text := ""
	switch {
	case !dynamic || cur <= 0:
	case paused != "":
		text = paused
	default:
		text = prompt.Tf(lang, "prompt.heartbeat.state",
			"[心跳]\n无人说话时你约每 %s主动开口一次；与当下聊天的热度不相称时，用 set_heartbeat_interval 调整。",
			humanDur(lang, cur))
	}
	if plugin.TurnOriginFrom(ctx) == p.Name() {
		if cues := p.takeCues(ctx, ev.SessionID); len(cues) > 0 {
			text = withCues(lang, text, cues)
		}
	}
	return text, nil
}

// takeCues 按本轮已裁决的可见域领取开口理由，其余留在公告板上。
//
// 这里而不是 beat() 里领取，是因为只有走到这一步才知道目标轮次落在哪个人格上：
// 表人格的心跳不该读到里人格的私密约定，里人格的提醒也不该被这一轮消费掉。
func (p *Plugin) takeCues(ctx context.Context, sessionID string) []cue.Cue {
	sc := plugin.ScopeFrom(ctx)
	cues := cue.TakeFor(clock.Now(ctx), func(c cue.Cue) bool { return c.VisibleTo(sc) })
	p.cueMu.Lock()
	p.rememberScopeLocked(sessionID, sc)
	if len(cues) > 0 {
		p.takenCues = append(p.takenCues, cues...)
	}
	p.cueMu.Unlock()
	return cues
}

// pullScopeSnapshot 取下一拍该落的会话的可见域，供调度器判断理由值不值得提前。
//
// 目标会话按会话库的 LastActive 选，与真正心跳落点是同一个规则；每个会话的可见域
// 各存一份，并发会话谁先结束都不会把对方那份盖掉。目标会话还没跑过任何轮次时按
// 不限制处理——那一拍的分歧留给 TurnPrompt 按当轮裁决过滤。
func (p *Plugin) pullTarget() (string, plugin.Scope) {
	id := ""
	if p.sessions != nil {
		if got, _, err := p.sessions.LastActive(); err == nil {
			id = got
		}
	}
	return id, p.scopeForSession(id)
}

// scopeForSession 返回一个会话最近一次裁决出的可见域。没有记录时按不限制
// 处理；空会话 id 回落到没有身份可依附时的兜底。
func (p *Plugin) scopeForSession(sessionID string) plugin.Scope {
	p.cueMu.Lock()
	defer p.cueMu.Unlock()
	if sessionID != "" {
		if sc, ok := p.cueScopes[sessionID]; ok {
			return sc
		}
		return plugin.Scope{}
	}
	return p.cueFallback
}

// sessionCuePending 判断某个会话此刻是否能读到待说的理由。撞忙时用它决定要不要
// 回滚心跳起点：只有这个会话真读得到的理由才值得为它重试。
func (p *Plugin) sessionCuePending(sessionID string, now time.Time) bool {
	sc := p.scopeForSession(sessionID)
	return cue.PendingFor(now, func(c cue.Cue) bool { return c.VisibleTo(sc) })
}

// rememberScopeLocked 记下一个会话的可见域，返回是否发生了变化。
func (p *Plugin) rememberScopeLocked(sessionID string, sc plugin.Scope) bool {
	if sessionID == "" {
		changed := !sameScope(p.cueFallback, sc)
		p.cueFallback = sc
		return changed
	}
	if p.cueScopes == nil {
		p.cueScopes = make(map[string]plugin.Scope)
	}
	if old, ok := p.cueScopes[sessionID]; ok && sameScope(old, sc) {
		return false
	}
	p.cueScopes[sessionID] = sc
	return true
}

// observeCueScope 记下某个会话本轮裁决出的可见域，供调度器判断理由值不值得提前
// 叫醒。
//
// 只靠「上一次心跳的可见域」会漏掉人格切换：用户切到里人格后，调度器仍按表人格
// 判断，里人格的提醒就可能错过提前唤醒、一直等到常规间隔。按会话记而不是全局记，
// 是因为并发会话按结束顺序回调：表人格会话先开始、后结束时，全局那份会被它盖掉，
// 而下一拍实际落在后开始、先结束的里人格会话上。实际领取仍在 TurnPrompt 里按当轮
// 裁决过滤，这份缓存只影响「要不要提前」。
//
// 锁序与 nextBeatAt 一致：先 p.mu 后 cueMu，避免与持 p.mu 读快照的调度路径互锁。
func (p *Plugin) observeCueScope(sessionID string, sc plugin.Scope, now time.Time) {
	p.mu.Lock()
	p.cueMu.Lock()
	changed := p.rememberScopeLocked(sessionID, sc)
	wake := p.wake
	p.cueMu.Unlock()
	p.mu.Unlock()
	if wake == nil {
		return
	}
	// 这个会话的可见域没变也要叫醒：真人轮次可能把落点换到另一个已有缓存的
	// 会话上（如切回里人格的 IM 会话），下一拍的目标变了。只在公告板还有待发
	// 理由时才有意义——没有理由时落点不影响任何提前判断。
	if !changed && !cue.Pending(now) {
		return
	}
	select {
	case wake <- struct{}{}:
	default:
	}
}

// OnSessionIdle 在会话轮次锁真正释放后收到通知：撞忙的那次重试不必再等满
// 退避间隔。OnTurnEnd 仍在锁内，不能在那里清——那时重试只会再撞一次忙。
func (p *Plugin) OnSessionIdle(_ context.Context, sessionID string) {
	p.mu.Lock()
	if p.sessionIdleGen == nil {
		p.sessionIdleGen = make(map[string]uint64)
	}
	p.sessionIdleGen[sessionID]++
	// 远程 IM 的真人轮次把倒计时重置推迟到这里：锁已经释放，清掉撞忙重试
	// 不会再让心跳撞上同一个锁。重置后的起点也在这里补一次落盘——OnTurnEnd
	// 那次快照拿到的还是重置前的 lastBeat。
	var dir string
	var st state
	reset := p.pendingResetSession == sessionID
	if reset {
		at := p.pendingResetAt
		p.pendingResetSession, p.pendingResetAt = "", time.Time{}
		p.resetClockLocked(at)
		dir, st = p.snapshotStateLocked()
	}
	clearRetry := p.beatRetrySession == sessionID
	if clearRetry {
		p.beatRetrySession = ""
		p.beatRetryAt = time.Time{}
	}
	wake := p.wake
	p.mu.Unlock()

	if reset {
		p.commitState(dir, st)
	}
	if !reset && !clearRetry {
		return
	}
	if wake == nil {
		return
	}
	select {
	case wake <- struct{}{}:
	default:
	}
}

// idleGenLocked 返回一个会话已收到多少次解锁通知。调用方需持有 p.mu。
func (p *Plugin) idleGenLocked(sessionID string) uint64 {
	if p.sessionIdleGen == nil {
		return 0
	}
	return p.sessionIdleGen[sessionID]
}

var _ plugin.SessionIdleObserver = (*Plugin)(nil)

// sameScope 区分 nil 与空的白名单：nil 表示不限制，空切片只可读共享域。
func sameScope(a, b plugin.Scope) bool {
	if a.Write != b.Write || (a.Read == nil) != (b.Read == nil) {
		return false
	}
	return slices.Equal(a.Read, b.Read)
}

// settleCues 收尾本轮领取的理由：成功即已送达，失败放回公告板等下一拍。
func (p *Plugin) settleCues(ok bool) {
	p.cueMu.Lock()
	cues := p.takenCues
	p.takenCues = nil
	p.cueMu.Unlock()
	if ok {
		return
	}
	for _, c := range cues {
		cue.Post(c)
	}
}

// Tools 一律返回工具，不按「动态心跳」开关增减：Tools 在插件注册时就会被调用
// （那时还没 Init），按运行期状态增减会让工具名的冲突检查看到一张空表。
// 关掉动态心跳时由工具自己拒绝并说明理由。
func (p *Plugin) Tools() []plugin.Tool {
	return []plugin.Tool{&setIntervalTool{p: p}, &pauseTool{p: p}}
}

func (p *Plugin) ConfigFields() []plugin.ConfigField {
	return []plugin.ConfigField{
		{
			Key: "interval_minutes", Label: "基础心跳间隔（分钟）", Type: plugin.FieldInt,
			Default: defBaseMinutes, Min: plugin.IntPtr(1), Max: plugin.IntPtr(1440),
			Description: "启用或重新配置后的初始心跳间隔",
		},
		{
			Key: "prompt", Label: "心跳提示词", Type: plugin.FieldText, Default: defaultPrompt,
			Description: "每次心跳作为输入执行的内容，连同系统提示词与已启用插件的提示词一起发给模型。" +
				"末尾会自动附上「距上次对话」的时长，提示词里不必再写「很久没聊」这类模糊措辞",
		},
		{
			Key: "dynamic", Label: "动态心跳", Type: plugin.FieldBool, Default: true,
			Description: "允许角色自己定下次主动开口的时间、或暂停一段时间，并在无人聊天时逐步放缓到最慢间隔；关闭则固定按基础间隔，角色也改不动",
		},
		{
			Key: "context_prompts", Label: "情境提示词", Type: plugin.FieldText, Default: defaultContexts,
			Description: "按情境给心跳配不同的提示词。每段以「[情境名]」单独起一行，之后的行是该情境的内容，" +
				"可写多段（如 [睡前] [闲聊] [干活]），由角色自行切换，说「默认」切回上面的提示词。" +
				"默认内置一个「生活」情境作范例（角色在无人时过自己的日子），可改可删；清空则始终用上面的提示词。",
		},
		{
			Key: "min_minutes", Label: "最快间隔（分钟）", Type: plugin.FieldInt,
			Default: defMinMinutes, Min: plugin.IntPtr(1), Max: plugin.IntPtr(1440),
			Description: "角色把节奏调快时，最快不超过这个",
		},
		{
			Key: "max_minutes", Label: "最慢间隔（分钟）", Type: plugin.FieldInt,
			Default: defMaxMinutes, Min: plugin.IntPtr(1), Max: plugin.IntPtr(2880),
			Description: "角色调慢、以及无人聊天时自动放缓的上限",
		},
		{
			Key: "sleep_compact_percent", Label: "睡着时整理上下文的门槛（%）", Type: plugin.FieldInt,
			Default: defSleepCompactPercent, Min: plugin.IntPtr(0), Max: plugin.IntPtr(100),
			Description: "角色自己去睡（暂停时说明自己也在睡）二十分钟后，若会话上下文已达自动压缩点的这个比例，" +
				"就趁睡着压缩一次，免得在聊天中途被自动压缩打断。每次整理是一次真实的模型调用，被叫醒就不做。填 0 表示不整理",
		},
	}
}

// Init 应用配置并（重）启动心跳循环。可重入：先停掉上一轮循环。
func (p *Plugin) Init(ictx plugin.InitContext, cfg map[string]any) error {
	base := time.Duration(plugin.CfgInt(cfg, "interval_minutes", defBaseMinutes)) * time.Minute
	minIv := time.Duration(plugin.CfgInt(cfg, "min_minutes", defMinMinutes)) * time.Minute
	maxIv := time.Duration(plugin.CfgInt(cfg, "max_minutes", defMaxMinutes)) * time.Minute
	if minIv > base || base > maxIv {
		return fmt.Errorf(i18n.T(ictx.Lang, "plugin.heartbeat.err.range",
			"心跳间隔需满足 最快(%v) ≤ 基础(%v) ≤ 最慢(%v)"), minIv, base, maxIv)
	}
	if ictx.StateDir == "" {
		return fmt.Errorf("%s", i18n.T(ictx.Lang, "plugin.heartbeat.no_state_dir",
			"没有可用的持久化目录，无法记录心跳状态"))
	}
	if ictx.RunTurn == nil {
		return fmt.Errorf("%s", i18n.T(ictx.Lang, "plugin.heartbeat.no_run_turn",
			"当前环境不支持插件发起对话轮次"))
	}
	if ictx.Sessions == nil {
		return fmt.Errorf("%s", i18n.T(ictx.Lang, "plugin.heartbeat.no_sessions",
			"当前环境不支持会话查询"))
	}

	p.Stop() // 重入：先停上一轮循环，避免两套定时器并行

	p.clockMu.Lock()
	p.clock = ictx.Clock
	p.clockMu.Unlock()

	p.mu.Lock()
	defer p.mu.Unlock()
	// 同一状态目录的重载接着内存里的最新状态：暂停等操作可能已经更新内存并取了
	// 快照、只是还没落盘，磁盘上的旧值不能把这次更新盖掉。换目录才从磁盘读。
	hot := p.stateDir != "" && p.stateDir == ictx.StateDir

	p.lang = ictx.Lang
	p.manual = ictx.ManualTime
	p.base, p.minIv, p.maxIv = base, minIv, maxIv
	p.prompt = plugin.CfgString(cfg, "prompt", defaultPrompt)
	p.dynamic = plugin.CfgBool(cfg, "dynamic", true)
	p.contexts = parseContexts(cfgRawText(cfg, "context_prompts", defaultContexts))
	p.stateDir = ictx.StateDir
	p.runTurn = ictx.RunTurn
	p.newSession = ictx.NewSession
	p.sessions = ictx.Sessions
	p.compactPct = plugin.CfgInt(cfg, "sleep_compact_percent", defSleepCompactPercent)
	p.compact, p.status, p.notice = ictx.Compact, ictx.Status, ictx.Notice

	// 只有真正停用后重新启用（或状态来源变了）才丢掉旧的重试与人格缓存：停用
	// 期间世界仍在变，旧重试会绕过新配置的最快间隔，旧人格缓存会让停用期间切过
	// 人格的会话继续按旧域过滤。运行中保存配置的热重载没有停用这回事，人格缓存
	// 仍然有效——清掉它会让其他人格的提醒被当成「可见域未知」而提前叫醒心跳；
	// 但待执行的重试要按新的调度参数重算，旧退避不能比新的最快间隔还早。
	if !ictx.Reload || !hot {
		p.beatRetryAt, p.beatRetrySession = time.Time{}, ""
		p.pendingResetSession, p.pendingResetAt = "", time.Time{}
		p.cueMu.Lock()
		p.cueScopes = nil
		p.cueFallback = plugin.Scope{}
		p.cueMu.Unlock()
	}

	// 间隔与倒计时起点都接着上次：只存间隔是不够的，「每 60 分钟一次」还得知道
	// 「上次是几点」才推得出下一次。
	var st state
	if hot {
		st = p.stateLocked()
	} else {
		st = p.loadStateLocked()
	}
	p.cur, p.adjusted = st.resolve(p.base, p.dynamic, p.normalize)
	p.lastActive = p.probeLastActiveLocked()
	now := p.nowTime()
	p.lastBeat = p.resumeLastBeat(st.LastBeat, p.lastActive, now)
	p.firstBeatAt = p.resumeFirstBeat(st, p.lastActive, now)
	// 只认真正记过心跳的时刻。旧状态没有这个字段时留零：宁可第一次醒来先不报
	// 「距上次心跳」，也不能把 LastBeat（可能只是首次启用时写下的倒计时起点）
	// 当成一次真实心跳。
	p.lastBeatAt = st.LastBeatAt
	p.lastDecay = p.nowTime()
	// 情境跟着状态走；配置里已经删掉的情境名不保留，否则 beat 会去查一个不存在的键
	if _, ok := p.contexts[st.Context]; ok {
		p.curContext = st.Context
	} else {
		p.curContext = ""
	}
	// 暂停同属动态节奏：关掉动态心跳就没有「模型定的暂停」可言。
	// 设下暂停之后真人说过话的话，说话那刻已把暂停清掉——重启不该让它复活，
	// 所以要对照「暂停设于何时」而不能只看「暂停到何时」。
	p.clearPauseLocked()
	if p.dynamic && st.PausedUntil.After(p.nowTime()) && !p.lastActive.After(st.PausedAt) {
		p.pausedUntil, p.pausedAt = st.PausedUntil, st.PausedAt
		p.asleep, p.sleepCompacted = st.Asleep, st.SleepCompacted
	} else if p.dynamic && !st.PausedUntil.IsZero() && !p.lastActive.After(st.PausedAt) {
		// 暂停在停机期间到点了：等同「睡醒」（见 beat），节奏回基础值。
		// 不走这条的话，睡前的节奏会越过一整个暂停期存活下来。
		p.cur, p.adjusted = p.base, false
	}
	// 公告板只在内存里，重启后由这里按恢复出来的暂停重新宣布「睡着」。此时自己的订阅
	// 已在开头的 Stop 里撤掉、新的还没装，持锁写不会叫到自己。
	p.publishSleepLocked()

	// 起点当场落盘，别等第一次心跳才写：否则「启用后还没跳过一次就重启」这一段
	// 时间里状态文件仍是空的，倒计时又会从头开始。persistState 不碰 p.mu，
	// 在锁内直接调是安全的，且写完即返回，不会脱离 Init 的生命周期。
	p.commitState(p.snapshotStateLocked())

	p.ctx, p.cancel = context.WithCancel(context.Background())
	p.wake = make(chan struct{}, 1)
	if p.manual {
		// 手动时间线：不启循环、不订阅公告板，RunBackground 会显式驱动。
		return nil
	}
	p.wg.Add(1)
	go p.loop(p.ctx, ictx.Ready)
	// 公告板来了新理由就叫醒循环重算下一拍。锁序恒为 p.mu → cue 内部锁
	// （Post 的回调在 cue 锁外发起），不成环
	cue.SetNotify(p.onCue)
	// 忙碌状态变了（活动开始、提前结束）同样叫醒循环。回调只往这一轮的叫醒通道里投
	// 一下、**不取 p.mu**：心跳自己会在持锁时宣布「睡着」，回调要是取锁就是自锁。
	wake := p.wake
	p.unsubAvail = availability.Subscribe(func() {
		select {
		case wake <- struct{}{}:
		default:
		}
	})
	return nil
}

// onCue 在公告板有新理由时叫醒循环，让 nextBeatLocked 的提前逻辑立即生效。
func (p *Plugin) onCue() {
	p.mu.Lock()
	wake := p.wake
	p.mu.Unlock()
	if wake == nil {
		return
	}
	select {
	case wake <- struct{}{}:
	default:
	}
}

// Stop 停止心跳循环。只做取消与有界等待，符合 Stoppable 契约。
// 叫醒回调一并卸下：插件已停，公告板再叫也没有循环可醒。「睡着」也从忙碌公告板上
// 撤掉——心跳关了就没有人负责把她叫醒，消息通道不该再按一段没人管的睡眠扣消息。
func (p *Plugin) Stop() {
	cue.SetNotify(nil)
	p.mu.Lock()
	cancel, unsub := p.cancel, p.unsubAvail
	p.cancel, p.unsubAvail = nil, nil
	p.mu.Unlock()
	if unsub != nil {
		unsub()
	}
	availability.Clear(availSource)
	if cancel != nil {
		cancel()
		p.wg.Wait() // 循环体内所有阻塞点都挂在 ctx 上，取消后即刻返回
	}
}

// ---------- 状态持久化（state.json） ----------

// state 是重启后要接着用的东西：当前间隔、倒计时起点，以及上一次心跳真正发生的
// 时刻（两者不是一回事，见 LastBeatAt）。
//
// 此前只存了间隔，Init 把倒计时清零重算，于是重启比心跳间隔更频繁时，心跳一次都
// 不会触发。定时类状态一律记「上一次发生的时刻」而不是「还剩多久」——进程内的
// 定时器只是执行手段，不是状态载体。
type state struct {
	// seq 只在内存里存在：快照序号，用于拒绝过期写盘。
	seq             uint64 `json:"-"`
	IntervalSeconds int    `json:"interval_seconds"`
	// Adjusted 表示上面那个间隔是动态判定**调整出来**的，而不只是当时基础间隔的
	// 一份副本。少了这一位，两者在文件里长得一模一样，于是「上一次的基础间隔」
	// 会盖住新配的基础间隔——设置页上那一项就永远改不动了。
	Adjusted bool      `json:"adjusted,omitempty"`
	LastBeat time.Time `json:"last_beat,omitempty"`
	// LastBeatAt 是上一次心跳真正发生的时刻。与 LastBeat 分开：后者倒数计时用，
	// 真人说话会把它重置到谈话时刻，重启补跳又会把它拽进宽限期；提示词里的
	// 「距上次心跳」不能拿它算。
	LastBeatAt time.Time `json:"last_beat_at,omitempty"`
	// FirstBeatAt 是首次启用那一拍的截止时刻。与 LastBeat 分开：它只影响第一拍，
	// 不参与倒计时起点，公告板提前唤醒因此不会把首拍拉到最快间隔之前。
	FirstBeatAt time.Time `json:"first_beat_at,omitempty"`
	// Context 是模型切到的情境（对应配置里的情境提示词名）。
	Context string `json:"context,omitempty"`
	// PausedUntil / PausedAt：暂停到何时、设于何时。要恢复暂停必须两个都看——
	// 设下之后真人说过话的话暂停已被清除，只看「到何时」会让它跨重启复活。
	PausedUntil time.Time `json:"paused_until,omitempty"`
	PausedAt    time.Time `json:"paused_at,omitempty"`
	// Asleep：这段暂停里角色自己也在睡；SleepCompacted：这一觉已经整理过上下文，
	// 重启后不再来一次。两者都只在暂停仍有效时才有意义。
	Asleep         bool `json:"asleep,omitempty"`
	SleepCompacted bool `json:"sleep_compacted,omitempty"`
}

// resolve 定出本次启动的心跳间隔，以及它是不是一个动态判定挣来的节奏。
//
// 只有「开着动态心跳」且「确实调整过」时才沿用持久化值——那才是需要跨重启保住的
// 东西。关掉动态心跳、或者根本没调整过，一律跟随基础间隔：此时没有任何节奏可保，
// 沿用旧值只会让用户改了基础间隔却看不到变化。
func (st state) resolve(base time.Duration, dynamic bool, normalize func(time.Duration) time.Duration) (time.Duration, bool) {
	if !dynamic || !st.Adjusted || st.IntervalSeconds <= 0 {
		return base, false
	}
	return normalize(time.Duration(st.IntervalSeconds) * time.Second), true
}

// startupGrace 是重启后补心跳的宽限期。
//
// 关机时长超过心跳间隔时，恢复后「早就该心跳了」，循环会立刻补上一次。补是对的
// ——心跳的语义是隔一阵子主动开口，提示词里还会带上真实间隔——但不该在服务刚起来
// 的那一秒就开口：那时人多半正打算自己说话，调试期间反复重启尤其明显。
const startupGrace = 2 * time.Minute

// firstBeatDelay 是首次启用后的第一拍延迟。
//
// 此前首次启用会等满一个完整间隔（默认半小时），而这一拍很可能新建一个会话：
// 用户看到的是一个没有任何标题的新会话自己冒出来，既不知道为什么，也不知道该
// 等多久。给一次「见面礼」——先短一点醒来一次，让侧栏那条会话有内容、有来历；
// 间隔本身仍按配置走，这里只影响第一拍。实际值取它与「最快间隔」中较长者，
// 再不超过当前间隔：用户把最快间隔调大，同样是在说「别太频繁」。
const firstBeatDelay = 5 * time.Minute

// resumeLastBeat 定出重启后的倒计时起点。
//
// 取「上次心跳」与「上次真人对话」中较晚的一个：真人聊完会重置心跳时钟
// （见 OnTurnEnd），而那个时刻记在会话元数据里，因此不必在轮次收尾的同步路径上
// 写盘——那条路径要求快速返回，每轮多一次写盘不值得。
func (p *Plugin) resumeLastBeat(lastBeat, lastActive, now time.Time) time.Time {
	last := lastBeat
	if lastActive.After(last) {
		last = lastActive
	}
	if last.IsZero() {
		// 没有先前状态（首次启用）：起点就是此刻。首拍那一次短延迟独立记在
		// firstBeatAt 里，不能把 lastBeat 回拨到过去——公告板提前唤醒按
		// lastBeat+minIv 算，回拨会让首拍绕过最快间隔。
		return now
	}
	if earliest := now.Add(startupGrace - p.cur); last.Before(earliest) {
		return earliest // 已经过期，补一次，但至少等到宽限期之后
	}
	return last
}

// resumeFirstBeat 定出首次启用那一拍的截止时刻；零值表示没有待发的首拍。
//
// 只在该插件还没有真正心跳过（LastBeatAt 为零）时有意义。它与 lastBeat 分开，
// 是为了让「首拍提前」不影响倒计时起点，也就不会影响公告板按最快间隔提前唤醒。
func (p *Plugin) resumeFirstBeat(st state, lastActive, now time.Time) time.Time {
	if !st.LastBeatAt.IsZero() {
		return time.Time{} // 已经真正心跳过，没有首拍这回事了
	}
	first := st.FirstBeatAt
	if st.LastBeat.IsZero() && lastActive.IsZero() {
		// 全新启用：给一次见面礼，但不短于最快间隔、不超过当前间隔。
		d := max(firstBeatDelay, p.minIv)
		if p.cur > 0 && d > p.cur {
			d = p.cur
		}
		return now.Add(d)
	}
	if first.IsZero() {
		return time.Time{}
	}
	if !lastActive.IsZero() && lastActive.After(st.LastBeat) {
		// 装好之后已经有人说过话：首拍的见面礼过期了，按正常间隔走。
		return time.Time{}
	}
	// 截止时刻要按**当前**配置重新校验：用户把最快间隔调大之后，旧的 5 分钟
	// 截止不能继续用；把基础间隔调小之后，也不能晚于一个完整间隔。
	if !st.LastBeat.IsZero() {
		lower := st.LastBeat.Add(max(firstBeatDelay, p.minIv))
		var upper time.Time
		if p.cur > 0 {
			upper = st.LastBeat.Add(p.cur)
			if lower.After(upper) {
				lower = upper
			}
		}
		if first.Before(lower) {
			first = lower
		}
		if !upper.IsZero() && first.After(upper) {
			first = upper
		}
		if first.After(now) {
			return first
		}
		// 首拍已经过期：服务刚起来的那几秒不该立刻开口，补一次但要过宽限期；
		// 同时不能早于刚算出的下限。
		ret := now.Add(startupGrace)
		if ret.Before(lower) {
			ret = lower
		}
		return ret
	}
	if first.After(now) {
		return first
	}
	// 首拍已经过期：服务刚起来的那几秒不该立刻开口，补一次但要过宽限期。
	return now.Add(startupGrace)
}

func (p *Plugin) statePath() string { return filepath.Join(p.stateDir, "state.json") }

// loadStateLocked 读上次的状态；文件缺失或损坏时返回零值，由调用方回退。
func (p *Plugin) loadStateLocked() state {
	raw, err := os.ReadFile(p.statePath())
	if err != nil {
		return state{}
	}
	var st state
	if json.Unmarshal(raw, &st) != nil {
		return state{}
	}
	return st
}

// snapshotStateLocked 取出该落盘的内容。调用方需持有 p.mu，写盘在锁外做——
// 持锁写盘会让调用方只能另起 goroutine 绕开自锁，而那种写会脱离插件的生命周期，
// 在插件停掉之后才落地（测试里表现为临时目录清理时「目录非空」）。
// 每份快照带一个递增序号，写盘按序号提交，见 commitState。
func (p *Plugin) snapshotStateLocked() (string, state) {
	p.stateSeq++
	st := p.stateLocked()
	st.seq = p.stateSeq
	return p.stateDir, st
}

// stateLocked 把当前内存状态拍成一份快照（不分配序号）。热重载要接着内存里
// 的最新状态走，而不是磁盘上可能还没追上的旧值。调用方需持有 p.mu。
func (p *Plugin) stateLocked() state {
	return state{
		IntervalSeconds: int(p.cur / time.Second),
		Adjusted:        p.adjusted,
		LastBeat:        p.lastBeat,
		LastBeatAt:      p.lastBeatAt,
		FirstBeatAt:     p.firstBeatAt,
		Context:         p.curContext,
		PausedUntil:     p.pausedUntil,
		PausedAt:        p.pausedAt,
		Asleep:          p.asleep,
		SleepCompacted:  p.sleepCompacted,
	}
}

// commitState 按快照顺序提交状态文件。
//
// 更新在 p.mu 内串行发生并分配序号，写盘可以在锁外；暂停、调间隔这类路径会先
// 取快照再解锁再写，旧快照完全可能晚于新快照落盘。只有序号比已提交值更新的
// 快照才允许写，重启时读到的因此总是最后一次状态更新的结果。
func (p *Plugin) commitState(dir string, st state) {
	p.stateWriteMu.Lock()
	defer p.stateWriteMu.Unlock()
	if st.seq <= p.stateWritten {
		return
	}
	p.stateWritten = st.seq
	persistState(dir, st)
}

// persistState 写状态文件。失败只影响下次启动的初值，不值得让调用方失败。
func persistState(dir string, st state) {
	if dir == "" {
		return
	}
	_ = os.MkdirAll(dir, 0o755)
	raw, _ := json.Marshal(st)
	_ = atomicfile.WriteFile(filepath.Join(dir, "state.json"), raw, 0o644)
}

// normalize 把一个算出来的间隔规整成像样的心跳节奏：先取整到分钟，再限幅到
// 配置的最快与最慢之间。所有对 p.cur 的写入都必须经过它。
//
// 取整不是美观问题。衰减每次乘 1.5，而 Duration 是纳秒精度的整数，于是
// 5m → 7m30s → 11m15s → 16m52.5s → 37m58.125s，每衰减一次多一位精度，最后落到
// 一个谁也没配过、也读不出意义的数上。三个间隔配置项的单位都是分钟、最小 1 分钟，
// 亚分钟的精度用户根本表达不出来，保留它只是把浮点噪声当成了信息。加快那一路的
// 对折同理。取整同时让状态文件里的旧值（按秒存）在加载时一并规整。
//
// 顺序是先取整后限幅：反过来的话取整可能把值推到边界之外。
func (p *Plugin) normalize(iv time.Duration) time.Duration {
	iv = iv.Round(time.Minute)
	if iv < p.minIv {
		return p.minIv
	}
	if iv > p.maxIv {
		return p.maxIv
	}
	return iv
}

// probeLastActiveLocked 从会话元数据推最近一次真人交互时间，进程重启后衰减判定不失忆。
func (p *Plugin) probeLastActiveLocked() time.Time {
	last, err := p.sessions.LastInteraction()
	if err != nil {
		return time.Time{}
	}
	return last
}
