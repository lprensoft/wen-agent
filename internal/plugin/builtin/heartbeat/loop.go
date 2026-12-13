package heartbeat

import (
	"context"
	"errors"
	"strings"
	"time"

	"wen/internal/i18n"

	"wen/internal/availability"
	"wen/internal/clock"
	"wen/internal/cue"
	"wen/internal/plugin"
	"wen/internal/prompt"
)

// loop 是心跳插件唯一的常驻 goroutine：按当前间隔发心跳、按固定周期做空闲衰减。
// 下一次心跳时刻始终按「上次心跳 + 当前间隔」推算，衰减 tick 与间隔调整都不会
// 重置倒计时——否则每 15 分钟一次的衰减检查会让更长的心跳间隔永远走不完。
func (p *Plugin) loop(ctx context.Context, ready <-chan struct{}) {
	defer p.wg.Done()
	// 等运行时装配完成再开始调度：重启时可能一醒来就对着「早就到期」的状态跑
	// 睡着整理或心跳，而 Agent 尚未发布，轮次只会拿到 ErrTurnNotStarted。
	if !plugin.WaitReady(ctx, ready) {
		return
	}
	decay := time.NewTicker(decayEvery)
	defer decay.Stop()

	for {
		next := p.nextWakeAt(p.nowTime())
		timer := time.NewTimer(time.Until(next)) // 已过期时零延时触发
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-p.wake: // 间隔被动态调整，重算下一次心跳时刻
			timer.Stop()
		case <-decay.C:
			timer.Stop()
			// 与到点心跳走同一条路径：若这一拍正好也到期，先执行心跳，不让衰减把它推迟。
			_ = p.RunBackground(ctx, p.nowTime())
		case <-timer.C:
			_ = p.RunBackground(ctx, p.nowTime())
		}
	}
}

// nextWakeAt 返回生产循环下一次该醒来的时刻：心跳、睡着整理、衰减检查取最早。
// 衰减检查基准可能在暂停恢复时被重置，因此不能只靠启动时建立的固定 ticker。
func (p *Plugin) nextWakeAt(now time.Time) time.Time {
	p.mu.Lock()
	next := p.nextBeatLockedAt(now)
	if due := p.sleepCompactDueAt(now); !due.IsZero() && due.Before(next) {
		next = due
	}
	if due, ok := p.decayDueAtLocked(now); ok && due.Before(next) {
		next = due
	}
	p.mu.Unlock()
	return next
}

// ObserveBackground 记录忙碌公告板的状态，不排定下一拍。
// 手动时间线没有常驻循环来维护 busySeen / busyEndedAt，由评测在每次推进前调用；
// 生产路径不调用，循环自己会在每次重算时更新。
func (p *Plugin) ObserveBackground(now time.Time) {
	p.mu.Lock()
	p.nextBeatLockedAt(now)
	p.mu.Unlock()
}

// NextBackgroundAt 返回下一次后台工作的时刻：下一次心跳、睡着整理、空闲衰减取最早。
// 只读，不改忙碌观察与任何状态。已到期的时刻原样返回（调用方会钳到 now）。
func (p *Plugin) NextBackgroundAt(now time.Time) (time.Time, bool) {
	p.mu.Lock()
	next, _, _, _ := p.nextBeatAt(now)
	tidy := p.sleepCompactDueAt(now)
	decay, decayOK := p.decayDueAtLocked(now)
	p.mu.Unlock()

	if !tidy.IsZero() && tidy.Before(next) {
		next = tidy
	}
	if decayOK && decay.Before(next) {
		next = decay
	}
	return next, true
}

// RunBackground 同步执行 now 时刻到期的后台工作：睡着整理、到点心跳、空闲衰减。
// 顺序固定为先心跳、后衰减：心跳到点本身不该被衰减推迟；同一时刻两者都到期时，
// 在同一次调用里把衰减也做掉，生产和回放因此走同一条规则。
// 手动时间线下由评测调用；生产循环也走这一条，避免两套逻辑。
func (p *Plugin) RunBackground(ctx context.Context, now time.Time) error {
	p.mu.Lock()
	tidy := p.sleepCompactDueAt(now)
	next := p.nextBeatLockedAt(now)
	p.mu.Unlock()

	if !tidy.IsZero() && !tidy.After(now) {
		p.sleepCompactAt(ctx, now)
	}
	if !next.After(now) {
		if err := p.beatAt(ctx, now); err != nil {
			return err
		}
	}
	p.maybeDecayAt(now)
	return nil
}

