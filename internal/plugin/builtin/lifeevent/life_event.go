// Package lifeevent 是「生活事件发生器」：让角色的一天里有来自外部的输入——
// 朋友主动找她、家里来电话、同事临时叫她吃饭——而不是完全自导自演。
//
// 形状沿用 health 的「代码管时间、模型管判断」：代码按间隔与概率挑时刻、判忙、
// 顺延与去重；到点先问模型「到底发生了什么」，再让角色在一次真实轮次里应对它。
//
// 事件**不**直接写进别人的库。落点（人物近况、日程、现场）由角色自己在那一轮里
// 用既有工具记，插件之间不产生写依赖——这是本项目对插件间依赖的硬约定：只读、
// 接口窄到只答一个问题、双方用 Requires 绑定（见 people.Lookup）。
//
// 这个插件默认关闭：每件事都要醒模型一次，是「无人值守花钱」那一类。
package lifeevent

import (
	"context"
	"errors"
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
	"wen/internal/plugin/builtin/people"
	"wen/internal/prompt"
)

const (
	pluginName = "life_event"

	defaultIntervalMinutes = 120
	defaultChance          = 50
	defaultDailyCap        = 3

	// windowStartHour / windowEndHour 是可能发生外部输入的时段（本地时间）。
	// 夜里不打扰：那时候该发生的事由日程与睡眠状态管，不由这里管。
	windowStartHour = 8
	windowEndHour   = 23

	// retryDelay 是「现在不方便」时隔多久再试一次：她正忙着、正在跟人说话，
	// 或者压根没有会话可落。事件不丢，只是往后挪。
	retryDelay = 15 * time.Minute

	// startupDelay 是刚启动后的缓冲：多半有人正要说话，那时不该有事件找上门。
	startupDelay = 10 * time.Minute

	// cueTTL 是「刚才那件事」这条开口理由的有效期。过了就该算了——两小时后
	// 再提「刚才」已经不成立。
	cueTTL = 2 * time.Hour

	// pendingTTL 是一件事件从生成到送达的时限。过时就不送：那时候提起它太迟了。
	pendingTTL = 2 * time.Hour

	// recentWindow 是注入「最近发生的事」时往回看多久。
	recentWindow = 6 * time.Hour

	// maxInjected 一次最多注入几条。
	maxInjected = 3

	// maxKept 落盘时保留多少条旧事件。
	maxKept = 20

	// maxTextRunes 事件正文最多留多少字。
	maxTextRunes = 120

	// maxNames 交给模型的人名最多几个。
	maxNames = 12

	// tickInterval 是后台循环检查的节奏。事件本身以小时计，分钟级的检查足够。
	tickInterval = time.Minute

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

	lang    string      // 进程语言，注入片段与状态行据此取用
	base    string      // 插件专属持久化目录
	clock   clock.Clock // 进程时钟；评测时是手动时间线
	manual  bool        // 手动时间线：不起循环，到点由评测显式驱动
	running bool        // 有一轮检查正在跑，避免叠上

	lookup   people.Lookup       // 人物清单的只读查询（main.go 经构造函数注入）
	complete plugin.CompleteFunc // 辅助调用：模型决定「发生了什么」
	runTurn  plugin.RunTurnFunc  // 完整轮次：角色应对这件事
	sessions plugin.SessionQuery // 会话的只读窄查询

	interval time.Duration // 两次事之间的最短间隔
	chance   int           // 到点后真正发生的概率（百分比）
	dailyCap int           // 一天最多发生几件

	st state // 落盘的状态

	// delivering 登记正在进行的投递：会话 → 这一轮要带给它的事。
	// 正文要等这一轮的真实可见域裁决出来才给，所以先登记、后注入。
	delivering map[string]*delivery

	// saveMu 串行化落盘：取快照、写临时文件、替换文件是一件事，不能被两次保存插空。
	saveMu sync.Mutex

	cancel context.CancelFunc
	wg     sync.WaitGroup
}

