package lifeevent

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"wen/internal/availability"
	"wen/internal/clock"
	"wen/internal/cue"
	"wen/internal/plugin"
)

// fakeSessions 是会话的只读窄查询，只答本测试关心的三件事。
type fakeSessions struct {
	id     string
	active time.Time // 最近一次真人交互的时刻
	exists map[string]bool
}

func (f *fakeSessions) LastActive() (string, time.Time, error) {
	return f.id, f.active, nil
}

func (f *fakeSessions) LastInteraction() (time.Time, error) { return f.active, nil }

func (f *fakeSessions) Exists(id string) bool {
	if f.exists == nil {
		return id == f.id
	}
	return f.exists[id]
}

// harness 是一次测试用的装配。
type harness struct {
	p        *Plugin
	clk      *clock.Manual
	sess     *fakeSessions
	turns    []string
	turnSIDs []string
	blocks   []string // 投递轮次里注入的正文
	aux      int
	auxText  string
	auxScope plugin.Scope // 辅助调用那一轮看到的可见域

	// decided 是这一轮 Agent 裁决出的可见域；没设就用插件记下的那个。
	decided    plugin.Scope
	decidedSet bool

	// onAux 在辅助调用之后跑：模拟「生成事件这段时间里日程忙起来了」。
	onAux func()
}

// decidedScope 给出这一轮 Agent 裁决出的可见域。
func (h *harness) decidedScope(sid string) plugin.Scope {
	if h.decidedSet {
		return h.decided
	}
	if sc, ok := h.p.scopeOf(sid); ok {
		return sc
	}
	return plugin.Scope{}
}

