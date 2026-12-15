package lifeevent

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"wen/internal/availability"
	"wen/internal/clock"
	"wen/internal/cue"
	"wen/internal/plugin"
)

// fakeSessions 是会话的只读窄查询，只答本测试关心的几件事。
type fakeSessions struct {
	id     string
	active time.Time // 最近一次真人交互的时刻
}

func (f *fakeSessions) LastActive() (string, time.Time, error) {
	return f.id, f.active, nil
}

func (f *fakeSessions) LastInteraction() (time.Time, error) { return f.active, nil }

func (f *fakeSessions) Exists(id string) bool { return id == f.id }

// harness 是一次测试用的装配。没有后台循环：事件只在显式调 TurnPrompt 的
// 心跳轮次里发生，轮次收尾由 OnTurnEnd 显式调用。
type harness struct {
	t    *testing.T
	p    *Plugin
	clk  *clock.Manual
	sess *fakeSessions
	ictx plugin.InitContext
}

func newHarness(t *testing.T, start time.Time, cfg map[string]any) *harness {
	t.Helper()
	clk := clock.NewManual(start)
	sess := &fakeSessions{id: "s1", active: start.Add(-2 * time.Hour)}
	p := New()
	ictx := plugin.InitContext{
		StateDir:   t.TempDir(),
		Clock:      clk,
		ManualTime: true,
		Sessions:   sess,
	}
	if err := p.Init(ictx, cfg); err != nil {
		t.Fatal(err)
	}
	cue.Reset()
	t.Cleanup(cue.Reset)
	return &harness{t: t, p: p, clk: clk, sess: sess, ictx: ictx}
}

// heartbeatCtx 造一个与真实心跳轮次同样标记的上下文。
func (h *harness) heartbeatCtx(sid string, scope plugin.Scope) context.Context {
	ctx := clock.With(context.Background(), h.clk)
	ctx = plugin.WithTurnOrigin(ctx, heartbeatOrigin)
	ctx = plugin.WithSessionID(ctx, sid)
	ctx = plugin.WithScope(ctx, scope)
	return ctx
}

func (h *harness) foregroundCtx(sid string, scope plugin.Scope) context.Context {
	ctx := clock.With(context.Background(), h.clk)
	ctx = plugin.WithSessionID(ctx, sid)
	ctx = plugin.WithScope(ctx, scope)
	return ctx
}

// heartbeatPrompt 跑一次心跳轮次的 TurnPrompt。
func (h *harness) heartbeatPrompt(sid string, scope plugin.Scope) string {
	h.t.Helper()
	ctx := h.heartbeatCtx(sid, scope)
	text, err := h.p.TurnPrompt(ctx, plugin.TurnEvent{SessionID: sid, Scope: scope})
	if err != nil {
		h.t.Fatal(err)
	}
	return text
}

// record 调一次 record_life_event 工具。
func (h *harness) record(ctx context.Context, text string) (string, error) {
	h.t.Helper()
	var tool plugin.Tool
	for _, tl := range h.p.Tools() {
		if tl.Name() == "record_life_event" {
			tool = tl
		}
	}
	if tool == nil {
		h.t.Fatal("缺少 record_life_event 工具")
	}
	args, err := json.Marshal(map[string]string{"text": text})
	if err != nil {
		h.t.Fatal(err)
	}
	return tool.Execute(ctx, args)
}

// endHeartbeat 模拟一轮心跳成功收尾。
func (h *harness) endHeartbeat(sid string, scope plugin.Scope, final string, hasMedia bool) {
	h.t.Helper()
	ctx := clock.With(context.Background(), h.clk)
	ctx = plugin.WithScope(ctx, scope)
	now := h.clk.Now()
	h.p.OnTurnEnd(ctx, plugin.TurnEndEvent{
		SessionID: sid,
		Origin:    heartbeatOrigin,
		UserInput: "[心跳]",
		FinalText: final,
		HasMedia:  hasMedia,
		StartedAt: now,
		EndedAt:   now,
	})
}

// due 把时钟拨到下一次排期并返回那一刻。
func (h *harness) due() time.Time {
	h.t.Helper()
	next := h.p.snapshot().st.NextAt
	if next.IsZero() {
		h.t.Fatal("应当有下一次排期")
	}
	h.clk.Set(next)
	return next
}

func (h *harness) state() state {
	return h.p.snapshot().st
}

// event 触发一件事并走完「记下文本 → 收尾」的完整流程，返回发生时刻。
func (h *harness) event(scope plugin.Scope, text string) time.Time {
	h.t.Helper()
	at := h.due()
	block := h.heartbeatPrompt("s1", scope)
	if !strings.Contains(block, justHeaderFor(h.p.langOf())) {
		h.t.Fatalf("应当触发一件事，实际的注入是：%q", block)
	}
	ctx := h.heartbeatCtx("s1", scope)
	if _, err := h.record(ctx, text); err != nil {
		h.t.Fatalf("record_life_event: %v", err)
	}
	h.endHeartbeat("s1", scope, "嗯", false)
	if got := h.state().LastEvent; !got.Equal(at) {
		h.t.Fatalf("LastEvent = %v，期望 %v", got, at)
	}
	return at
}