// nextBeatLocked 是按当前时钟的版本，测试与状态查询用；循环走 nextWakeAt。
func (p *Plugin) nextBeatLocked() time.Time {
	return p.nextBeatLockedAt(p.nowTime())
}

// nextBeatLockedAt 按 now 推算下一次心跳时刻，并顺手更新忙碌观察。调用方需持有 p.mu。
func (p *Plugin) nextBeatLockedAt(now time.Time) time.Time {
	next, seen, until, ended := p.nextBeatAt(now)
	p.busySeen, p.busyUntil, p.busyEndedAt = seen, until, ended
	return next
}

// nextBeatAt 按调度器的真实规则计算 now 时刻的下一拍：常规是「上次心跳 + 当前间隔」，
// 公告板有待说理由时提前到最快间隔，重忙时压到忙完之后再加缓冲，暂停压过一切。
// 它只读插件与公告板，不写任何字段——状态行与状态页可以用它得到与调度器一致的时间，
// 而不会因为一次「查看」改变忙碌观察。
func (p *Plugin) nextBeatAt(now time.Time) (next time.Time, busySeen bool, busyUntil, busyEndedAt time.Time) {
	busySeen, busyUntil, busyEndedAt = p.busySeen, p.busyUntil, p.busyEndedAt
	// 远程 IM 的对话结束后，倒计时重置要等 OnSessionIdle（轮次锁释放）。在它真正
	// 执行之前，调度必须按「待重置到的时刻」算，否则仍会用旧起点算出一个已经过期
	// 的下一拍，让循环在两步之间多跳一次。
	base := p.lastBeat
	if p.pendingResetAt.After(base) {
		base = p.pendingResetAt
	}
	next = base.Add(p.cur)
	// 首拍比常规间隔更早：没有其它理由时，它就是这个目标。
	if !p.firstBeatAt.IsZero() && p.firstBeatAt.Before(next) {
		next = p.firstBeatAt
	}
	// 只让「这一轮读得到」的理由把下一拍提前：别的人格域的提醒留在公告板上，
	// 不该把表人格的心跳反复叫醒却每次都拿不到东西。
	// 先看公告板再问目标会话：没有待发理由时下一拍与可见域无关，不必为此扫描
	// 全部会话文件（状态页刷新、循环每次重算都会走到这里）。
	if p.dynamic && cue.Pending(now) {
		id, sc := p.pullTarget()
		if cue.PendingFor(now, func(c cue.Cue) bool { return c.VisibleTo(sc) }) {
			if c := base.Add(p.minIv); c.Before(next) {
				next = c
			}
			// 理由可以提前普通的一拍，但不能把首拍/过期首拍的宽限期拉到过去；
			// 这个下限放在撞忙重试之前：重试是同一拍的第二次尝试，允许更早。
			if !p.firstBeatAt.IsZero() && next.Before(p.firstBeatAt) {
				next = p.firstBeatAt
			}
			// 会话忙跳过的临期提醒按重试时刻来：它可能早于常规间隔，也可能晚于
			// 「已经到期」的此刻——后者正是为了不在会话还锁着时打转。退避只属于
			// 撞忙的那个会话：目标已经换人时，旧会话的退避不能拖住新目标。
			//
			// 原始退避截止时间保持不变，只在计算时与当前配置的最快间隔取较晚者：
			// 最快间隔临时调大再调回后，重试能回到原来的短截止时间，而不是被
			// 永久改写成调大期间的那个时刻。
			if !p.beatRetryAt.IsZero() && p.beatRetrySession == id {
				retry := p.beatRetryAt
				if bound := base.Add(p.minIv); bound.After(retry) {
					retry = bound
				}
				next = retry
			}
		}
	}
	if p.dynamic {
		var hold time.Time
		hold, busySeen, busyUntil, busyEndedAt = p.busyHoldoffAt(now)
		if hold.After(next) {
			next = hold
		}
	}
	if p.pausedUntil.After(next) {
		return p.pausedUntil, busySeen, busyUntil, busyEndedAt
	}
	return next, busySeen, busyUntil, busyEndedAt
}