func newHarness(t *testing.T, start time.Time, cfg map[string]any) *harness {
	t.Helper()
	h := &harness{
		clk:     clock.NewManual(start),
		sess:    &fakeSessions{id: "s1", active: start.Add(-2 * time.Hour)},
		auxText: "小林发消息问周末要不要一起去看展。",
	}
	p := New(nil)
	err := p.Init(plugin.InitContext{
		StateDir:   t.TempDir(),
		Clock:      h.clk,
		ManualTime: true,
		Sessions:   h.sess,
		Complete: func(ctx context.Context, _ string) (string, error) {
			h.aux++
			h.auxScope = plugin.ScopeFrom(ctx)
			if h.onAux != nil {
				h.onAux()
			}
			return h.auxText, nil
		},
		RunTurn: func(ctx context.Context, sid, input string) (string, error) {
			h.turns = append(h.turns, input)
			h.turnSIDs = append(h.turnSIDs, sid)
			// 模拟这一轮：Agent 裁决可见域，再让各插件取本轮片段。
			ctx = plugin.WithTurnOrigin(ctx, pluginName)
			text, err := p.TurnPrompt(ctx, plugin.TurnEvent{
				SessionID: sid, Scope: h.decidedScope(sid),
			})
			if err != nil {
				return "", err
			}
			if text != "" {
				h.blocks = append(h.blocks, text)
			}
			return "", nil
		},
	}, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(p.Stop)
	cue.Reset()
	t.Cleanup(cue.Reset)
	h.p = p
	// 这个会话已经跑过一轮：共享域（单人格）。没观测过的会话按域未知处理，
	// 插件不会替它猜。
	p.rememberScope("s1", plugin.Scope{})
	return h
}

// advance 把时钟推到下一次检查并执行它，返回到点的时刻。
func (h *harness) advance(t *testing.T) time.Time {
	t.Helper()
	next, ok := h.p.NextBackgroundAt(h.clk.Now())
	if !ok {
		t.Fatal("应当有下一次检查")
	}
	h.clk.Set(next)
	if err := h.p.RunBackground(clock.With(context.Background(), h.clk), next); err != nil {
		t.Fatalf("RunBackground: %v", err)
	}
	return next
}

func TestEventHappensAndIsDelivered(t *testing.T) {
	start := time.Date(2026, 12, 8, 10, 0, 0, 0, time.Local)
	h := newHarness(t, start, map[string]any{"chance": 100, "interval_minutes": 60})

	at := h.advance(t)
	if len(h.turns) != 1 {
		t.Fatalf("应当发生一件事并跑一轮，实际 %d 轮", len(h.turns))
	}
	if h.aux != 1 {
		t.Errorf("辅助调用应当发生一次，实际 %d 次", h.aux)
	}
	if len(h.blocks) != 1 {
		t.Fatalf("正文应当在这一轮注入一次，实际 %d 次", len(h.blocks))
	}
	if !strings.Contains(h.blocks[0], h.auxText) {
		t.Errorf("注入的正文里应当带上模型写下的那件事：\n%s", h.blocks[0])
	}
	st := h.p.snapshot().st
	if len(st.Events) != 1 {
		t.Fatalf("事件表里应当有一条，实际 %d 条", len(st.Events))
	}
	if st.Events[0].At != at {
		t.Errorf("事件时刻 = %v，期望 %v", st.Events[0].At, at)
	}
	if st.dayCount(at) != 1 {
		t.Errorf("今天应当记了一件事，实际 %d", st.dayCount(at))
	}
}

func TestDailyCapStopsFurtherEvents(t *testing.T) {
	start := time.Date(2026, 12, 8, 10, 0, 0, 0, time.Local)
	h := newHarness(t, start, map[string]any{"chance": 100, "interval_minutes": 30, "daily_cap": 2})

	for i := 0; i < 6; i++ {
		h.advance(t)
	}
	// 一天最多两件：过了上限就该等到第二天去。
	perDay := map[string]int{}
	for _, ev := range h.p.snapshot().st.Events {
		perDay[ev.At.Format(dateLayout)]++
	}
	for day, n := range perDay {
		if n > 2 {
			t.Fatalf("%s 有 %d 件，超过上限", day, n)
		}
	}
	if len(perDay) < 2 {
		t.Fatalf("应当跨过一天：%v", perDay)
	}
}

func TestChattingWithUserDefersTheEvent(t *testing.T) {
	start := time.Date(2026, 12, 8, 10, 0, 0, 0, time.Local)
	h := newHarness(t, start, map[string]any{"chance": 100, "interval_minutes": 60})

	// 刚刚有人跟她说过话：这会儿不该把她叫走。
	h.sess.active = start
	at := h.advance(t)
	if len(h.turns) != 0 {
		t.Fatalf("正在聊天时不该有事件发生，实际跑了 %d 轮", len(h.turns))
	}
	next, _ := h.p.NextBackgroundAt(at)
	if !next.After(at) {
		t.Errorf("推迟之后应当有更晚的下一次检查，实际 %v 不晚于 %v", next, at)
	}
}

func TestQuietHoursDoNotProduceEvents(t *testing.T) {
	start := time.Date(2026, 12, 8, 23, 30, 0, 0, time.Local)
	h := newHarness(t, start, map[string]any{"chance": 100, "interval_minutes": 60})

	h.advance(t)
	if len(h.turns) != 0 {
		t.Fatalf("夜里不该有事件发生，实际跑了 %d 轮", len(h.turns))
	}
}

func TestCuePostedWhenCharacterSaysNothing(t *testing.T) {
	start := time.Date(2026, 12, 8, 10, 0, 0, 0, time.Local)
	h := newHarness(t, start, map[string]any{"chance": 100, "interval_minutes": 60})

	at := h.advance(t)
	cues := cue.Take(at)
	if len(cues) != 1 {
		t.Fatalf("角色没说话时应当留一条开口理由，实际 %d 条", len(cues))
	}
	if !strings.Contains(cues[0].Text, h.auxText) {
		t.Errorf("理由里应当说清发生了什么：%s", cues[0].Text)
	}
	if !cues[0].Expire.After(at) {
		t.Error("理由必须带过期时刻")
	}
}

func TestNoCueWhenCharacterSpokeUp(t *testing.T) {
	start := time.Date(2026, 12, 8, 10, 0, 0, 0, time.Local)
	h := newHarness(t, start, map[string]any{"chance": 100, "interval_minutes": 60})
	h.p.runTurn = func(context.Context, string, string) (string, error) {
		return "我刚看到小林的消息了", nil
	}

	at := h.advance(t)
	if cues := cue.Take(at); len(cues) != 0 {
		t.Fatalf("角色已经说过了，不该再留理由，实际 %d 条", len(cues))
	}
}

// budgetMidTurn 保留 Agent 真实预算错误的两项契约。
type budgetMidTurn struct{ error }

func (e budgetMidTurn) TurnStarted() bool { return true }
func (e budgetMidTurn) Unwrap() error     { return e.error }

func TestBudgetCountsOnlyStartedEvents(t *testing.T) {
	for _, tc := range []struct {
		name    string
		err     error
		started bool
		want    int
	}{
		{"入口", plugin.ErrBudgetExceeded, false, 0},
		{"中途", budgetMidTurn{plugin.ErrBudgetExceeded}, true, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t, time.Date(2026, 12, 8, 10, 0, 0, 0, time.Local), map[string]any{"chance": 100})
			run := h.p.runTurn
			h.p.runTurn = func(ctx context.Context, sid, input string) (string, error) {
				if tc.started {
					if _, err := run(ctx, sid, input); err != nil {
						return "", err
					}
				}
				return "", tc.err
			}
			at, _ := h.p.NextBackgroundAt(h.clk.Now())
			h.clk.Set(at)
			err := h.p.RunBackground(clock.With(context.Background(), h.clk), at)
			st := h.p.snapshot().st
			if !errors.Is(err, plugin.ErrBudgetExceeded) || len(st.Events) != tc.want || st.dayCount(at) != tc.want || st.Pending != nil || cue.Pending(at) {
				t.Fatalf("预算中止后 err=%v，事件=%d，当日计数=%d，待办=%v，开口理由=%v", err, len(st.Events), st.dayCount(at), st.Pending != nil, cue.Pending(at))
			}
		})
	}
}