func TestEventHappensInsideHeartbeatTurn(t *testing.T) {
	start := time.Date(2026, 12, 8, 10, 0, 0, 0, time.Local)
	h := newHarness(t, start, map[string]any{"chance": 100, "interval_minutes": 60})

	at := h.due()
	block := h.heartbeatPrompt("s1", plugin.Scope{})
	if !strings.Contains(block, justHeaderZH) {
		t.Fatalf("心跳轮次应当注入刚刚发生的事：%q", block)
	}
	if strings.Contains(block, stateHeaderZH) {
		t.Fatalf("事件轮次不该同时注入最近发生的事：%q", block)
	}
	// 收尾之前不落盘、也不推进排期：轮次失败时这件事就算没发生。
	st := h.state()
	if len(st.Events) != 0 || st.dayCount(at) != 0 {
		t.Fatalf("收尾前不该记入事件表：%+v", st)
	}
	if !st.NextAt.Equal(at) {
		t.Fatalf("收尾前不该推进排期，NextAt = %v", st.NextAt)
	}

	ctx := h.heartbeatCtx("s1", plugin.Scope{})
	out, err := h.record(ctx, "  小林发消息\n问周末要不要一起看展 ")
	if err != nil {
		t.Fatalf("record_life_event: %v", err)
	}
	if !strings.Contains(out, "小林发消息 问周末要不要一起看展") {
		t.Errorf("工具回执里应当有压缩后的文本：%q", out)
	}
	// 同一轮再记一次要拦下。
	if _, err := h.record(ctx, "又一件"); err == nil {
		t.Error("同一轮不该允许重复记录")
	} else if !strings.Contains(err.Error(), "已经记过") {
		t.Errorf("重复记录的错误应当说清原因：%v", err)
	}

	h.endHeartbeat("s1", plugin.Scope{}, "好，周六见", false)
	st = h.state()
	if len(st.Events) != 1 {
		t.Fatalf("事件表里应当有一条，实际 %d 条", len(st.Events))
	}
	ev := st.Events[0]
	if ev.At != at {
		t.Errorf("事件时刻 = %v，期望 %v", ev.At, at)
	}
	if ev.Text != "小林发消息 问周末要不要一起看展" {
		t.Errorf("事件正文 = %q", ev.Text)
	}
	if ev.Kind == "" {
		t.Error("事件应当有性质")
	}
	if ev.Session != "s1" || ev.Domain != "" || ev.Read != nil {
		t.Errorf("事件应当记住当时的会话与可见域：%+v", ev)
	}
	if st.dayCount(at) != 1 {
		t.Errorf("今天应当记了一件事，实际 %d", st.dayCount(at))
	}
	if !st.NextAt.After(at) {
		t.Errorf("收尾后应当排下一拍：NextAt = %v", st.NextAt)
	}
	if st.WaitForDailyCap {
		t.Error("正常事件之后不该等日上限")
	}
	// 收尾后工具就不可再用了。
	if _, err := h.record(ctx, "第二件"); err == nil {
		t.Error("收尾之后不该还能记录")
	}

	lines := h.p.StatusLines("zh")
	if len(lines) != 1 || !strings.Contains(lines[0], "今天 1 件事") {
		t.Errorf("状态行应当报今天一件：%v", lines)
	}
}

func TestForegroundTurnDoesNotProduceOrAdvance(t *testing.T) {
	start := time.Date(2026, 12, 8, 10, 0, 0, 0, time.Local)
	h := newHarness(t, start, map[string]any{"chance": 100, "interval_minutes": 60})

	at := h.due()
	ctx := h.foregroundCtx("s1", plugin.Scope{})
	text, err := h.p.TurnPrompt(ctx, plugin.TurnEvent{SessionID: "s1", Scope: plugin.Scope{}})
	if err != nil {
		t.Fatal(err)
	}
	if text != "" {
		t.Fatalf("前台轮次不该注入事件：%q", text)
	}
	st := h.state()
	if len(st.Events) != 0 || !st.NextAt.Equal(at) {
		t.Fatalf("前台轮次不该动状态：%+v", st)
	}
	// 工具在前台轮次里也不可用。
	if _, err := h.record(ctx, "别处来的"); err == nil {
		t.Error("前台轮次不该能记录生活事件")
	} else if !strings.Contains(err.Error(), "心跳") {
		t.Errorf("错误应当说明只在心跳轮次可用：%v", err)
	}

	// 同一条时间线上心跳轮次照常发生。
	if block := h.heartbeatPrompt("s1", plugin.Scope{}); !strings.Contains(block, justHeaderZH) {
		t.Fatalf("心跳轮次应当触发事件：%q", block)
	}
}