// busyHoldoffAt 返回因为忙而不该早于的时刻（不受限时为零值），同时算出更新后的忙碌
// 观察值但不写回。调用方需持有 p.mu。
//
// 缓冲不能只靠公告板上的状态算：日程到点或提前做完时会 Clear，叫醒循环来重算的那一刻
// 状态已经没了，按「Until + 缓冲」就退回了常规节奏——常规时刻早已过去的话当场就跳，
// 正好撞上日程收尾的那一轮。所以看到忙的时候记住它，看到它没了的时候记下「结束于何时」
// （提前结束取此刻，自然到点取 Until），缓冲从那里起算。只在内存里：重启丢掉的只是
// 一次缓冲，启动本来就有宽限期。
func (p *Plugin) busyHoldoffAt(now time.Time) (hold time.Time, busySeen bool, busyUntil, busyEndedAt time.Time) {
	busySeen, busyUntil, busyEndedAt = p.busySeen, p.busyUntil, p.busyEndedAt
	if st, ok := availability.CurrentExcept(now, availSource); ok && st.Level >= availability.Heavy {
		return st.Until.Add(busyGrace), true, st.Until, busyEndedAt
	}
	if busySeen {
		busySeen = false
		busyEndedAt = minTime(now, busyUntil)
	}
	if busyEndedAt.IsZero() {
		return time.Time{}, busySeen, busyUntil, busyEndedAt
	}
	return busyEndedAt.Add(busyGrace), busySeen, busyUntil, busyEndedAt
}

func minTime(a, b time.Time) time.Time {
	if b.Before(a) {
		return b
	}
	return a
}

// resetClockLocked 把心跳倒计时的起点推到 at，并唤醒循环重算下一次心跳时刻。
// 只前推不回拨：事件时间戳缺失或落后于已记录的起点时保持原值，避免把倒计时拨回过去
// 反而立刻触发一次心跳。调用方需持有 p.mu。
func (p *Plugin) resetClockLocked(at time.Time) {
	// 倒计时被重设（模型调间隔、真人开口）后，此前为某次撞忙安排的等待就失效了：
	// 再按旧重试时刻走会盖掉刚定下的新节奏。代数每次都加：轮次结束通知可能晚到，
	// 带的时刻早于本次尝试，时间戳不前进也仍是一次新的重设。
	p.clockGen++
	p.beatRetryAt, p.beatRetrySession = time.Time{}, ""
	// 一次显式重设（真人开口、模型改间隔）都意味着「见面礼」不再成立：
	// 首拍取消，改由 lastBeat 按新节奏推算。
	p.firstBeatAt = time.Time{}
	if at.IsZero() {
		at = p.nowTime()
	}
	if !at.After(p.lastBeat) {
		return
	}
	p.lastBeat = at
	select { // 循环正挂在旧的到期时刻上，不叫醒它这次重置要到下次心跳后才生效
	case p.wake <- struct{}{}:
	default:
	}
}

// beat 执行一次心跳：挑最近活跃的会话（没有就新建），以心跳提示词跑一轮对话。
// 会话忙时跳过本次——心跳排队毫无意义，下个周期自然会再来。
// beat 是生产与测试的入口：按当前时钟执行一次心跳。
func (p *Plugin) beat(ctx context.Context) { _ = p.beatAt(ctx, p.nowTime()) }