func TestPendingRespectsReloadedDailyCap(t *testing.T) {
	cfg := map[string]any{"chance": 100, "interval_minutes": 30, "daily_cap": 3}
	h := newHarness(t, time.Date(2026, 12, 8, 10, 0, 0, 0, time.Local), cfg)
	h.advance(t)
	run := h.p.runTurn
	h.p.runTurn = func(context.Context, string, string) (string, error) { return "", plugin.ErrSessionBusy }
	h.advance(t)
	if h.p.snapshot().st.Pending == nil {
		t.Fatal("应已有第二件待办")
	}
	reloadCap := func(cap int) {
		t.Helper()
		cfg["daily_cap"] = cap
		if err := h.p.Init(plugin.InitContext{StateDir: h.p.base, Clock: h.clk, ManualTime: true,
			Reload: true, Sessions: h.sess, Complete: h.p.complete, RunTurn: run}, cfg); err != nil {
			t.Fatal(err)
		}
	}
	reloadCap(1)
	at := h.advance(t)
	st := h.p.snapshot().st
	if len(h.turns) != 1 || st.dayCount(at) != 1 || st.Pending != nil {
		t.Fatalf("调低上限后：轮次=%d，当日计数=%d，待办=%v", len(h.turns), st.dayCount(at), st.Pending != nil)
	}
	tomorrow := windowStartOf(at.AddDate(0, 0, 1))
	reloadCap(1)
	if next, _ := h.p.NextBackgroundAt(at); !next.Equal(tomorrow) {
		t.Fatalf("额度仍满时应等到 %v，实际 %v", tomorrow, next)
	}
	reloadCap(3)
	next, _ := h.p.NextBackgroundAt(at)
	if gap := next.Sub(at); gap < 30*time.Minute || gap > 45*time.Minute {
		t.Fatalf("调高上限后应按常规间隔在当天恢复，实际 %v", next)
	}
	reloadCap(3)
	if got, _ := h.p.NextBackgroundAt(at); !got.Equal(next) {
		t.Fatalf("再次保存配置改动了已恢复的排期：%v → %v", next, got)
	}
	h.advance(t)
	if len(h.turns) != 2 || h.aux != 3 || h.p.snapshot().st.dayCount(next) != 2 {
		t.Fatal("当天应新生成一件事并占用第二个名额")
	}
}