func TestEmptyReplyPostsCueAndMediaOrTextSuppressesIt(t *testing.T) {
	start := time.Date(2026, 12, 8, 10, 0, 0, 0, time.Local)

	t.Run("empty reply posts cue", func(t *testing.T) {
		h := newHarness(t, start, map[string]any{"chance": 100, "interval_minutes": 60})
		scope := plugin.Scope{Write: "inner", Read: []string{"inner", "outer"}}
		at := h.due()
		if block := h.heartbeatPrompt("s1", scope); !strings.Contains(block, justHeaderZH) {
			t.Fatalf("应当触发事件：%q", block)
		}
		ctx := h.heartbeatCtx("s1", scope)
		if _, err := h.record(ctx, "朋友来电话说周末回来"); err != nil {
			t.Fatal(err)
		}
		h.endHeartbeat("s1", scope, "  ", false)

		cues := cue.Take(at.Add(time.Minute))
		if len(cues) != 1 {
			t.Fatalf("空回复应当投一条开口理由，实际 %d 条", len(cues))
		}
		c := cues[0]
		if c.Source != cueSource || c.Domain != "inner" {
			t.Errorf("理由来源或可见域不对：%+v", c)
		}
		if c.SourceScope == nil || c.SourceScope.Write != "inner" ||
			len(c.SourceScope.Read) != 2 {
			t.Errorf("带正文的理由应当带生成时的可见域：%+v", c.SourceScope)
		}
		if !strings.Contains(c.Text, "朋友来电话说周末回来") {
			t.Errorf("理由里应当带上事件正文：%q", c.Text)
		}
		if !c.Expire.Equal(at.Add(cueTTL)) {
			t.Errorf("理由过期时刻 = %v，期望 %v", c.Expire, at.Add(cueTTL))
		}
		if !c.VisibleTo(scope) {
			t.Error("生成它的那个域应当能读到这条理由")
		}
		if c.VisibleTo(plugin.Scope{Write: "outer", Read: []string{"outer"}}) {
			t.Error("只读 outer 的域不该看见 inner 的事")
		}
	})

	t.Run("text suppresses cue", func(t *testing.T) {
		h := newHarness(t, start, map[string]any{"chance": 100, "interval_minutes": 60})
		at := h.event(plugin.Scope{}, "有人敲门送了快递")
		if cues := cue.Take(at.Add(time.Minute)); len(cues) != 0 {
			t.Fatalf("有回复时不该投开口理由：%+v", cues)
		}
	})

	t.Run("media suppresses cue", func(t *testing.T) {
		h := newHarness(t, start, map[string]any{"chance": 100, "interval_minutes": 60})
		at := h.due()
		if block := h.heartbeatPrompt("s1", plugin.Scope{}); !strings.Contains(block, justHeaderZH) {
			t.Fatalf("应当触发事件：%q", block)
		}
		ctx := h.heartbeatCtx("s1", plugin.Scope{})
		if _, err := h.record(ctx, "有人送来一张照片"); err != nil {
			t.Fatal(err)
		}
		h.endHeartbeat("s1", plugin.Scope{}, "", true)
		if cues := cue.Take(at.Add(time.Minute)); len(cues) != 0 {
			t.Fatalf("发了图时不该再投开口理由：%+v", cues)
		}
	})
}

func TestNoTextSavesKindOnlyAndBareCue(t *testing.T) {
	start := time.Date(2026, 12, 8, 10, 0, 0, 0, time.Local)
	h := newHarness(t, start, map[string]any{"chance": 100, "interval_minutes": 60})

	at := h.due()
	if block := h.heartbeatPrompt("s1", plugin.Scope{}); !strings.Contains(block, justHeaderZH) {
		t.Fatalf("应当触发事件：%q", block)
	}
	// 模型没有调 record_life_event 就收尾了：事情照样算发生，只剩性质。
	h.endHeartbeat("s1", plugin.Scope{}, "", false)
	st := h.state()
	if len(st.Events) != 1 || st.Events[0].Text != "" || st.Events[0].Kind == "" {
		t.Fatalf("没记正文时应当只按性质保存：%+v", st.Events)
	}
	cues := cue.Take(at.Add(time.Minute))
	if len(cues) != 1 {
		t.Fatalf("空回复应当投一条开口理由，实际 %d 条", len(cues))
	}
	if cues[0].SourceScope != nil {
		t.Errorf("没有正文的理由不该带 SourceScope：%+v", cues[0].SourceScope)
	}
	if !strings.Contains(cues[0].Text, kinds.For("zh", st.Events[0].Kind)) {
		t.Errorf("bare 理由应当带上性质：%q", cues[0].Text)
	}
}

func TestRecordToolGuards(t *testing.T) {
	start := time.Date(2026, 12, 8, 10, 0, 0, 0, time.Local)
	h := newHarness(t, start, map[string]any{"chance": 100, "interval_minutes": 60})
	scope := plugin.Scope{}

	// 没有待收尾的事。
	ctx := h.heartbeatCtx("s1", scope)
	if _, err := h.record(ctx, "凭空来的"); err == nil || !strings.Contains(err.Error(), "没有") {
		t.Errorf("无事件时应当拒绝：%v", err)
	}

	// 有事件但文本为空。
	h.due()
	h.heartbeatPrompt("s1", scope)
	if _, err := h.record(h.heartbeatCtx("s1", scope), "   "); err == nil || !strings.Contains(err.Error(), "没写清") {
		t.Errorf("空文本应当拒绝：%v", err)
	}

	// 别的会话没有这件事。
	if _, err := h.record(h.heartbeatCtx("s2", scope), "别的会话"); err == nil || !strings.Contains(err.Error(), "没有") {
		t.Errorf("别的会话不该能记录：%v", err)
	}

	// 参数解不开。
	var tool plugin.Tool
	for _, tl := range h.p.Tools() {
		if tl.Name() == "record_life_event" {
			tool = tl
		}
	}
	if _, err := tool.Execute(h.heartbeatCtx("s1", scope), json.RawMessage("{")); err == nil {
		t.Error("非法 JSON 参数应当报错")
	}
	// Schema 是合法 JSON。
	var schema map[string]any
	if err := json.Unmarshal(tool.Schema(), &schema); err != nil {
		t.Errorf("Schema 不是合法 JSON：%v", err)
	}

	// 正常记一次。
	if _, err := h.record(h.heartbeatCtx("s1", scope), "朋友发来消息"); err != nil {
		t.Fatal(err)
	}
	if _, err := h.record(h.heartbeatCtx("s1", scope), "再说一次"); err == nil || !strings.Contains(err.Error(), "已经记过") {
		t.Errorf("重复记录应当拒绝：%v", err)
	}

	// 参数完全解不开时错误属于 BadArgs。
	if _, err := tool.Execute(h.heartbeatCtx("s1", scope), json.RawMessage("not json")); err == nil {
		t.Error("非法参数应当报错")
	}
}