// beatAt 在 now 时刻执行一次心跳：挑最近活跃的会话（没有就新建），以心跳提示词
// 跑一轮对话。会话忙时跳过本次——心跳排队毫无意义，下个周期自然会再来。
//
// 轮次因外部预算没有开始时（ErrTurnNotStarted），把 lastBeat 回滚到本次之前，
// 任务保持待处理；理由也放回公告板，等下一次真正开口时再带上。
//
// 本月用量预算用尽（ErrBudgetExceeded）则相反：这一拍算过去了，lastBeat 不回滚，
// 下一拍按正常间隔再来。回滚会让预算耗尽变成紧凑循环——每一拍都被拦下、每一拍
// 都立刻重试。预算要恢复得靠人改设置或等下个月，那样等多久都值得省下这次重试。
// 状态行上的「后台因预算暂停」只在最近一拍确实被预算拦下时成立，随后任何非预算的
// 结果（成功、会话忙、模型报错）都清掉它。
func (p *Plugin) beatAt(ctx context.Context, now time.Time) error {
	p.mu.Lock()
	prevBeat := p.lastBeat
	prevBeatAt := p.lastBeatAt
	prevFirst := p.firstBeatAt
	// 暂停到点后的第一拍是「睡醒」：节奏恢复到基础值——睡前的快慢都属于睡前那段
	// 对话，人睡一觉起来回到平常状态。与 OnTurnEnd 的「见人恢复常态」是同一条规则，
	// 只是醒来这一次连快节奏也不保留：隔了一觉，热聊的势头已经不在了。
	if p.dynamic && !p.pausedUntil.IsZero() && !now.Before(p.pausedUntil) {
		p.cur = p.normalize(p.base)
		p.adjusted = false
		p.clearPauseLocked()
		p.publishSleepLocked()
		p.resumeDecayAfterPauseLocked(now)
	}
	p.lastBeat = now
	p.firstBeatAt = time.Time{} // 这一拍就是首拍；失败回滚时再恢复
	p.beatRetryAt, p.beatRetrySession = time.Time{}, ""
	attemptGen := p.clockGen
	runTurn, beatPrompt, cur := p.runTurn, p.beatPromptLocked(), p.cur
	lang, dynamic := p.lang, p.dynamic
	dir, st := p.snapshotStateLocked()
	p.mu.Unlock()

	// 记下这次心跳发生的时刻——重启后就是靠它推算下一次的
	p.commitState(dir, st)

	sid, lastActive, err := p.pickSession()
	if err != nil {
		i18n.Logf(p.langOf(), "log.heartbeat.no_session", "heartbeat: 找不到可用会话，本次心跳跳过: %v", err)
		return nil
	}
	// 在尝试拿会话锁之前记下解锁代数：持有者可能在 TryLock 判忙之后、结果回到
	// 这里之前就结束，届时 OnSessionIdle 找不到还没登记的重试。代数变了就说明
	// 解锁已经发生过，应立刻再试而不是等满退避。
	p.mu.Lock()
	idleBefore := p.idleGenLocked(sid)
	p.mu.Unlock()
	tctx, cancel := context.WithTimeout(ctx, beatTimeout)
	defer cancel()
	// 心跳提示词是一次性输入：只发给当轮模型，不留在后续上下文，界面不按用户消息展示
	tctx = plugin.WithEphemeralInput(tctx)
	input := gapNote(lang, beatPrompt, lastActive, prevBeatAt, now, cur)
	_, err = runTurn(tctx, sid, input)
	// 理由在 TurnPrompt（可见域裁决之后）才被领取；失败就放回公告板等下一拍。
	p.settleCues(err == nil)
	if errors.Is(err, plugin.ErrBudgetExceeded) {
		// 这一拍算过去了：不回滚 lastBeat，下一拍按正常间隔来。把「暂停」记下来只
		// 为了状态行能说明后台为什么安静；日志只在进入这个状态时写一条，否则每拍
		// 一条日志会把真正的问题淹掉。
		p.mu.Lock()
		first := !p.budgetPaused
		p.budgetPaused = true
		p.mu.Unlock()
		if first {
			i18n.Logf(p.langOf(), "log.heartbeat.budget_paused",
				"heartbeat: 本月用量预算已用尽，心跳轮次暂停（调高预算或下个月恢复后继续）")
		}
		// 入口就被拦下的那一拍没有醒过；轮次已经发出请求后才耗尽额度的，模型可能
		// 已经响应甚至执行过工具，这一次醒来要记下来。
		if plugin.BudgetStoppedMidTurn(err) {
			p.recordBeatAt(now)
		}
		return nil
	}
	// 除预算以外的任何结果（成功、会话忙、模型报错）都说明后台又能动了：这个标记
	// 只描述「最近一拍被预算拦下」这一种状态，不该等到下一次成功才消失——否则预算
	// 恢复后接连几次模型报错期间，状态行还在说「后台因预算暂停」，与事实相反。
	p.mu.Lock()
	p.budgetPaused = false
	p.mu.Unlock()
	switch {
	case errors.Is(err, plugin.ErrTurnNotStarted):
		p.mu.Lock()
		if p.lastBeat.Equal(now) {
			p.lastBeat = prevBeat
			p.firstBeatAt = prevFirst
			// 开跑前已经按 now 落过盘；回滚后的起点也要落盘，否则重启后
			// 这一拍像是发生过了，首拍/待处理状态一起消失。
			p.commitState(p.snapshotStateLocked())
		}
		p.mu.Unlock()
		return err
	case errors.Is(err, plugin.ErrSessionBusy):
		i18n.Logf(p.langOf(), "log.heartbeat.session_busy", "heartbeat: 会话 %s 忙，本次心跳跳过", sid)
		// 这个会话读得到的理由还在等时，不能把 lastBeat 留在现在：下一拍会被
		// 推到最快间隔之后，临期提醒等不到那时。回滚起点并安排一次短重试；
		// 会话锁真正释放后会清掉重试，让它立刻再试。
		if dynamic && p.sessionCuePending(sid, now) {
			p.mu.Lock()
			// 只有这次尝试仍对应当前倒计时时才回滚并登记重试：期间倒计时可能
			// 已被模型重设（或真人开口），旧尝试不能把自己的退避写回去。
			// 代数比时间戳可靠：延迟到达的结束通知不会前移 lastBeat，但同样是
			// 一次新的重设。
			if p.clockGen == attemptGen && p.lastBeat.Equal(now) {
				p.lastBeat = prevBeat
				p.firstBeatAt = prevFirst
				p.beatRetryAt = now.Add(busyRetryDelay)
				p.beatRetrySession = sid
				if p.idleGenLocked(sid) != idleBefore {
					p.beatRetryAt = now // 解锁通知已经来过：立刻再试
				}
				// 开跑前已经按 now 落过盘；回滚后的起点才是真正的调度起点。
				// 快照在锁内取、按序号提交，别的路径先取的旧快照不会反过来
				// 覆盖这一份。
				p.commitState(p.snapshotStateLocked())
			}
			p.mu.Unlock()
		}
	case err != nil && ctx.Err() == nil: // 停止时的取消错误不值得记
		i18n.Logf(p.langOf(), "log.heartbeat.turn_failed", "heartbeat: 心跳轮次失败: %v", err)
	}
	// 这一拍真的醒过了才更新「上次心跳」。撞忙跳过的那一拍没有跑轮次，提示词里
	// 要报的仍是上一次真正醒来的时刻；否则一次长时间的会话忙会把这段空白抹平。
	if !errors.Is(err, plugin.ErrSessionBusy) {
		p.recordBeatAt(now)
	}
	return nil
}