func TestRaiseDailyCapKeepsOrdinaryOvernightSchedule(t *testing.T) {
	cfg := map[string]any{"chance": 100, "interval_minutes": 120, "daily_cap": 1}
	h := newHarness(t, time.Date(2026, 12, 8, 21, 0, 0, 0, time.Local), cfg)
	at := h.advance(t)
	next, _ := h.p.NextBackgroundAt(at)
	if !next.Equal(windowStartOf(at.AddDate(0, 0, 1))) {
		t.Fatalf("常规间隔应排到次日，实际 %v", next)
	}
	// 同时缩短间隔，使错误地重排能在当晚观察到。
	cfg["interval_minutes"], cfg["daily_cap"] = 30, 3
	if err := h.p.Init(plugin.InitContext{StateDir: h.p.base, Clock: h.clk, ManualTime: true,
		Reload: true, Sessions: h.sess, Complete: h.p.complete, RunTurn: h.p.runTurn}, cfg); err != nil {
		t.Fatal(err)
	}
	if got, _ := h.p.NextBackgroundAt(at); !got.Equal(next) {
		t.Fatalf("常规排期被调高上限提前了：%v → %v", next, got)
	}
}

func TestRecentEventAndCueAfterReadableScopeNarrows(t *testing.T) {
	h := newHarness(t, time.Date(2026, 12, 8, 10, 0, 0, 0, time.Local), map[string]any{"chance": 100})
	at := h.advance(t) // 事件在共享域生成，人物清单当时不限制范围
	ctx := clock.With(context.Background(), h.clk)
	for _, sc := range []plugin.Scope{{Write: "outer", Read: []string{"outer"}}, {}} {
		text, err := h.p.TurnPrompt(ctx, plugin.TurnEvent{SessionID: "s1", Scope: sc})
		if err != nil || text == "" || strings.Contains(text, h.auxText) != (sc.Read == nil) {
			t.Fatalf("范围 %+v 下最近事件错误：%q，%v", sc, text, err)
		}
		cues := cue.TakeFor(at, func(c cue.Cue) bool { return c.VisibleTo(sc) })
		if (len(cues) == 1) != (sc.Read == nil) {
			t.Fatalf("范围 %+v 下取到 %d 条理由", sc, len(cues))
		}
	}
}

func TestTurnNotStartedKeepsTheEventPending(t *testing.T) {
	start := time.Date(2026, 12, 8, 10, 0, 0, 0, time.Local)
	h := newHarness(t, start, map[string]any{"chance": 100, "interval_minutes": 60})
	h.p.runTurn = func(context.Context, string, string) (string, error) {
		return "", plugin.ErrTurnNotStarted
	}

	next, _ := h.p.NextBackgroundAt(start)
	h.clk.Set(next)
	err := h.p.RunBackground(clock.With(context.Background(), h.clk), next)
	if err == nil {
		t.Fatal("轮次未开始应当原样上抛")
	}
	st := h.p.snapshot().st
	if st.Pending == nil {
		t.Fatal("轮次未开始时事件应当保持待处理")
	}
	if len(st.Events) != 0 {
		t.Fatalf("轮次未开始不该记成发生过，实际 %d 条", len(st.Events))
	}
}

func TestNextCheckAlwaysMovesForward(t *testing.T) {
	start := time.Date(2026, 12, 8, 10, 0, 0, 0, time.Local)
	h := newHarness(t, start, map[string]any{"chance": 100, "interval_minutes": 60})

	for i := 0; i < 20; i++ {
		at := h.advance(t)
		next, ok := h.p.NextBackgroundAt(at)
		if !ok {
			t.Fatal("应当有下一次检查")
		}
		if !next.After(at) {
			t.Fatalf("下一次检查必须往后走：%v 不晚于 %v", next, at)
		}
	}
}

func TestOrdinaryTurnErrorKeepsThePending(t *testing.T) {
	start := time.Date(2026, 12, 8, 10, 0, 0, 0, time.Local)
	h := newHarness(t, start, map[string]any{"chance": 100, "interval_minutes": 60})
	h.p.runTurn = func(context.Context, string, string) (string, error) {
		return "", errors.New("模型请求失败")
	}

	h.advance(t)
	if h.p.snapshot().st.Pending == nil {
		t.Fatal("正文没进去时事件应当留在待办里")
	}
	if got := len(h.p.snapshot().st.Events); got != 0 {
		t.Fatalf("正文没进去时不该记成发生过，实际 %d 件", got)
	}
}

