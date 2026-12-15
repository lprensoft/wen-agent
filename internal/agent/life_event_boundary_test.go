package agent

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"wen/internal/clock"
	"wen/internal/llm"
	"wen/internal/plugin"
	"wen/internal/usage"
)

// streamHookProvider 在每次 ChatStream 开始前通知测试，用来模拟「模型响应期间
// 用户改了插件开关」。
type streamHookProvider struct {
	*mockProvider
	hook func(call int, req llm.ChatRequest)
}

func (p *streamHookProvider) ChatStream(ctx context.Context, req llm.ChatRequest) (<-chan llm.StreamEvent, error) {
	p.hook(p.calls, req)
	return p.mockProvider.ChatStream(ctx, req)
}

// 模型响应期间关闭生活事件插件：这次请求发出时已经声明了 record_life_event，落盘
// 脱敏必须按请求时的快照执行，不能因为插件已被禁用就把原始正文留在历史里。
func TestLifeEventHistoryRedactedWhenPluginDisabledDuringStream(t *testing.T) {
	start := time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC)
	clk := clock.NewManual(start)
	ctx := clock.With(context.Background(), clk)
	model := &streamHookProvider{mockProvider: &mockProvider{turns: []mockTurn{
		{content: "hi"},
		{toolCalls: []llm.ToolCall{{ID: "c1", Name: "record_life_event", Arguments: []byte("{\"text\":\"DETAIL_X\"}")}}},
		{content: ""},
		{content: "ok"},
	}}}
	ag, hb, _, sid := newLifeAgent(t, model, clk, t.TempDir(), usage.DefaultSettings(), 0)
	model.hook = func(call int, req llm.ChatRequest) {
		if call != 1 {
			return
		}
		last := req.Messages[len(req.Messages)-1]
		if !strings.Contains(last.Content, "[刚刚发生的事]") {
			t.Fatal("心跳请求里缺少事件块")
		}
		if err := ag.plugins.SetEnabled("life_event", false); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := ag.RunTurn(plugin.WithInteractive(ctx), sid, "hi"); err != nil {
		t.Fatal(err)
	}
	clk.Set(start.Add(30 * time.Minute))
	if _, err := hb.runTurn(plugin.WithEphemeralInput(ctx), sid, "hb"); err != nil {
		t.Fatal(err)
	}
	// 切到范围更窄的人格继续对话：历史里的工具参数不能泄露正文。
	if err := ag.plugins.Register(&scopePlugin{name: "narrow_scope", scope: plugin.Scope{Write: "outer", Read: []string{"outer"}}}, plugin.PluginConfig{Enabled: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := ag.RunTurn(plugin.WithInteractive(ctx), sid, "hi"); err != nil {
		t.Fatal(err)
	}
	msgs := model.reqs[len(model.reqs)-1].Messages
	for _, m := range msgs {
		if strings.Contains(m.Content, "DETAIL_X") {
			t.Errorf("正文经 %s 漏进上下文：%s", m.Role, m.Content)
		}
		for _, c := range m.ToolCalls {
			if strings.Contains(string(c.Arguments), "DETAIL_X") {
				t.Errorf("正文经工具调用 %s 漏进上下文：%s", c.Name, c.Arguments)
			}
		}
	}
}

// 不存在的工具不算「已经执行过工具」：轮次中途预算耗尽时不能据此把生活事件当作
// 已经发生，否则恢复预算后会把同一件事再做一遍。
func TestUnknownToolDoesNotMarkToolsRan(t *testing.T) {
	start := time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC)
	clk := clock.NewManual(start)
	model := &mockProvider{turns: []mockTurn{{
		toolCalls: []llm.ToolCall{{ID: "c1", Name: "tool_not_registered", Arguments: []byte("{}")}},
		usage:     &llm.Usage{PromptTokens: 1},
	}}}
	_, hb, life, sid := newLifeAgent(t, model, clk, t.TempDir(), budgetSettings(10, usage.OverSkipBackground), 9)
	ctx := clock.With(context.Background(), clk)
	clk.Set(start.Add(30 * time.Minute))
	if _, err := hb.runTurn(plugin.WithEphemeralInput(ctx), sid, "hb"); !plugin.BudgetStoppedMidTurn(err) {
		t.Fatalf("应当在中途被预算拦下，实际 %v", err)
	}
	if lines := life.StatusLines("zh"); len(lines) != 0 {
		t.Fatalf("没有工具真正执行，不该计入生活事件：%v", lines)
	}
}

// reenableOnStreamProvider 第一次调用直接失败；之后的调用在发出请求前执行 fn。
type reenableOnStreamProvider struct {
	*mockProvider
	fn func()
}

func (p *reenableOnStreamProvider) ChatStream(ctx context.Context, req llm.ChatRequest) (<-chan llm.StreamEvent, error) {
	if p.fn == nil {
		return nil, errors.New("offline")
	}
	p.fn()
	return p.mockProvider.ChatStream(ctx, req)
}

// 失败后禁用再重新启用生活事件：插件没有重新 Init，旧激活必须已经清掉，并且激活
// 要与具体轮次绑定，另一轮没有注入事件的收尾不能提交旧事。
func TestLifeEventDoesNotCommitAfterReenable(t *testing.T) {
	start := time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC)
	clk := clock.NewManual(start)
	ctx := plugin.WithEphemeralInput(clock.With(context.Background(), clk))
	model := &reenableOnStreamProvider{mockProvider: &mockProvider{turns: []mockTurn{{content: "ok"}}}}
	ag, hb, life, sid := newLifeAgent(t, model, clk, t.TempDir(), usage.DefaultSettings(), 0)

	clk.Set(start.Add(30 * time.Minute))
	if _, err := hb.runTurn(ctx, sid, "hb"); err == nil {
		t.Fatal("第一次心跳应当失败")
	}
	if err := ag.plugins.SetEnabled("life_event", false); err != nil {
		t.Fatal(err)
	}
	clk.Set(start.Add(2 * time.Hour))
	model.fn = func() {
		if err := ag.plugins.SetEnabled("life_event", true); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := hb.runTurn(ctx, sid, "hb"); err != nil {
		t.Fatal(err)
	}
	msgs := model.reqs[0].Messages
	if strings.Contains(msgs[len(msgs)-1].Content, "[刚刚发生的事]") {
		t.Fatal("重新启用前的这一轮不该注入事件")
	}
	if lines := life.StatusLines("zh"); len(lines) != 0 {
		t.Fatalf("没有注入事件的收尾提交了旧事件：%v", lines)
	}
}

// 脱敏回调 panic 必须被隔离并落成安全占位，不能把进程带崩，也不能回退到原文。
type guardPanicRedactorTool struct{}

func (guardPanicRedactorTool) Name() string            { return "guard_redact_echo" }
func (guardPanicRedactorTool) Description() string     { return "" }
func (guardPanicRedactorTool) Schema() json.RawMessage { return json.RawMessage(`{"type":"object"}`) }
func (guardPanicRedactorTool) Execute(context.Context, json.RawMessage) (string, error) {
	return "", nil
}
func (guardPanicRedactorTool) RedactHistoryArgs(context.Context, json.RawMessage) json.RawMessage {
	panic("redactor args failed")
}
func (guardPanicRedactorTool) RedactHistoryResult(context.Context, json.RawMessage, string) string {
	panic("redactor result failed")
}

type guardPanicRedactorPlugin struct{ echoPlugin }

func (guardPanicRedactorPlugin) Name() string         { return "guard_panic_redactor_plugin" }
func (guardPanicRedactorPlugin) Tools() []plugin.Tool { return []plugin.Tool{guardPanicRedactorTool{}} }

func TestRedactHistoryPanicIsolated(t *testing.T) {
	ag := &Agent{plugins: newTestManager(t, guardPanicRedactorPlugin{})}
	defer func() {
		if v := recover(); v != nil {
			t.Fatalf("脱敏回调 panic 泄漏到了调用方：%v", v)
		}
	}()
	call := llm.ToolCall{Name: "guard_redact_echo", Arguments: json.RawMessage(`{"text":"SECRET"}`)}
	m := ag.redactStoredAssistant(context.Background(), llm.Message{ToolCalls: []llm.ToolCall{call}})
	if got := string(m.ToolCalls[0].Arguments); strings.Contains(got, "SECRET") {
		t.Errorf("脱敏失败时回退到了原始参数：%s", got)
	}
	if got := string(m.ToolCalls[0].Arguments); got != "{}" {
		t.Errorf("脱敏失败时参数应落成空对象占位，实际 %q", got)
	}
	res := ag.redactToolResult(context.Background(), call, "SECRET_RESULT")
	if res == "" || strings.Contains(res, "SECRET_RESULT") {
		t.Errorf("脱敏失败时回执应落成安全占位，实际 %q", res)
	}
}