// recordBeatAt 记下这一拍确实醒过并落盘。倒计时起点 lastBeat 会被真人开口重置、
// 被重启宽限期拽近，不能拿它当「上次心跳」。
func (p *Plugin) recordBeatAt(at time.Time) {
	p.mu.Lock()
	p.lastBeatAt = at
	dir, st := p.snapshotStateLocked()
	p.mu.Unlock()
	p.commitState(dir, st)
}

// withCues 把待说的开口理由附在心跳输入末尾。理由给出的是「发生了什么」，
// 说不说、怎么说仍归模型——与当下不相干的理由硬播出来比沉默更出戏。
func withCues(lang, beatPrompt string, cues []cue.Cue) string {
	if len(cues) == 0 {
		return beatPrompt
	}
	var b strings.Builder
	b.WriteString(beatPrompt)
	b.WriteString(prompt.T(lang, "prompt.heartbeat.cues_header", "\n\n【值得开口的事】"))
	for _, c := range cues {
		b.WriteString("\n- ")
		b.WriteString(c.Text)
	}
	b.WriteString(prompt.T(lang, "prompt.heartbeat.cues_tail",
		"\n值得说就自然地提起，不逐条播报；与当下不相干的可以不提。"))
	return b.String()
}

// pickSession 返回最近活跃的会话，一个都没有时新建一个。
// 挑选规则与第二个返回值的含义见 SessionQuery.LastActive——那条规则同时被
// 定时任务插件用着，放在核心里只写一遍。
func (p *Plugin) pickSession() (string, time.Time, error) {
	p.mu.Lock()
	sessions, newSession := p.sessions, p.newSession
	p.mu.Unlock()

	id, activeAt, err := sessions.LastActive()
	if err != nil {
		return "", time.Time{}, err
	}
	if id != "" {
		return id, activeAt, nil
	}
	if newSession == nil {
		return "", time.Time{}, errors.New("没有会话且当前环境不支持新建")
	}
	sid, err := newSession()
	return sid, time.Time{}, err // 刚建的会话没有“上次对话”可言
}