func TestTightenedScopeDropsTheEvent(t *testing.T) {
	start := time.Date(2026, 12, 8, 10, 0, 0, 0, time.Local)
	h := newHarness(t, start, map[string]any{"chance": 100, "interval_minutes": 60})

	// 生成时这份范围是不限制；这一轮的范围收紧了，正文里可能有现在不该出现的人名。
	h.decided = plugin.Scope{Write: "", Read: []string{"a"}}
	h.decidedSet = true

	h.advance(t)
	if len(h.blocks) != 0 {
		t.Fatalf("范围收紧时不该注入正文，实际注入了 %d 块", len(h.blocks))
	}
	if h.p.snapshot().st.Pending != nil {
		t.Fatal("范围收紧后这份正文应当作废，下一拍按现在的范围重新生成")
	}
	if got := len(h.p.snapshot().st.Events); got != 0 {
		t.Fatalf("范围收紧时不该记成发生过，实际 %d 件", got)
	}
}

func TestFreshEnableForgetsStaleScopes(t *testing.T) {
	dir := t.TempDir()
	p := New(nil)
	if err := p.Init(plugin.InitContext{StateDir: dir, ManualTime: true}, nil); err != nil {
		t.Fatal(err)
	}
	p.rememberScope("s1", plugin.Scope{Write: "inner", Read: []string{"outer", "inner"}})
	p.Stop()

	// 停用期间用户可能换过人格，那份记录已经不准了：重新启用时应当清掉。
	p2 := New(nil)
	if err := p2.Init(plugin.InitContext{StateDir: dir, ManualTime: true}, nil); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(p2.Stop)
	if _, ok := p2.scopeOf("s1"); ok {
		t.Fatal("重新启用时应当把过期的域记录清掉")
	}
}

func TestUnobservedSessionIsDeferred(t *testing.T) {
	start := time.Date(2026, 12, 8, 10, 0, 0, 0, time.Local)
	h := newHarness(t, start, map[string]any{"chance": 100, "interval_minutes": 60})

	// 刚启用时还没观测过任何一轮：域未知，不能拿「不限制」当共享域用。
	h.sess.id = "s2"
	h.sess.exists = map[string]bool{"s1": true, "s2": true}
	h.advance(t)
	if len(h.turns) != 0 {
		t.Fatalf("域未知时不该有事件发生，实际 %d 轮", len(h.turns))
	}
	if h.aux != 0 {
		t.Fatalf("域未知时不该生成事件，实际调了 %d 次辅助调用", h.aux)
	}
}

func TestEventBodyNotInjectedWhenPersonaChanged(t *testing.T) {
	start := time.Date(2026, 12, 8, 10, 0, 0, 0, time.Local)
	h := newHarness(t, start, map[string]any{"chance": 100, "interval_minutes": 60})

	// 插件记着的是里人格。
	h.p.rememberScope("s1", plugin.Scope{Write: "inner", Read: []string{"outer", "inner"}})
	// 但这一轮 Agent 裁决出来的是表人格：插件停用期间用户切回去了。
	h.decided = plugin.Scope{Write: "outer", Read: []string{"outer"}}
	h.decidedSet = true

	h.advance(t)
	if len(h.blocks) != 0 {
		t.Fatalf("人格对不上时不该注入正文，实际注入了 %d 块", len(h.blocks))
	}
	if h.p.snapshot().st.Pending == nil {
		t.Fatal("人格对不上时事件应当留在待办里")
	}
	if got := len(h.p.snapshot().st.Events); got != 0 {
		t.Fatalf("人格对不上时不该记成发生过，实际 %d 件", got)
	}
}

func TestReadableScopeDistinguishesNilFromEmpty(t *testing.T) {
	p := New(nil)
	if err := p.Init(plugin.InitContext{StateDir: t.TempDir(), ManualTime: true}, nil); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(p.Stop)

	// 可读标签从「不限制」收紧成空白名单，必须记下来：漏了就会一直读全部人格目录。
	p.rememberScope("s1", plugin.Scope{Write: "a", Read: nil})
	p.rememberScope("s1", plugin.Scope{Write: "a", Read: []string{}})
	sc, ok := p.scopeOf("s1")
	if !ok {
		t.Fatal("应当有记录")
	}
	if sc.Read == nil {
		t.Fatal("可读标签收紧后必须记下来")
	}
}