func TestInflightRetryAndStaleExpiry(t *testing.T) {
	start := time.Date(2026, 12, 8, 10, 0, 0, 0, time.Local)
	h := newHarness(t, start, map[string]any{"chance": 100, "interval_minutes": 60})

	at := h.due()
	first := h.heartbeatPrompt("s1", plugin.Scope{})
	if !strings.Contains(first, justHeaderZH) {
		t.Fatalf("应当触发事件：%q", first)
	}
	// 轮次没有收尾（失败/取消/被预算拦下）：状态不动。
	st := h.state()
	if len(st.Events) != 0 || !st.NextAt.Equal(at) {
		t.Fatalf("没收尾时不该落盘或推进：%+v", st)
	}

	// 时效内，同一会话同一域再来一次心跳：接上同一件事，不重复掷骰。
	h.clk.Set(at.Add(2 * time.Minute))
	again := h.heartbeatPrompt("s1", plugin.Scope{})
	if again != first {
		t.Fatalf("时效内应当沿用同一件事：first=%q again=%q", first, again)
	}
	if n := len(h.p.inflight); n != 1 {
		t.Fatalf("不该堆出第二件待收尾的事，实际 %d 件", n)
	}

	// 超过 inflightTTL：旧事作罢，重新决定。
	h.clk.Set(at.Add(inflightTTL + time.Minute))
	retried := h.heartbeatPrompt("s1", plugin.Scope{})
	if !strings.Contains(retried, justHeaderZH) {
		t.Fatalf("过期后应当重新触发：%q", retried)
	}
	inf := h.p.inflight["s1"]
	if inf == nil {
		t.Fatal("应当有一件新的待收尾事件")
	}
	if inf.ev.At.Equal(at) {
		t.Error("过期之后应当是新的一件，时刻不该还是旧的")
	}
	// 记下并收尾：只提交新的一件。
	ctx := h.heartbeatCtx("s1", plugin.Scope{})
	if _, err := h.record(ctx, "新的一件事"); err != nil {
		t.Fatal(err)
	}
	h.endHeartbeat("s1", plugin.Scope{}, "嗯", false)
	st = h.state()
	if len(st.Events) != 1 || st.Events[0].Text != "新的一件事" {
		t.Fatalf("只应当提交新的一件：%+v", st.Events)
	}
}

func TestInflightScopeChangeDropsOldEvent(t *testing.T) {
	start := time.Date(2026, 12, 8, 10, 0, 0, 0, time.Local)
	h := newHarness(t, start, map[string]any{"chance": 100, "interval_minutes": 60})

	at := h.due()
	inner := plugin.Scope{Write: "inner", Read: []string{"inner"}}
	if block := h.heartbeatPrompt("s1", inner); !strings.Contains(block, justHeaderZH) {
		t.Fatalf("应当触发事件：%q", block)
	}
	old := h.p.inflight["s1"]
	if old == nil || old.ev.Domain != "inner" {
		t.Fatalf("应当记在 inner 域：%+v", old)
	}

	// 同一会话换到另一个域：旧的性质不能再给这个人格，应当按新域重新定。
	h.clk.Set(at.Add(time.Minute))
	outer := plugin.Scope{Write: "outer", Read: []string{"outer"}}
	block := h.heartbeatPrompt("s1", outer)
	if !strings.Contains(block, justHeaderZH) {
		t.Fatalf("换域后应当重新触发：%q", block)
	}
	inf := h.p.inflight["s1"]
	if inf == nil || inf.ev.Domain != "outer" {
		t.Fatalf("新事件应当记在 outer 域：%+v", inf)
	}
	if inf.ev.ID == old.ev.ID {
		t.Error("换域之后应当是另一件事")
	}
	// 用新域记下并收尾。
	ctx := h.heartbeatCtx("s1", outer)
	if _, err := h.record(ctx, "outer 的事"); err != nil {
		t.Fatal(err)
	}
	h.endHeartbeat("s1", outer, "嗯", false)
	st := h.state()
	if len(st.Events) != 1 || st.Events[0].Domain != "outer" || st.Events[0].Text != "outer 的事" {
		t.Fatalf("只应当提交新域的事：%+v", st.Events)
	}
}

func TestOnTurnEndIgnoresOtherOriginsAndSessions(t *testing.T) {
	start := time.Date(2026, 12, 8, 10, 0, 0, 0, time.Local)
	h := newHarness(t, start, map[string]any{"chance": 100, "interval_minutes": 60})
	scope := plugin.Scope{}
	h.due()
	if block := h.heartbeatPrompt("s1", scope); !strings.Contains(block, justHeaderZH) {
		t.Fatalf("应当触发事件：%q", block)
	}
	ctx := clock.With(context.Background(), h.clk)
	now := h.clk.Now()
	// 别的发起方与别的会话都不该收尾这件事。
	h.p.OnTurnEnd(ctx, plugin.TurnEndEvent{SessionID: "s1", Origin: "scheduler", FinalText: "嗯", EndedAt: now})
	h.p.OnTurnEnd(ctx, plugin.TurnEndEvent{SessionID: "s2", Origin: heartbeatOrigin, FinalText: "嗯", EndedAt: now})
	if len(h.state().Events) != 0 {
		t.Fatal("别的发起方或别的会话不该提交事件")
	}
	if h.p.inflight["s1"] == nil {
		t.Fatal("未匹配的收尾不该清掉原事件")
	}
	// 正确的发起方与会话才收尾。
	h.endHeartbeat("s1", scope, "嗯", false)
	if len(h.state().Events) != 1 {
		t.Fatal("心跳轮次收尾应当提交事件")
	}
}