// New 建一个插件。lookup 是人物清单的只读查询：由 main.go 经构造函数注入，
// 与 people.Lookup 的约定一样——只读、窄接口、双方用 Requires 绑定。
func New(lookup people.Lookup) *Plugin {
	return &Plugin{lookup: lookup}
}

func (p *Plugin) Name() string     { return pluginName }
func (p *Plugin) Category() string { return plugin.CategoryPersona }

func (p *Plugin) Description() string {
	return "生活事件：她的一天里会有来自外部的事——朋友的消息、家里来的电话、临时找上门的邀约；" +
		"代码按间隔与概率挑时刻，模型决定到底发生了什么"
}

// Requires 硬依赖 roleplay 与 people：没有人格就没有「她的一天」，没有人物清单
// 就无从让「朋友主动找她」。
func (p *Plugin) Requires() []string { return []string{"roleplay", "people"} }

func (p *Plugin) ConfigFields() []plugin.ConfigField {
	return []plugin.ConfigField{
		{
			Key: "interval_minutes", Label: "两次事之间的最短间隔（分钟）", Type: plugin.FieldInt,
			Description: "外部输入之间至少隔这么久。间隔太短会显得她的生活被随时打断，" +
				"太长则一天里什么都没发生。",
			Default: defaultIntervalMinutes,
			Min:     plugin.IntPtr(30),
			Max:     plugin.IntPtr(720),
		},
		{
			Key: "chance", Label: "到点后真正发生的概率（%）", Type: plugin.FieldInt,
			Description: "每次检查到点时按这个概率决定这件事是不是真的发生；没发生就再等下一轮。",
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

// Init 需要一个可写目录；没有则拒绝启用。可重入：先停上一轮循环再起新的。
func (p *Plugin) Init(ictx plugin.InitContext, cfg map[string]any) error {
	if ictx.StateDir == "" {
		return fmt.Errorf("%s", i18n.T(ictx.Lang, "plugin.life_event.no_state_dir",
			"没有可用的持久化目录，无法保存生活事件"))
	}

	p.Stop()

	p.mu.Lock()
	p.lang = ictx.Lang
	p.base = ictx.StateDir
	p.clock = ictx.Clock
	p.manual = ictx.ManualTime
	p.complete = ictx.Complete
	p.runTurn = ictx.RunTurn
	p.sessions = ictx.Sessions
	p.interval = time.Duration(plugin.CfgInt(cfg, "interval_minutes", defaultIntervalMinutes)) * time.Minute
	p.chance = plugin.CfgInt(cfg, "chance", defaultChance)
	p.dailyCap = plugin.CfgInt(cfg, "daily_cap", defaultDailyCap)
	p.mu.Unlock()

	if err := os.MkdirAll(p.base, 0o700); err != nil {
		return err
	}
	p.loadState()

	// 运行期缓存必须重新确认：停用期间用户可能换过人格，那份「这个会话上次落在哪个人格」
	// 的记录已经不准了。重新启用时按「域未知」处理，等这个会话再跑过一轮。
	if !ictx.Reload {
		p.mu.Lock()
		p.st.Scopes = nil
		p.mu.Unlock()
	}

	// 启动缓冲：刚起来的那十分钟多半有人正要说话，那时不该有事件找上门。
	now := p.nowTime()
	p.mu.Lock()
	if p.st.WaitForDailyCap && p.st.Day == now.Format(dateLayout) && p.st.DayCount < p.dailyCap {
		// 当天重新有了名额，恢复常规间隔。原本就跨夜的普通排期不受影响。
		next := clampToWindow(normalNextAt(now, p.st.LastCheck, p.interval))
		if next.Before(p.st.NextAt) {
			p.st.NextAt = next
		}
		p.st.WaitForDailyCap = false
	}
	if p.st.NextAt.IsZero() || p.st.NextAt.Before(now) {
		p.st.NextAt = now.Add(startupDelay)
	}
	p.mu.Unlock()
	p.saveState()

	// 循环起在锁内，与 cancel 的记录是同一步：分成两步的话，中间来一次 Stop
	// 会看到 cancel 还是 nil，于是这个刚起来的循环就没人停得掉了。
	var ctx context.Context
	ctx, p.cancel = context.WithCancel(context.Background())
	if p.manual {
		return nil // 手动时间线：不启循环，RunBackground 显式驱动
	}
	p.wg.Add(1)
	go p.loop(ctx)
	return nil
}

// Stop 停止后台循环。只做取消与有界等待，符合 Stoppable 契约。
func (p *Plugin) Stop() {
	p.mu.Lock()
	cancel := p.cancel
	p.cancel = nil
	p.mu.Unlock()
	if cancel != nil {
		cancel()
		p.wg.Wait() // 循环里唯一的阻塞点挂在 ctx 上，取消后即刻返回
	}
}

// Tools 本插件不提供工具：事件落在哪里，由角色在那一轮里用别人已有的工具记。
func (p *Plugin) Tools() []plugin.Tool { return nil }

// SystemPrompt 注入判据，全是静态内容。
func (p *Plugin) SystemPrompt() string { return guideFor(p.langOf()) }

// TurnPrompt 注入最近发生过的事，并顺手记住这个会话的可见域。
//
// 正在投递的那件事在这里才给正文：这一轮的真实可见域此刻才裁决出来，早一轮给的正文
// 会落进别人格那一侧——插件停用期间用户换过人格就是这种情形。人格对不上就不给，
// 事件留在待办里等切回来。
func (p *Plugin) TurnPrompt(ctx context.Context, ev plugin.TurnEvent) (string, error) {
	p.rememberScope(ev.SessionID, ev.Scope)
	s := p.snapshot()
	now := clock.NowOr(ctx, p.nowTime)

	if plugin.TurnOriginFrom(ctx) == p.Name() {
		if evd, ok := p.takeDelivering(ev.SessionID); ok {
			if p.vetoDelivery(ev.SessionID, ev.Scope, evd, s.lang) {
				return "", nil
			}
			p.markDelivery(ev.SessionID, deliveryInjected)
			return eventBlock(s.lang, evd), nil
		}
	}

	lines := recentLines(s.lang, s.st.Events, now, ev.Scope)
	if len(lines) == 0 {
		return "", nil
	}
	return stateHeaderFor(s.lang) + "\n" + strings.Join(lines, "\n"), nil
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

// ---------- 后台工作 ----------

// loop 是后台检查循环：每分钟看一眼有没有到点的检查。
func (p *Plugin) loop(ctx context.Context) {
	defer p.wg.Done()
	t := time.NewTicker(tickInterval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			now := p.nowTime()
			p.wg.Add(1)
			go func() {
				defer p.wg.Done()
				_ = p.RunBackground(ctx, now)
			}()
		}
	}
}

// NextBackgroundAt 返回下一次检查的时刻。查询不改状态：待办与排期都在落盘的状态里。
func (p *Plugin) NextBackgroundAt(now time.Time) (time.Time, bool) {
	s := p.snapshot()
	if s.st.NextAt.IsZero() {
		return now.Add(startupDelay), true
	}
	return s.st.NextAt, true
}

// RunBackground 执行 now 时刻到期的检查；手动时间线下由评测调用。
//
// ErrTurnNotStarted 与 ErrBudgetExceeded 原样上抛：前者要求保持待办、稍后再试，
// 后者要求把这一拍当作已经过去。
func (p *Plugin) RunBackground(ctx context.Context, now time.Time) error {
	p.mu.Lock()
	if p.running {
		p.mu.Unlock()
		return nil
	}
	p.running = true
	p.mu.Unlock()
	defer func() {
		p.mu.Lock()
		p.running = false
		p.mu.Unlock()
	}()
	return p.work(ctx, now)
}

// work 是到点后的全部判断。顺序即优先级：先看现在方不方便，再送已经生成好的事，
// 最后才考虑要不要生成新的。
//
// 「方不方便」那几项对生成与投递一视同仁：待投递的事件同样不该在夜里、不该在她正忙
// 或正跟人说话时送到面前。
func (p *Plugin) work(ctx context.Context, now time.Time) error {
	s := p.snapshot()
	if now.Before(s.st.NextAt) {
		return nil
	}

	// 现在方不方便把一件事送到她面前：夜里不发生，忙着不谈，正在说话也别把她叫走。
	if !p.canDeliverNow(now, s) {
		p.scheduleNext(now, schedDefer)
		return nil
	}

	// 配置热重载可能调低上限，已经生成的待办也占用实际送达当天的名额。
	if s.st.dayCount(now) >= s.dailyCap {
		if s.st.Pending != nil {
			p.dropPending()
		}
		p.scheduleNext(now, schedTomorrow)
		return nil
	}

	// 已经生成好的事优先送出去：它已经发生在过去，迟一步就少一分「刚发生」的实感。
	if s.st.Pending != nil {
		if now.Sub(s.st.Pending.At) > pendingTTL {
			// 过时作罢：那时候再提它已经不成立。
			p.dropPending()
			p.scheduleNext(now, schedNormal)
			return nil
		}
		return p.deliver(ctx, now, s, *s.st.Pending)
	}

	// 没有会话就没有「她的一天」可言——事件无处可落。
	if s.sessions == nil {
		p.scheduleNext(now, schedDefer)
		return nil
	}
	sid, _, err := s.sessions.LastActive()
	if err != nil || sid == "" {
		p.scheduleNext(now, schedDefer)
		return nil
	}

	// 这个会话的可见域：不知道是哪个人格，就不落这件事。
	sc, known := p.scopeOf(sid)
	if !known {
		// 等这个会话有过一轮对话，我们就知道了。
		p.scheduleNext(now, schedDefer)
		return nil
	}

	// 到点了也不一定有事：概率在这里。
	if roll01(rollSeed(now, s.st.LastCheck, "chance")) >= float64(s.chance)/100 {
		p.scheduleNext(now, schedNormal)
		return nil
	}

	ev := p.compose(ctx, now, s, sid, sc)
	return p.deliver(ctx, now, s, ev)
}

// compose 生成一件事：代码定性质（朋友的消息、一通电话……），模型定具体发生了什么。
//
// 辅助调用带着**整份**可见域：人物清单按可读域取，漏掉可读标签就会把只登记在里人格
// 的人名送进表人格的那件事里。
func (p *Plugin) compose(ctx context.Context, now time.Time, s settings, sid string, sc plugin.Scope) Event {
	ev := Event{
		ID:      eventID(now),
		At:      now,
		Kind:    pickKind(rollSeed(now, s.st.LastCheck, "kind")),
		Domain:  sc.Write,
		Session: sid,
		Read:    slices.Clone(sc.Read),
	}
	if s.complete == nil {
		return ev
	}
	actx := plugin.WithScope(ctx, sc)
	text, err := s.complete(actx, p.auxPrompt(actx, s.lang, now, ev.Kind))
	if err != nil {
		i18n.Logf(s.lang, "log.life_event.aux_failed", "life_event: 生成事件内容失败: %v", err)
		return ev
	}
	ev.Text = condense(text)
	return ev
}

// deliver 把一件事送到角色面前：跑一次真实轮次，让她应对它。
//
// 送回**原会话**：事件生成时定了归属，最近活跃的会话换了人也不把旧事送过去——
// 那是另一个人的一天。
//
// 落点（人物近况、日程、现场）由她在那一轮里用既有工具记，本插件不代劳。
func (p *Plugin) deliver(ctx context.Context, now time.Time, s settings, ev Event) error {
	if s.runTurn == nil || s.sessions == nil {
		p.scheduleNext(now, schedDefer)
		return nil
	}
	sid := ev.Session
	if sid == "" || !s.sessions.Exists(sid) {
		// 没有可确认的原会话，待办无法送达。
		p.dropPending()
		p.scheduleNext(now, schedNormal)
		return nil
	}

	// 先落盘为待送达：重试时不重新生成——辅助调用要花钱。
	p.setPending(ev)

	// 生成事件花了一次模型调用，这中间她可能忙起来、也可能开始跟人说话了：
	// 用当前时钟把投递条件重新核一遍，不合适就留着待办。
	cur := p.nowTime()
	if !p.canDeliverNow(cur, s) {
		p.scheduleNext(cur, schedDefer)
		return nil
	}

	// 先按最近观测到的人格跳过无效重试；最终判断使用 Agent 在轮次锁内裁决出的域。
	if sc, known := p.scopeOf(sid); known && sc.Write != ev.Domain {
		p.scheduleNext(cur, schedDefer)
		return nil
	}

	// 正文**不进**这一轮的用户输入：等这一轮的真实可见域裁决出来（TurnPrompt 里）
	// 再给。早一轮给的正文会落进别人格那一侧——插件停用期间用户换过人格就是这种
	// 情形，那时插件记下的还是旧人格。
	p.setDelivering(sid, ev)
	tctx := plugin.WithEphemeralInput(ctx)
	tctx = plugin.WithTurnVeto(tctx, func(actual plugin.Scope) bool {
		if p.vetoDelivery(sid, actual, ev, s.lang) {
			p.rememberScope(sid, actual) // 否决后不会进入 TurnPrompt
			return true
		}
		return false
	})
	reply, runErr := s.runTurn(tctx, sid, deliveryInput(s.lang))
	state := p.clearDelivering(sid)

	switch {
	case runErr == nil || errors.Is(runErr, plugin.ErrTurnVetoed):
		switch state {
		case deliveryInjected:
			p.recordEvent(cur, ev)
			if strings.TrimSpace(reply) == "" {
				p.postCue(cur, ev)
			}
		case deliveryScopeTightened:
			// 这份正文已经不能用了（范围收紧了）：丢掉，下一拍按现在的范围重新生成。
			p.dropPending()
			p.scheduleNext(cur, schedNormal)
		default:
			// 人格对不上：事件留着等人格切回来。
			p.scheduleNext(cur, schedDefer)
		}
		return nil
	case errors.Is(runErr, plugin.ErrTurnNotStarted):
		// 轮次压根没开始：保持待处理，等下一拍。
		p.scheduleNext(cur, schedDefer)
		return runErr
	case errors.Is(runErr, plugin.ErrBudgetExceeded):
		if state == deliveryInjected && plugin.BudgetStoppedMidTurn(runErr) {
			// 这一轮可能已经执行过工具，计入当天；没有最终回复可据以发布开口理由。
			p.recordEvent(cur, ev)
			return runErr
		}
		p.dropPending()
		p.scheduleNext(cur, schedNormal)
		return runErr
	case errors.Is(runErr, plugin.ErrSessionBusy):
		// 会话正被占着：事件留着，稍后再送。
		p.scheduleNext(cur, schedDefer)
		return nil
	default:
		i18n.Logf(s.lang, "log.life_event.turn_failed", "life_event: 事件轮次失败: %v", runErr)
		if state != deliveryInjected {
			// 正文根本没进去：事件不能算发生过，留在待办里等下一拍。
			p.scheduleNext(cur, schedDefer)
			return nil
		}
		// 正文进去了，轮次后来才挂：事情确实发生了，只是她还没顾上说。
		p.recordEvent(cur, ev)
		p.postCue(cur, ev)
		return nil
	}
}

// recordEvent 把一件事记进事件表，占掉一天的名额，并排下一轮检查。
func (p *Plugin) recordEvent(now time.Time, ev Event) {
	p.mu.Lock()
	p.st.Pending = nil
	p.st.LastEvent = ev.At
	p.st.Events = append(p.st.Events, ev)
	if len(p.st.Events) > maxKept {
		p.st.Events = p.st.Events[len(p.st.Events)-maxKept:]
	}
	// 跨日要重新数：先按旧日期算今天已有的件数，再一起更新日期与计数。
	if p.st.Day != now.Format(dateLayout) {
		p.st.Day = now.Format(dateLayout)
		p.st.DayCount = 0
	}
	p.st.DayCount++
	p.mu.Unlock()

	// 排下一次检查：这一拍过去了，下一拍按间隔往后走。
	p.scheduleNext(now, schedNormal)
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

// scheduleKind 是下一次检查的排法。
type scheduleKind int

const (
	schedNormal   scheduleKind = iota // 常规：按间隔往后排
	schedDefer                        // 现在不方便：很快再试一次
	schedTomorrow                     // 今天到上限了：等明天
)

// scheduleNext 排下一次检查。抖动由上一次检查的时刻派生，同一条时间线上可复现。
func (p *Plugin) scheduleNext(now time.Time, kind scheduleKind) {
	p.mu.Lock()
	var next time.Time
	switch kind {
	case schedDefer:
		next = now.Add(retryDelay)
	case schedTomorrow:
		next = windowStartOf(now.AddDate(0, 0, 1))
	default:
		next = normalNextAt(now, p.st.LastCheck, p.interval)
	}
	p.st.NextAt = clampToWindow(next)
	p.st.WaitForDailyCap = kind == schedTomorrow
	p.st.LastCheck = now
	p.mu.Unlock()
	p.saveState()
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
	interval time.Duration
	chance   int
	dailyCap int
	complete plugin.CompleteFunc
	runTurn  plugin.RunTurnFunc
	sessions plugin.SessionQuery
	st       state
}

// snapshot 取一份配置快照：SetConfig 会在运行时重新 Init，而检查可能正在跑。
func (p *Plugin) snapshot() settings {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return settings{
		lang: p.lang, interval: p.interval, chance: p.chance, dailyCap: p.dailyCap,
		complete: p.complete, runTurn: p.runTurn, sessions: p.sessions, st: p.st,
	}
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

// delivery 是一次正在进行的投递：正文等这一轮的真实可见域裁决出来才给。
type delivery struct {
	ev    Event
	state deliveryState
}

// deliveryState 是这次投递的结果。
type deliveryState int

const (
	deliveryNone            deliveryState = iota // 这一轮没走到注入
	deliveryInjected                             // 正文给出去了
	deliveryPersonaMismatch                      // 人格对不上，正文扣下了
	deliveryScopeTightened                       // 可读范围收紧了，正文作废
)

// vetoDelivery 在正文不可投递时记下原因，收尾时据此保留待办或作废正文。
func (p *Plugin) vetoDelivery(sid string, scope plugin.Scope, ev Event, lang string) bool {
	switch {
	case scope.Write != ev.Domain:
		i18n.Logf(lang, "log.life_event.scope_mismatch",
			"life_event: 这一轮的人格与事件所属的人格对不上，正文没有注入")
		p.markDelivery(sid, deliveryPersonaMismatch)
	case !scope.CoversRead(ev.Read):
		i18n.Logf(lang, "log.life_event.scope_tightened",
			"life_event: 可读范围收紧了，正文作废，下一拍按现在的范围重新生成")
		p.markDelivery(sid, deliveryScopeTightened)
	default:
		return false
	}
	return true
}

// setDelivering 登记一次投递。
func (p *Plugin) setDelivering(sessionID string, ev Event) {
	p.mu.Lock()
	if p.delivering == nil {
		p.delivering = map[string]*delivery{}
	}
	p.delivering[sessionID] = &delivery{ev: ev}
	p.mu.Unlock()
}

// takeDelivering 看一眼这一轮登记的投递。
func (p *Plugin) takeDelivering(sessionID string) (Event, bool) {
	p.mu.RLock()
	defer p.mu.RUnlock()
	d, ok := p.delivering[sessionID]
	if !ok {
		return Event{}, false
	}
	return d.ev, true
}

// markDelivery 记下这一轮的投递结果。
func (p *Plugin) markDelivery(sessionID string, st deliveryState) {
	p.mu.Lock()
	if d, ok := p.delivering[sessionID]; ok {
		d.state = st
	}
	p.mu.Unlock()
}

// clearDelivering 结束一次投递，返回这一轮的结果。
func (p *Plugin) clearDelivering(sessionID string) deliveryState {
	p.mu.Lock()
	defer p.mu.Unlock()
	d, ok := p.delivering[sessionID]
	if !ok {
		return deliveryNone
	}
	delete(p.delivering, sessionID)
	return d.state
}

// canDeliverNow 看此刻方不方便把一件事送到她面前：夜里不发生，忙着不谈，
// 正在跟人说话也别把她叫走。
func (p *Plugin) canDeliverNow(now time.Time, s settings) bool {
	if !inWindow(now) {
		return false
	}
	if st, ok := availability.Current(now); ok && st.Level >= availability.Heavy {
		return false
	}
	if s.sessions != nil {
		if last, err := s.sessions.LastInteraction(); err == nil && !last.IsZero() &&
			now.Sub(last) < chatQuiet {
			return false
		}
	}
	return true
}

// rememberScope 记住一个会话最近一轮裁决出的可见域。变了才落盘——每轮都写文件没有必要。
//
// 记的是**整份**可见域，不只是写入域：可读标签一并留着，人物清单与事件注入都按它
// 过滤，否则里人格的东西会漏进表人格那一侧。
func (p *Plugin) rememberScope(sessionID string, sc plugin.Scope) {
	if sessionID == "" {
		return
	}
	p.mu.Lock()
	if p.st.Scopes == nil {
		p.st.Scopes = map[string]ScopeRecord{}
	}
	if cur, ok := p.st.Scopes[sessionID]; ok && cur.Write == sc.Write && sameRead(cur.Read, sc.Read) {
		p.mu.Unlock()
		return
	}
	p.st.Scopes[sessionID] = ScopeRecord{Write: sc.Write, Read: slices.Clone(sc.Read)}
	p.mu.Unlock()
	p.saveState()
}

// scopeOf 取出会话的可见域。
//
// 第二个返回值表示这个域是否可信：见过这个会话的某一轮就是可信的；没见过时，
// 只有在至今为止见过的全是共享域的情况下才敢按共享域处理——一旦见过带标签的域，
// 就说明有多人格，这时不知道是哪一个就不能往共享域里写。
func (p *Plugin) scopeOf(sessionID string) (plugin.Scope, bool) {
	p.mu.RLock()
	defer p.mu.RUnlock()
	rec, ok := p.st.Scopes[sessionID]
	if !ok {
		// 没观测过这个会话：域未知。宁可等它先跑过一轮，也不要拿「不限制」当共享域
		// 用——那会让这一轮读到全部人格目录，把只登记在里人格的东西带出来。
		return plugin.Scope{}, false
	}
	return plugin.Scope{Write: rec.Write, Read: rec.Read}, true
}

// sameRead 比较两个可读标签列表，区分「不限制」（nil）与「空白名单」（空列表）：
// slices.Equal 认为两者相等，而它们的含义相反。
func sameRead(a, b []string) bool {
	if (a == nil) != (b == nil) {
		return false
	}
	return slices.Equal(a, b)
}

// setPending 把一件事标为待送达。
func (p *Plugin) setPending(ev Event) {
	p.mu.Lock()
	e := ev
	p.st.Pending = &e
	p.mu.Unlock()
	p.saveState()
}

// dropPending 丢掉待送达的事。
func (p *Plugin) dropPending() {
	p.mu.Lock()
	p.st.Pending = nil
	p.mu.Unlock()
	p.saveState()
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
	_ plugin.BackgroundWorker = (*Plugin)(nil)
	_ plugin.TurnPrompter     = (*Plugin)(nil)
	_ plugin.StatusReporter   = (*Plugin)(nil)
	_ plugin.Stoppable        = (*Plugin)(nil)
)
