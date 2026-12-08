package lifeevent

import (
	"context"
	"strings"
	"testing"
	"time"

	"wen/internal/clock"
	"wen/internal/cue"
	"wen/internal/plugin"
)

// fakeSessions 是会话的只读窄查询，只答本测试关心的三件事。
type fakeSessions struct {
	id     string
	active time.Time // 最近一次真人交互的时刻
}

func (f *fakeSessions) LastActive() (string, time.Time, error) {
	return f.id, f.active, nil
}

func (f *fakeSessions) LastInteraction() (time.Time, error) { return f.active, nil }
func (f *fakeSessions) Exists(id string) bool               { return id == f.id }

// harness 是一次测试用的装配。
type harness struct {
	p       *Plugin
	clk     *clock.Manual
	sess    *fakeSessions
	turns   []string
	aux     int
	auxText string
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
		Complete: func(context.Context, string) (string, error) {
			h.aux++
			return h.auxText, nil
		},
		RunTurn: func(_ context.Context, sid, input string) (string, error) {
			if sid != h.sess.id {
				t.Errorf("轮次落在了会话 %q 上", sid)
			}
			h.turns = append(h.turns, input)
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
	if !strings.Contains(h.turns[0], h.auxText) {
		t.Errorf("轮次输入里应当带上模型写下的那件事：\n%s", h.turns[0])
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

func TestUnknownScopeWithTaggedDomainsIsDeferred(t *testing.T) {
	start := time.Date(2026, 12, 8, 10, 0, 0, 0, time.Local)
	h := newHarness(t, start, map[string]any{"chance": 100, "interval_minutes": 60})

	// 另一个会话用过带标签的可见域：说明这套设定里有多个人格。
	h.p.rememberScope("other", "a")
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