func TestSchedulingSkipsDoNotAdvanceNextAt(t *testing.T) {
	start := time.Date(2026, 12, 8, 10, 0, 0, 0, time.Local)
	scope := plugin.Scope{}

	t.Run("outside window", func(t *testing.T) {
		h := newHarness(t, start, map[string]any{"chance": 100, "interval_minutes": 60})
		night := time.Date(2026, 12, 8, 23, 30, 0, 0, time.Local)
		h.clk.Set(night)
		h.p.mu.Lock()
		h.p.st.NextAt = night.Add(-time.Hour)
		h.p.mu.Unlock()
		if block := h.heartbeatPrompt("s1", scope); block != "" {
			t.Fatalf("夜里不该有事件：%q", block)
		}
		if !h.state().NextAt.Equal(night.Add(-time.Hour)) {
			t.Errorf("时段外不该推进 NextAt：%v", h.state().NextAt)
		}
	})

	t.Run("heavy availability", func(t *testing.T) {
		h := newHarness(t, start, map[string]any{"chance": 100, "interval_minutes": 60})
		at := h.due()
		availability.Set(availability.State{
			Source: "agenda", Level: availability.Heavy, Since: at, Until: at.Add(time.Hour),
		})
		t.Cleanup(func() { availability.Clear("agenda") })
		if block := h.heartbeatPrompt("s1", scope); block != "" {
			t.Fatalf("重忙时不该有事件：%q", block)
		}
		if !h.state().NextAt.Equal(at) {
			t.Errorf("重忙不该推进 NextAt：%v", h.state().NextAt)
		}
	})

	t.Run("recent chat", func(t *testing.T) {
		h := newHarness(t, start, map[string]any{"chance": 100, "interval_minutes": 60})
		at := h.due()
		h.sess.active = at.Add(-5 * time.Minute)
		if block := h.heartbeatPrompt("s1", scope); block != "" {
			t.Fatalf("刚聊过不该有事件：%q", block)
		}
		if !h.state().NextAt.Equal(at) {
			t.Errorf("刚聊过不该推进 NextAt：%v", h.state().NextAt)
		}
	})
}

func TestProbabilityMissAdvancesSchedule(t *testing.T) {
	start := time.Date(2026, 12, 8, 10, 0, 0, 0, time.Local)
	h := newHarness(t, start, map[string]any{"chance": 5, "interval_minutes": 60})

	// 找一刻掷骰不中的时刻（10:00 起逐分钟找，仍在 8–23 点窗口内）。
	var miss time.Time
	for i := 0; i < 500; i++ {
		tm := start.Add(time.Duration(i) * time.Minute)
		if roll01(rollSeed(tm, time.Time{}, "chance")) >= 0.05 {
			miss = tm
			break
		}
	}
	if miss.IsZero() {
		t.Fatal("找不到概率未中的测试时刻")
	}
	h.p.mu.Lock()
	h.p.st.NextAt = miss
	h.p.mu.Unlock()
	h.clk.Set(miss)

	if block := h.heartbeatPrompt("s1", plugin.Scope{}); block != "" {
		t.Fatalf("概率未中不该有事件：%q", block)
	}
	st := h.state()
	if !st.LastCheck.Equal(miss) {
		t.Errorf("LastCheck = %v，期望 %v", st.LastCheck, miss)
	}
	if !st.NextAt.After(miss) {
		t.Errorf("概率未中应当推进 NextAt：%v", st.NextAt)
	}
	if st.WaitForDailyCap {
		t.Error("概率未中不该标记等日上限")
	}
	if len(st.Events) != 0 {
		t.Error("概率未中不该留下事件")
	}
}

func TestDailyCapBlocksWithinDayAndRecoversTomorrow(t *testing.T) {
	start := time.Date(2026, 12, 8, 10, 0, 0, 0, time.Local)
	h := newHarness(t, start, map[string]any{"chance": 100, "interval_minutes": 30, "daily_cap": 1})

	h.event(plugin.Scope{}, "今天唯一的一件事")
	st := h.state()
	if st.dayCount(h.clk.Now()) != 1 {
		t.Fatalf("今天应当记了一件：%+v", st)
	}

	// 下一拍还在同一天：应当被日上限挡住并排到次日窗口开始；
	// 这一轮没有新事件，只会带上最近发生的事。
	at := h.due()
	if block := h.heartbeatPrompt("s1", plugin.Scope{}); strings.Contains(block, justHeaderZH) {
		t.Fatalf("到日上限后不该再有事件：%q", block)
	}
	st = h.state()
	wantNext := windowStartOf(at.AddDate(0, 0, 1))
	if !st.NextAt.Equal(wantNext) {
		t.Fatalf("日上限后排期 = %v，期望 %v", st.NextAt, wantNext)
	}
	if !st.WaitForDailyCap {
		t.Error("日上限后应当标记 WaitForDailyCap")
	}
	if !st.LastCheck.Equal(at) {
		t.Errorf("LastCheck = %v，期望 %v", st.LastCheck, at)
	}
	if len(st.Events) != 1 {
		t.Fatalf("被日上限挡住时不该留下事件：%+v", st.Events)
	}

	// 次日窗口开始：恢复，重新计数。
	h.clk.Set(st.NextAt)
	block := h.heartbeatPrompt("s1", plugin.Scope{})
	if !strings.Contains(block, justHeaderZH) {
		t.Fatalf("次日应当重新触发：%q", block)
	}
	ctx := h.heartbeatCtx("s1", plugin.Scope{})
	if _, err := h.record(ctx, "第二天的一件事"); err != nil {
		t.Fatal(err)
	}
	h.endHeartbeat("s1", plugin.Scope{}, "嗯", false)
	st = h.state()
	if st.Day != "2026-12-09" || st.DayCount != 1 {
		t.Fatalf("跨日应当重新计数：day=%s count=%d", st.Day, st.DayCount)
	}
	if st.WaitForDailyCap {
		t.Error("新的一天不该还标记等日上限")
	}
}