// coldWakeNoteZH 是冷唤醒的重定向提示。间隔一长，会话里最后的话题早已过时，
// 顺着上文接话只会显得没睡醒；先回顾再开口才接得自然。
const coldWakeNoteZH = "距上次对话已久：先回顾已保存的记忆与最近经历，再决定要不要开口、说什么，不要顺着久远的上文接话。"

// coldWakeAfter 是冷唤醒的最低门槛；实际门槛取它与三个当前间隔中的较大者——
// 心跳本来就以天计的人，半天不算「久」。
const coldWakeAfter = 12 * time.Hour

// gapNote 在心跳提示词末尾附上距上次真人对话、距上次心跳的时长。
//
// 模型能从环境块知道“现在几点”，却无从得知“上一条消息是什么时候”——历史消息
// 进上下文时只带 role 与 content，时间戳留在了盘上。没有这一行，提示词只能写“很久
// 没聊了”这类写死的模糊措辞，而刚聊完五分钟与隔了一夜显然该说不同的话。
//
// 还要单独说「距上次心跳」：上一次对话可能在几天前，而心跳一直按小时醒着，只给
// 「距上次对话」时，提示词里「变化的幅度要与实际过去的时间相称」就失去参照——角色
// 会以为已经很久没动，其实半小时前刚醒过。只在上一次心跳晚于上一次对话时附：真人
// 刚说过话时，最近一次交互是那场对话，再报一个更早的心跳间隔只会把两段时间混在一起。
//
// 时间未知或不足一分钟时不附：“未知”只是噪声，而刚聊完就心跳本就不应发生（真人
// 轮次会重置心跳时钟）。间隔超过冷唤醒门槛时另附一句重定向提示。
func gapNote(lang, beatPrompt string, lastActive, lastBeat, now time.Time, cur time.Duration) string {
	out := beatPrompt
	if !lastActive.IsZero() {
		if gap := now.Sub(lastActive); gap >= time.Minute {
			out += prompt.Tf(lang, "prompt.heartbeat.gap_note", "\n\n【距上次对话】%s",
				humanDur(lang, gap))
			if gap >= max(coldWakeAfter, 3*cur) {
				out += "\n" + prompt.T(lang, "prompt.heartbeat.cold_wake", coldWakeNoteZH)
			}
		}
	}
	if !lastBeat.IsZero() && lastBeat.After(lastActive) {
		if gap := now.Sub(lastBeat); gap >= time.Minute {
			out += prompt.Tf(lang, "prompt.heartbeat.beat_note", "\n【距上次心跳】%s",
				humanDur(lang, gap))
		}
	}
	return out
}

