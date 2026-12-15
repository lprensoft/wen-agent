package lifeevent

import (
	"context"
	"strings"
	"testing"
	"time"

	"wen/internal/availability"
	"wen/internal/plugin"
)

// 未激活的待重试事件不能被写入正文：那一拍没有注入事件，模型却调用记录工具时
// 必须拒绝，否则之后正常心跳即使没重新记录也会把误写的正文提交落盘。
func TestInactiveInflightRejectsRecord(t *testing.T) {
	start := time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC)
	h := newHarness(t, start, map[string]any{"chance": 100})
	at := h.due()
	sc := plugin.Scope{}
	h.heartbeatPrompt("s1", sc)
	h.p.OnTurnAbort(h.heartbeatCtx("s1", sc), plugin.TurnAbortEvent{SessionID: "s1", Origin: heartbeatOrigin, ToolsRan: false})

	h.clk.Set(at.Add(2 * time.Minute))
	availability.Set(availability.State{Source: "boundary_test", Level: availability.Heavy, Since: h.clk.Now(), Until: at.Add(3 * time.Minute)})
	defer availability.Clear("boundary_test")
	if b := h.heartbeatPrompt("s1", sc); strings.Contains(b, justHeaderZH) {
		t.Fatal("忙碌时不该注入事件")
	}
	if result, err := h.record(h.heartbeatCtx("s1", sc), "unprompted"); err == nil {
		t.Fatalf("未激活的事件接受了正文：%s", result)
	}
	h.endHeartbeat("s1", sc, "", false)

	h.clk.Set(at.Add(4 * time.Minute))
	if b := h.heartbeatPrompt("s1", sc); !strings.Contains(b, justHeaderZH) {
		t.Fatal("条件恢复后的下一拍应当重试事件")
	}
	h.endHeartbeat("s1", sc, "", false)
	if st := h.state(); len(st.Events) > 0 && st.Events[0].Text == "unprompted" {
		t.Fatalf("未注入事件的那一拍写下的正文被提交了：%q", st.Events[0].Text)
	}
}

// 激活状态绑定到具体轮次：插件被禁用期间没有注入事件的另一轮收尾时，不能把上一轮
// 留下的激活顺手提交；未执行工具的失败也必须立刻清掉激活标记。
func TestInflightActivationBoundToTurn(t *testing.T) {
	t.Run("stale activation rejected", func(t *testing.T) {
		start := time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC)
		h := newHarness(t, start, map[string]any{"chance": 100})
		at := h.due()
		if block := h.heartbeatPrompt("s1", plugin.Scope{}); !strings.Contains(block, justHeaderZH) {
			t.Fatalf("应当触发事件：%q", block)
		}
		// 90 分钟后另一轮心跳收尾，而这一轮根本没有注入事件（插件当时被禁用）。
		later := at.Add(90 * time.Minute)
		h.clk.Set(later)
		h.p.OnTurnEnd(context.Background(), plugin.TurnEndEvent{
			SessionID: "s1", Origin: heartbeatOrigin, FinalText: "ok", StartedAt: later, EndedAt: later,
		})
		st := h.state()
		if st.DayCount != 0 || len(st.Events) != 0 {
			t.Fatalf("跨轮提交了旧事件：%+v", st)
		}
		if h.p.inflight["s1"] != nil {
			t.Fatal("过期的激活应当被丢弃")
		}
	})

	t.Run("abort without tools clears activation", func(t *testing.T) {
		start := time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC)
		h := newHarness(t, start, map[string]any{"chance": 100})
		at := h.due()
		if block := h.heartbeatPrompt("s1", plugin.Scope{}); !strings.Contains(block, justHeaderZH) {
			t.Fatalf("应当触发事件：%q", block)
		}
		h.p.OnTurnAbort(h.heartbeatCtx("s1", plugin.Scope{}), plugin.TurnAbortEvent{
			SessionID: "s1", Origin: heartbeatOrigin, ToolsRan: false, StartedAt: at, EndedAt: at,
		})
		inf := h.p.inflight["s1"]
		if inf == nil {
			t.Fatal("未执行工具的失败应保留待重试事件")
		}
		if inf.active {
			t.Fatal("未执行工具的失败应当立刻清掉激活标记")
		}
		h.endHeartbeat("s1", plugin.Scope{}, "ok", false)
		if st := h.state(); st.DayCount != 0 || len(st.Events) != 0 {
			t.Fatalf("清掉激活后收尾不该提交事件：%+v", st)
		}
	})
}