func TestRaisingDailyCapRecoversSameDay(t *testing.T) {
	start := time.Date(2026, 12, 8, 10, 0, 0, 0, time.Local)
	cfg := map[string]any{"chance": 100, "interval_minutes": 30, "daily_cap": 1}
	h := newHarness(t, start, cfg)

	h.event(plugin.Scope{}, "第一件")
	h.due()
	if block := h.heartbeatPrompt("s1", plugin.Scope{}); strings.Contains(block, justHeaderZH) {
		t.Fatalf("到日上限后不该再有事件：%q", block)
	}
	if !h.state().WaitForDailyCap {
		t.Fatal("应当标记等日上限")
	}

	// 用户在当天把上限调到 2：NextAt 应当从次日早上恢复到常规间隔附近。
	h.clk.Set(h.clk.Now().Add(2 * time.Minute))
	ictx := h.ictx
	ictx.Reload = true
	if err := h.p.Init(ictx, map[string]any{"chance": 100, "interval_minutes": 30, "daily_cap": 2}); err != nil {
		t.Fatal(err)
	}
	st := h.state()
	if st.WaitForDailyCap {
		t.Error("上限调高后应当清掉等日上限")
	}
	tomorrow := windowStartOf(start.AddDate(0, 0, 1))
	if !st.NextAt.Before(tomorrow) {
		t.Fatalf("上限调高后应当当天恢复排期：NextAt = %v", st.NextAt)
	}

	// 当天还能再发生一件。
	at := h.due()
	block := h.heartbeatPrompt("s1", plugin.Scope{})
	if !strings.Contains(block, justHeaderZH) {
		t.Fatalf("上限调高后当天应当还能触发：%q", block)
	}
	ctx := h.heartbeatCtx("s1", plugin.Scope{})
	if _, err := h.record(ctx, "第二件"); err != nil {
		t.Fatal(err)
	}
	h.endHeartbeat("s1", plugin.Scope{}, "嗯", false)
	if got := h.state().dayCount(at); got != 2 {
		t.Fatalf("当天应当记到两件，实际 %d", got)
	}
}

func TestReloadKeepsInflightEvent(t *testing.T) {
	start := time.Date(2026, 12, 8, 10, 0, 0, 0, time.Local)
	h := newHarness(t, start, map[string]any{"chance": 100, "interval_minutes": 60})
	at := h.due()
	block := h.heartbeatPrompt("s1", plugin.Scope{})
	if !strings.Contains(block, justHeaderZH) {
		t.Fatalf("应当触发事件：%q", block)
	}

	// 轮次进行中保存配置（热重载）：进行中的事不该丢。
	ictx := h.ictx
	ictx.Reload = true
	if err := h.p.Init(ictx, map[string]any{"chance": 100, "interval_minutes": 60}); err != nil {
		t.Fatal(err)
	}
	again := h.heartbeatPrompt("s1", plugin.Scope{})
	if again != block {
		t.Fatalf("热重载后应当接着同一件事：block=%q again=%q", block, again)
	}
	ctx := h.heartbeatCtx("s1", plugin.Scope{})
	if _, err := h.record(ctx, "重载后记下的"); err != nil {
		t.Fatalf("热重载后工具仍应可用：%v", err)
	}
	h.endHeartbeat("s1", plugin.Scope{}, "嗯", false)
	st := h.state()
	if len(st.Events) != 1 || st.Events[0].Text != "重载后记下的" || !st.LastEvent.Equal(at) {
		t.Fatalf("热重载后应正常收尾：%+v", st.Events)
	}
}

func TestRetryUpdatesReadScope(t *testing.T) {
	start := time.Date(2026, 12, 8, 10, 0, 0, 0, time.Local)
	h := newHarness(t, start, map[string]any{"chance": 100, "interval_minutes": 60})
	narrow := plugin.Scope{Write: "a", Read: []string{"a"}}
	wide := plugin.Scope{Write: "a", Read: []string{"a", "b"}}
	at := h.due()
	if block := h.heartbeatPrompt("s1", narrow); !strings.Contains(block, justHeaderZH) {
		t.Fatalf("应当触发事件：%q", block)
	}
	// 第一次轮次（窄范围）失败后，重试这一轮的可读范围变宽了。
	h.clk.Set(at.Add(5 * time.Minute))
	if block := h.heartbeatPrompt("s1", wide); !strings.Contains(block, justHeaderZH) {
		t.Fatalf("重试应当沿用同一件事：%q", block)
	}
	if _, err := h.record(h.heartbeatCtx("s1", wide), "only-from-b"); err != nil {
		t.Fatal(err)
	}
	h.endHeartbeat("s1", wide, "", false)

	// 正文是在宽范围里想定的，只读旧范围的轮次既看不到正文也领不到开口理由。
	ctx := h.foregroundCtx("s2", narrow)
	got, err := h.p.TurnPrompt(ctx, plugin.TurnEvent{SessionID: "s2", Scope: narrow})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(got, "only-from-b") {
		t.Errorf("窄范围不该看到宽范围写入的正文：%q", got)
	}
	if cue.PendingFor(h.clk.Now(), func(c cue.Cue) bool { return c.VisibleTo(narrow) }) {
		t.Error("窄范围不该领到从宽范围正文生成的开口理由")
	}
}