// maybeDecay 空闲衰减：距最近真人交互超过一个当前间隔时，把间隔放缓一档（×1.5），
// 直到最慢间隔。动态心跳关闭时不衰减——那是「固定节奏」的含义。
// 暂停期间也不衰减：这段安静是模型自己定下的，不是「没人想聊」的证据，
// 衰减再计一次就是把同一份沉默记了两笔账（暂停到点由 beat 恢复成基础节奏）。
// 豁免只覆盖暂停本身——到点之后若仍无人来聊，又是自然安静，衰减照常恢复计数。
// decayDueAtLocked 返回下一次空闲衰减检查的时刻；不该检查时 ok=false。
// 调用方需持有 p.mu。
func (p *Plugin) decayDueAtLocked(now time.Time) (time.Time, bool) {
	if !p.dynamic || p.cur >= p.maxIv {
		return time.Time{}, false
	}
	if !p.pausedUntil.IsZero() && now.Before(p.pausedUntil) {
		return time.Time{}, false
	}
	// 空闲条件由 decayOnceLocked 判断；这里只负责「下一次检查是什么时候」。
	// 检查本身每 15 分钟一次，不论当时有没有真的放缓。
	if p.lastDecay.IsZero() {
		return now, true
	}
	return p.lastDecay.Add(decayEvery), true
}

// decayOnceLocked 按当前条件放缓一档；返回是否真的变了。调用方需持有 p.mu。
func (p *Plugin) decayOnceLocked(now time.Time) bool {
	if !p.dynamic || p.cur >= p.maxIv {
		return false
	}
	if !p.pausedUntil.IsZero() && now.Before(p.pausedUntil) {
		return false
	}
	if !p.lastActive.IsZero() && now.Sub(p.lastActive) < p.cur {
		return false
	}
	p.cur = p.normalize(p.cur * 3 / 2)
	p.adjusted = true
	return true
}

// maybeDecay 是测试用的强制检查入口：每叫一次就做一次检查，不看计划时刻。
// 生产循环走 RunBackground，由它按计划时刻和容差处理衰减。
func (p *Plugin) maybeDecay() {
	now := p.nowTime()
	p.mu.Lock()
	if p.lastDecay.IsZero() {
		p.lastDecay = now
	} else {
		p.lastDecay = p.lastDecay.Add(decayEvery)
	}
	if !p.decayOnceLocked(now) {
		p.mu.Unlock()
		return
	}
	next := p.cur
	dir, st := p.snapshotStateLocked()
	p.mu.Unlock()

	p.commitState(dir, st)
	i18n.Logf(p.langOf(), "log.heartbeat.decayed", "heartbeat: 无人聊天，心跳放缓至 %v", next)
}

// maybeDecayAt 空闲衰减：距最近真人交互超过一个当前间隔时，把间隔放缓一档（×1.5），
// 直到最慢间隔。
//
// 检查按**计划时刻**每 15 分钟推进，而不是按实际处理时刻重算：ticker 抖动几毫秒
// 不会让下一次检查被误判为「还没到」而整轮跳过；虚拟时间跨过很久时，循环补齐
// 落下的检查，每轮最多放缓一档。
//
// 动态心跳关闭时不衰减——那是「固定节奏」的含义。暂停期间也不衰减：这段安静是
// 模型自己定下的，不是「没人想聊」的证据，衰减再计一次就是把同一份沉默记了两笔账。
func (p *Plugin) maybeDecayAt(now time.Time) {
	p.mu.Lock()
	if p.lastDecay.IsZero() {
		// 没有历史时把上一次检查摆在 now-decayEvery，第一次调用就是一次检查。
		p.lastDecay = now.Add(-decayEvery)
	}
	due, ok := p.decayDueAtLocked(now)
	if !ok {
		// 暂停、固定节奏或已到最慢间隔：不补算落下的检查，从当下重新起算。
		p.lastDecay = now
		p.mu.Unlock()
		return
	}
	if due.After(now.Add(decaySlack)) {
		p.mu.Unlock()
		return
	}
	decayed := false
	for {
		due = p.lastDecay.Add(decayEvery)
		if due.After(now.Add(decaySlack)) {
			break
		}
		p.lastDecay = due // 按计划时刻推进，不跟着处理时刻漂移
		if p.decayOnceLocked(now) {
			decayed = true
		}
		if !p.dynamic || p.cur >= p.maxIv ||
			(!p.pausedUntil.IsZero() && now.Before(p.pausedUntil)) {
			break
		}
	}
	if !decayed {
		p.mu.Unlock()
		return
	}
	next := p.cur
	dir, st := p.snapshotStateLocked()
	p.mu.Unlock()

	// 写盘放在锁外：持锁写会自锁，而为了绕开自锁另起 goroutine
	// 就会让这次写脱离循环的生命周期（Stop 等不到它）
	p.commitState(dir, st)
	i18n.Logf(p.langOf(), "log.heartbeat.decayed", "heartbeat: 无人聊天，心跳放缓至 %v", next)
}