func TestBusyDuringGenerationBlocksTheTurn(t *testing.T) {
	start := time.Date(2026, 12, 8, 10, 0, 0, 0, time.Local)
	h := newHarness(t, start, map[string]any{"chance": 100, "interval_minutes": 60})

	// 生成事件花了一次模型调用，这中间日程变成了重忙。
	h.onAux = func() {
		availability.Set(availability.State{
			Source: "agenda", Level: availability.Heavy, Since: start, Until: start.Add(time.Hour)})
	}
	t.Cleanup(func() { availability.Clear("agenda") })

	h.advance(t)
	if len(h.turns) != 0 {
		t.Fatalf("她正忙时不该启动轮次，实际 %d 轮", len(h.turns))
	}
	if h.p.snapshot().st.Pending == nil {
		t.Fatal("她正忙时待办应当留着")
	}
}

func TestDailyCountResetsAcrossDays(t *testing.T) {
	start := time.Date(2026, 12, 8, 10, 0, 0, 0, time.Local)
	h := newHarness(t, start, map[string]any{"chance": 100, "interval_minutes": 30, "daily_cap": 3})

	for i := 0; i < 3; i++ {
		h.advance(t)
	}
	if got := h.p.snapshot().st.dayCount(h.clk.Now()); got != 3 {
		t.Fatalf("第一天应当有三件，实际 %d", got)
	}
	// 第四拍：上限已满，不该再发生。
	h.advance(t)
	if got := len(h.p.snapshot().st.Events); got != 3 {
		t.Fatalf("第四拍不该再发生，实际 %d 件", got)
	}
	// 跨到第二天：第一件事就重新数，不能接着昨天的三件算。
	h.advance(t)
	if got := h.p.snapshot().st.dayCount(h.clk.Now()); got != 1 {
		t.Fatalf("第二天第一件之后计数应当是 1，实际 %d", got)
	}
}

func TestNextCheckRespectsMinimumInterval(t *testing.T) {
	start := time.Date(2026, 12, 8, 10, 0, 0, 0, time.Local)
	h := newHarness(t, start, map[string]any{"chance": 100, "interval_minutes": 120})

	at := h.advance(t)
	next, _ := h.p.NextBackgroundAt(at)
	if gap := next.Sub(at); gap < 120*time.Minute {
		t.Fatalf("下一次检查至少隔 120 分钟，实际 %v", gap)
	}
}

func TestPendingEventWaitsWhileBusy(t *testing.T) {
	start := time.Date(2026, 12, 8, 10, 0, 0, 0, time.Local)
	h := newHarness(t, start, map[string]any{"chance": 100, "interval_minutes": 60})
	h.p.runTurn = func(_ context.Context, sid, input string) (string, error) {
		h.turns = append(h.turns, input)
		h.turnSIDs = append(h.turnSIDs, sid)
		return "", plugin.ErrSessionBusy
	}

	h.advance(t)
	if h.p.snapshot().st.Pending == nil {
		t.Fatal("会话忙时事件应当留在待办里")
	}

	// 她开始忙了：待办也不该被送到面前。
	at := h.clk.Now()
	availability.Set(availability.State{Source: "agenda", Level: availability.Heavy, Since: at, Until: at.Add(time.Hour)})
	t.Cleanup(func() { availability.Clear("agenda") })

	h.advance(t)
	if h.p.snapshot().st.Pending == nil {
		t.Fatal("她正忙时待办应当留着")
	}
	if got := len(h.p.snapshot().st.Events); got != 0 {
		t.Fatalf("她正忙时不该送出事件，实际 %d 件", got)
	}
	if got := len(h.turns); got != 1 {
		t.Fatalf("她正忙时不该再启动轮次，实际启动 %d 次", got)
	}
}

func TestPendingEventStaysWithItsSession(t *testing.T) {
	start := time.Date(2026, 12, 8, 10, 0, 0, 0, time.Local)
	h := newHarness(t, start, map[string]any{"chance": 100, "interval_minutes": 60})
	h.p.runTurn = func(_ context.Context, sid, input string) (string, error) {
		h.turns = append(h.turns, input)
		h.turnSIDs = append(h.turnSIDs, sid)
		return "", plugin.ErrSessionBusy
	}

	h.advance(t)
	pending := h.p.snapshot().st.Pending
	if pending == nil {
		t.Fatal("会话忙时事件应当留在待办里")
	}
	if pending.Session != "s1" {
		t.Fatalf("待办应当记住原会话，实际 %q", pending.Session)
	}

	// 另一个会话成了最近活跃的：这件事仍该送回 s1。
	h.sess.exists = map[string]bool{"s1": true, "s2": true}
	h.sess.id = "s2"
	h.p.runTurn = func(_ context.Context, sid, input string) (string, error) {
		h.turnSIDs = append(h.turnSIDs, sid)
		h.turns = append(h.turns, input)
		return "", nil
	}

	h.advance(t)
	if len(h.turnSIDs) < 2 {
		t.Fatalf("第二拍应当把待办送出去，实际 %v", h.turnSIDs)
	}
	for _, sid := range h.turnSIDs {
		if sid != "s1" {
			t.Fatalf("待办应当送回原会话 s1，实际 %v", h.turnSIDs)
		}
	}
}