func TestRetryObeysDeliveryConditions(t *testing.T) {
	t.Run("night", func(t *testing.T) {
		start := time.Date(2026, 12, 8, 22, 48, 0, 0, time.Local)
		h := newHarness(t, start, map[string]any{"chance": 100, "interval_minutes": 60})
		at := h.due()
		if block := h.heartbeatPrompt("s1", plugin.Scope{}); !strings.Contains(block, justHeaderZH) {
			t.Fatalf("应当触发事件：%q", block)
		}
		h.clk.Set(at.Add(5 * time.Minute)) // 23:03，已经过了静默时段
		block := h.heartbeatPrompt("s1", plugin.Scope{})
		h.endHeartbeat("s1", plugin.Scope{}, "ok", false)
		if strings.Contains(block, justHeaderZH) {
			t.Errorf("夜间重试不该注入事件：%q", block)
		}
		st := h.state()
		if st.DayCount != 0 || len(st.Events) != 0 {
			t.Fatalf("夜间重试不该计入事件：%+v", st)
		}
	})

	t.Run("reduced cap", func(t *testing.T) {
		start := time.Date(2026, 12, 8, 10, 0, 0, 0, time.Local)
		h := newHarness(t, start, map[string]any{"chance": 100, "interval_minutes": 30, "daily_cap": 2})
		h.event(plugin.Scope{}, "第一件")
		at := h.due()
		if block := h.heartbeatPrompt("s1", plugin.Scope{}); !strings.Contains(block, justHeaderZH) {
			t.Fatalf("第二件应当触发：%q", block)
		}
		h.clk.Set(at.Add(time.Minute))
		reload := h.ictx
		reload.Reload = true
		if err := h.p.Init(reload, map[string]any{"chance": 100, "interval_minutes": 30, "daily_cap": 1}); err != nil {
			t.Fatal(err)
		}
		h.clk.Set(at.Add(5 * time.Minute))
		block := h.heartbeatPrompt("s1", plugin.Scope{})
		h.endHeartbeat("s1", plugin.Scope{}, "ok", false)
		if strings.Contains(block, justHeaderZH) {
			t.Errorf("当天已满上限后重试不该注入：%q", block)
		}
		st := h.state()
		if st.DayCount != 1 || len(st.Events) != 1 {
			t.Fatalf("上限为 1 时不该计入第二件：%+v", st)
		}
	})
}

func TestHotReloadKeepsCommittedStateBeforeSave(t *testing.T) {
	start := time.Date(2026, 12, 8, 10, 0, 0, 0, time.Local)
	h := newHarness(t, start, map[string]any{"chance": 100, "interval_minutes": 60})
	h.due()
	h.heartbeatPrompt("s1", plugin.Scope{})
	if _, err := h.record(h.heartbeatCtx("s1", plugin.Scope{}), "刚提交的"); err != nil {
		t.Fatal(err)
	}

	// 卡住保存：OnTurnEnd 已经更新内存、但落盘还排在锁上。此时保存配置触发
	// 热重载，不能拿磁盘上的旧状态把刚才的提交盖掉。
	h.p.saveMu.Lock()
	done := make(chan struct{}, 2)
	now := h.clk.Now()
	go func() {
		h.p.OnTurnEnd(context.Background(), plugin.TurnEndEvent{
			SessionID: "s1", Origin: heartbeatOrigin, FinalText: "嗯", EndedAt: now,
		})
		done <- struct{}{}
	}()
	deadline := time.Now().Add(2 * time.Second)
	for h.state().DayCount == 0 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if h.state().DayCount != 1 {
		h.p.saveMu.Unlock()
		t.Fatal("收尾没有先更新内存")
	}
	reload := h.ictx
	reload.Reload = true
	go func() {
		if err := h.p.Init(reload, map[string]any{"chance": 100, "interval_minutes": 60, "daily_cap": 4}); err != nil {
			t.Errorf("热重载失败: %v", err)
		}
		done <- struct{}{}
	}()
	// 给热重载留出走到读盘的时间：旧实现会在这里用磁盘上的旧状态覆盖内存。
	deadline = time.Now().Add(150 * time.Millisecond)
	for h.state().DayCount == 1 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	h.p.saveMu.Unlock()
	<-done
	<-done
	st := h.state()
	if st.DayCount != 1 || len(st.Events) != 1 || st.Events[0].Text != "刚提交的" {
		t.Fatalf("热重载丢失了还没落盘的提交：%+v", st)
	}
}