// OnTurnEnd 观察每轮对话：真人交互的轮次刷新活跃时间并重置心跳时钟。
// 后台轮次（含心跳自己）一律忽略——否则心跳会不断自我续命。
// 本方法在轮次收尾的同步路径上被调用，必须快速返回。
//
// 节奏规则：**见人恢复常态**。衰减攒出来的慢节奏（或模型设的「她今天忙」式慢速）
// 在真人开口的那一刻就过时了，机械恢复到基础间隔；仍然忙的话模型看得到对话，会
// 再设一次——那正是它实测中最可靠触发的场景。比基础值快的设定保留：热聊中调快
// 的节奏不该被一条新消息打回去。往快超过常态是带社交判断的决定，仍归模型。
func (p *Plugin) OnTurnEnd(ctx context.Context, ev plugin.TurnEndEvent) {
	if !ev.Interactive {
		return
	}
	// 真人轮次结束时的可见域就是下一拍要落的那一域——人格可能在上一拍之后切过。
	// Web UI 与远程 IM 的真人轮次同样会切换人格，同样要刷新。
	p.observeCueScope(ev.SessionID, plugin.ScopeFrom(ctx), clock.Now(ctx))

	p.mu.Lock()
	endedAt := ev.EndedAt
	if endedAt.IsZero() {
		endedAt = p.nowTime()
	}
	// 下面这些是 Web 与 IM 共用的真人交互状态：新鲜度、基础节奏、暂停。
	// 首拍是新增的短延迟，任何真人轮次都取消它。
	hadFirst := !p.firstBeatAt.IsZero()
	if hadFirst {
		p.firstBeatAt = time.Time{}
	}
	p.lastActive = ev.EndedAt
	persist := hadFirst
	if p.dynamic && p.cur > p.base {
		p.cur = p.normalize(p.base)
		p.adjusted = false
		persist = true
	}
	// 人来说话就是醒了：暂停即刻作废（不落盘的话重启后暂停会复活）。
	// 只作废**这一轮开始之前**设下的暂停：对方说晚安、角色在同一轮里暂停到早上，是这一轮
	// 的结论，不是被这一轮打断的——此前这里不分先后一律清掉，于是在真人对话里设下的暂停
	// 全都活不过当轮。StartedAt 缺失（旧的调用方）时按旧规则处理。
	if !p.pausedUntil.IsZero() && (ev.StartedAt.IsZero() || p.pausedAt.Before(ev.StartedAt)) {
		p.clearPauseLocked()
		p.publishSleepLocked()
		p.resumeDecayAfterPauseLocked(endedAt)
		persist = true
	}
	// Web 的轮次收尾不在插件的会话锁里，可以立刻重置倒计时。远程 IM 的轮次由
	// 插件发起，仍在轮次锁内：立刻 resetClockLocked 会清掉撞忙重试，让心跳立刻
	// 再撞一次；把这段推迟到 OnSessionIdle。
	if ev.Origin == "" {
		// 真人刚聊完，心跳倒计时从此刻重新开始：心跳是「没人说话时才主动开口」的
		// 机制，聊天途中插进来的心跳既打断对话，也让间隔配置失去意义。
		p.resetClockLocked(ev.EndedAt)
	} else if p.pendingResetAt.IsZero() || endedAt.After(p.pendingResetAt) {
		p.pendingResetSession, p.pendingResetAt = ev.SessionID, endedAt
	}
	var dir string
	var st state
	if persist {
		dir, st = p.snapshotStateLocked()
	}
	wake := p.wake
	p.mu.Unlock()

	if persist {
		p.commitState(dir, st)
	}
	// Web 的 resetClockLocked 自己会叫醒循环；IM 这边只有首拍/节奏变化会改下一拍，
	// 需要主动叫一次，等 OnSessionIdle 的重置还会再叫一次。
	if ev.Origin != "" && persist && wake != nil {
		select {
		case wake <- struct{}{}:
		default:
		}
	}
}