func TestAuxCallKeepsFullReadableScope(t *testing.T) {
	start := time.Date(2026, 12, 8, 10, 0, 0, 0, time.Local)
	h := newHarness(t, start, map[string]any{"chance": 100, "interval_minutes": 60})

	// 这个会话的可读域：写入 a，读 a 与 outer。
	sc := plugin.Scope{Write: "a", Read: []string{"a", "outer"}}
	h.p.rememberScope("s1", sc)

	h.advance(t)
	if h.auxScope.Read == nil {
		t.Fatal("辅助调用必须带着可读标签：漏了就等于读了全部人格")
	}
	if !slices.Equal(h.auxScope.Read, sc.Read) {
		t.Fatalf("辅助调用的可读域 = %v，期望 %v", h.auxScope.Read, sc.Read)
	}
	if h.auxScope.Write != sc.Write {
		t.Fatalf("辅助调用的写入域 = %q，期望 %q", h.auxScope.Write, sc.Write)
	}
}

func TestRecentEventsFollowReadableScope(t *testing.T) {
	now := time.Date(2026, 12, 8, 15, 0, 0, 0, time.Local)
	events := []Event{
		{At: now.Add(-10 * time.Minute), Kind: "朋友的消息", Text: "表人格的事", Domain: "outer"},
		{At: now.Add(-20 * time.Minute), Kind: "朋友的消息", Text: "里人格的事", Domain: "inner"},
		{At: now.Add(-30 * time.Minute), Kind: "朋友的消息", Text: "共享的事", Domain: ""},
	}

	// 表人格只读 outer 与共享。
	lines := recentLines("zh", events, now, plugin.Scope{Write: "outer", Read: []string{"outer"}})
	if len(lines) != 2 {
		t.Fatalf("表人格应当只看到两件，实际 %d", len(lines))
	}
	// 里人格读两侧。
	lines = recentLines("zh", events, now, plugin.Scope{Write: "inner", Read: []string{"outer", "inner"}})
	if len(lines) != 3 {
		t.Fatalf("里人格应当看到三件，实际 %d", len(lines))
	}
}

func TestUnknownScopeWithTaggedDomainsIsDeferred(t *testing.T) {
	start := time.Date(2026, 12, 8, 10, 0, 0, 0, time.Local)
	h := newHarness(t, start, map[string]any{"chance": 100, "interval_minutes": 60})

	// 另一个会话用过带标签的可见域：说明这套设定里有多个人格。
	h.p.rememberScope("other", plugin.Scope{Write: "a", Read: []string{"a"}})
	// 目标会话没见过它的域，这时不敢把事情写进共享域。
	h.sess.id = "s2"
	h.advance(t)
	if len(h.turns) != 0 {
		t.Fatalf("域不明时不该有事件发生，实际跑了 %d 轮", len(h.turns))
	}
}

func TestScopeLearnedFromTurns(t *testing.T) {
	start := time.Date(2026, 12, 8, 10, 0, 0, 0, time.Local)
	h := newHarness(t, start, map[string]any{"chance": 100, "interval_minutes": 60})

	// 一轮对话告诉插件这个会话属于哪个可见域。
	if _, err := h.p.TurnPrompt(context.Background(), plugin.TurnEvent{
		SessionID: "s1", Scope: plugin.Scope{Write: "a"},
	}); err != nil {
		t.Fatal(err)
	}
	h.advance(t)
	if len(h.turns) != 1 {
		t.Fatalf("域已知时应当发生一件事，实际跑了 %d 轮", len(h.turns))
	}
	ev := h.p.snapshot().st.Events
	if len(ev) != 1 || ev[0].Domain != "a" {
		t.Fatalf("事件应当记在域 a 下：%+v", ev)
	}
}