func TestRecentEventsFilteredByReadScope(t *testing.T) {
	start := time.Date(2026, 12, 8, 10, 0, 0, 0, time.Local)
	h := newHarness(t, start, map[string]any{"chance": 100, "interval_minutes": 30})

	inner := plugin.Scope{Write: "inner", Read: []string{"inner"}}
	h.event(inner, "里人格的私事")

	// 表人格只读 outer：看不见里人格的事。
	h.clk.Set(h.clk.Now().Add(time.Minute))
	outer := plugin.Scope{Write: "outer", Read: []string{"outer"}}
	ctx := h.foregroundCtx("s1", outer)
	got, err := h.p.TurnPrompt(ctx, plugin.TurnEvent{SessionID: "s1", Scope: outer})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(got, "里人格的私事") || strings.Contains(got, stateHeaderZH) {
		t.Fatalf("只读 outer 的轮次不该看见 inner 的事件：%q", got)
	}

	// 不限制范围的轮次读得到正文。
	full := plugin.Scope{}
	ctx = h.foregroundCtx("s1", full)
	got, err = h.p.TurnPrompt(ctx, plugin.TurnEvent{SessionID: "s1", Scope: full})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(got, stateHeaderZH) || !strings.Contains(got, "里人格的私事") {
		t.Fatalf("不限制范围的轮次应当看见全部事件：%q", got)
	}

	// 读得到事件（共享域或同域）但盖不住生成时的可读范围：只报裸行，不报正文。
	h2 := newHarness(t, start, map[string]any{"chance": 100, "interval_minutes": 30})
	unlimited := plugin.Scope{}
	h2.event(unlimited, "生成时读得到一切")
	h2.clk.Set(h2.clk.Now().Add(time.Minute))
	limited := plugin.Scope{Write: "", Read: []string{}}
	ctx = h2.foregroundCtx("s1", limited)
	got, err = h2.p.TurnPrompt(ctx, plugin.TurnEvent{SessionID: "s1", Scope: limited})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(got, stateHeaderZH) {
		t.Fatalf("共享事件应当仍可见（裸行）：%q", got)
	}
	if strings.Contains(got, "生成时读得到一切") {
		t.Fatalf("范围盖不住时不该报正文：%q", got)
	}
}

func TestInitLoadsLegacyStateAndPushesPastSchedule(t *testing.T) {
	// 与旧状态里的 +08:00 用同一个固定时区：测试不该随本机时区变化。
	loc := time.FixedZone("CST", 8*60*60)
	now := time.Date(2026, 12, 8, 10, 0, 0, 0, loc)
	dir := t.TempDir()
	legacy := `{
  "next_at": "2026-12-08T09:00:00+08:00",
  "last_check": "2026-12-08T08:30:00+08:00",
  "last_event": "2026-12-08T08:30:00+08:00",
  "day": "2026-12-08",
  "day_count": 1,
  "events": [{"id":"1","at":"2026-12-08T08:30:00+08:00","kind":"朋友的消息","text":"旧事","domain":"","read":null}],
  "pending": {"id":"2","kind":"一通电话"},
  "scopes": {"s1": {"write":"inner","read":["inner"]}}
}`
	if err := os.WriteFile(filepath.Join(dir, "state.json"), []byte(legacy), 0o600); err != nil {
		t.Fatal(err)
	}
	clk := clock.NewManual(now)
	sess := &fakeSessions{id: "s1", active: now.Add(-2 * time.Hour)}
	p := New()
	if err := p.Init(plugin.InitContext{
		StateDir: dir, Clock: clk, ManualTime: true, Sessions: sess,
	}, map[string]any{"chance": 100, "interval_minutes": 60}); err != nil {
		t.Fatal(err)
	}
	st := p.snapshot().st
	if len(st.Events) != 1 || st.Events[0].Text != "旧事" {
		t.Fatalf("旧状态里的事件应当读回来：%+v", st.Events)
	}
	if st.Day != "2026-12-08" || st.DayCount != 1 {
		t.Errorf("当天计数应当保留：%s %d", st.Day, st.DayCount)
	}
	if !st.NextAt.Equal(now.Add(startupDelay)) {
		t.Errorf("过去的排期应当推到启动缓冲之后：%v", st.NextAt)
	}
	if len(p.inflight) != 0 {
		t.Errorf("重启后不该有待收尾的事件：%+v", p.inflight)
	}
}

func TestInitRequiresStateDir(t *testing.T) {
	p := New()
	err := p.Init(plugin.InitContext{Lang: "zh"}, nil)
	if err == nil {
		t.Fatal("没有持久化目录时应当拒绝启用")
	}
	if errors.Is(err, context.Canceled) {
		t.Fatalf("不该是上下文错误：%v", err)
	}
}

func TestStatusLinesResetAcrossDays(t *testing.T) {
	start := time.Date(2026, 12, 8, 22, 0, 0, 0, time.Local)
	h := newHarness(t, start, map[string]any{"chance": 100, "interval_minutes": 30})
	if lines := h.p.StatusLines("zh"); len(lines) != 0 {
		t.Fatalf("今天还没有事件时不该报状态行：%v", lines)
	}
	h.event(plugin.Scope{}, "晚上的事")
	if lines := h.p.StatusLines("zh"); len(lines) != 1 || !strings.Contains(lines[0], "今天 1 件事") {
		t.Fatalf("应当报今天一件：%v", lines)
	}
	h.clk.Set(time.Date(2026, 12, 9, 9, 0, 0, 0, time.Local))
	if lines := h.p.StatusLines("zh"); len(lines) != 0 {
		t.Fatalf("跨日后不该再报昨天的件数：%v", lines)
	}
}
