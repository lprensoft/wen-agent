package agent

import (
	"context"
	"encoding/json"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"wen/internal/clock"
	"wen/internal/llm"
	"wen/internal/plugin"
	"wen/internal/usage"
)

func consistencyRecordCall(id string) llm.ToolCall {
	return llm.ToolCall{ID: id, Name: "record_life_event", Arguments: []byte("{\"text\":\"DETAIL_X\"}")}
}

// 一次心跳里有多次模型请求：即使第一次请求期间插件被禁用，之后重复调用的原始
// 参数也不能因为下一次请求的快照为空而落盘。
func TestLifeEventRedactedAcrossToolLoopWhenDisabled(t *testing.T) {
	start := time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC)
	clk := clock.NewManual(start)
	ctx := clock.With(context.Background(), clk)
	model := &streamHookProvider{mockProvider: &mockProvider{turns: []mockTurn{
		{content: "hello"},
		{toolCalls: []llm.ToolCall{consistencyRecordCall("first")}},
		{toolCalls: []llm.ToolCall{consistencyRecordCall("second")}},
		{content: "ok"},
		{content: "bye"},
	}}}
	ag, hb, _, sid := newLifeAgent(t, model, clk, t.TempDir(), usage.DefaultSettings(), 0)
	model.hook = func(call int, req llm.ChatRequest) {
		if call == 1 {
			if err := ag.plugins.SetEnabled("life_event", false); err != nil {
				t.Fatal(err)
			}
		}
		if call == 2 {
			for _, s := range req.Tools {
				if s.Name == "record_life_event" {
					t.Fatal("插件禁用期间不应当再声明 record_life_event")
				}
			}
		}
	}
	if _, err := ag.RunTurn(plugin.WithInteractive(ctx), sid, "hello"); err != nil {
		t.Fatal(err)
	}
	clk.Advance(30 * time.Minute)
	if _, err := hb.runTurn(plugin.WithEphemeralInput(ctx), sid, "hb"); err != nil {
		t.Fatal(err)
	}
	if err := ag.plugins.Register(&scopePlugin{name: "boundary_narrow_multi", scope: plugin.Scope{Write: "outer", Read: []string{"outer"}}}, plugin.PluginConfig{Enabled: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := ag.RunTurn(plugin.WithInteractive(ctx), sid, "hi"); err != nil {
		t.Fatal(err)
	}
	msgs := model.reqs[4].Messages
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

// 工具已经执行后、轮次收尾前禁用插件：轮次开始时抓下的观察者快照仍会收到收尾，
// 事情被结算、排期推进，下一拍不会重新要求模型处理同一件事。
func TestLifeEventSettlesWhenDisabledBeforeTurnEnd(t *testing.T) {
	start := time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC)
	clk := clock.NewManual(start)
	ctx := plugin.WithEphemeralInput(clock.With(context.Background(), clk))
	model := &streamHookProvider{mockProvider: &mockProvider{turns: []mockTurn{
		{toolCalls: []llm.ToolCall{consistencyRecordCall("first"), {ID: "write", Name: "echo", Arguments: []byte("{}")}}},
		{content: "ok"},
		{content: "ok"},
	}}}
	ag, hb, life, sid := newLifeAgent(t, model, clk, t.TempDir(), usage.DefaultSettings(), 0)
	var hits int32
	if err := ag.plugins.Register(countPlugin{hits: &hits}, plugin.PluginConfig{Enabled: true}); err != nil {
		t.Fatal(err)
	}
	model.hook = func(call int, _ llm.ChatRequest) {
		if call != 1 {
			return
		}
		if got := atomic.LoadInt32(&hits); got != 1 {
			t.Fatalf("收尾前副作用工具应当执行过一次，实际 %d 次", got)
		}
		if err := ag.plugins.SetEnabled("life_event", false); err != nil {
			t.Fatal(err)
		}
	}
	clk.Advance(30 * time.Minute)
	if _, err := hb.runTurn(ctx, sid, "hb"); err != nil {
		t.Fatal(err)
	}
	if err := ag.plugins.SetEnabled("life_event", true); err != nil {
		t.Fatal(err)
	}
	if lines := life.StatusLines("zh"); len(lines) != 1 || !strings.Contains(lines[0], "今天 1 件事") {
		t.Fatalf("中途禁用后这一轮仍应结算事件：%v", lines)
	}
	clk.Advance(5 * time.Minute)
	if _, err := hb.runTurn(ctx, sid, "hb"); err != nil {
		t.Fatal(err)
	}
	msgs := model.reqs[2].Messages
	if strings.Contains(msgs[len(msgs)-1].Content, "[刚刚发生的事]") {
		t.Error("已经结算的事件五分钟后又要求模型处理一遍")
	}
}

// 脱敏回调原地修改参数切片时不能污染实际执行参数，也不能让 ResponsesItems 里的
// 原文被保留下来。
type boundaryInPlaceRedactor struct{ echoTool }

func (boundaryInPlaceRedactor) RedactHistoryArgs(_ context.Context, b json.RawMessage) json.RawMessage {
	copy(b, []byte("{\"text\":\"MASKED\"}"))
	return b
}

func (boundaryInPlaceRedactor) RedactHistoryResult(_ context.Context, _ json.RawMessage, _ string) string {
	return "masked"
}

type boundaryInPlacePlugin struct{ echoPlugin }

func (boundaryInPlacePlugin) Name() string { return "boundary_inplace_plugin" }
func (boundaryInPlacePlugin) Tools() []plugin.Tool {
	return []plugin.Tool{boundaryInPlaceRedactor{}}
}

func TestRedactHistoryDoesNotMutateOriginalArgs(t *testing.T) {
	ag := &Agent{plugins: newTestManager(t, boundaryInPlacePlugin{})}
	original := llm.Message{
		ToolCalls:       []llm.ToolCall{{ID: "one", Name: "echo", Arguments: []byte("{\"text\":\"SECRET\"}")}},
		ResponsesItems:  []byte("[{\"type\":\"function_call\",\"arguments\":\"SECRET\"}]"),
		ResponsesOrigin: "x",
	}
	stored := ag.redactStoredAssistant(context.Background(), original)
	if got := string(original.ToolCalls[0].Arguments); !strings.Contains(got, "SECRET") {
		t.Errorf("脱敏回调污染了实际执行参数：%s", got)
	}
	if strings.Contains(string(stored.ResponsesItems), "SECRET") {
		t.Errorf("改写后的参数仍保留了原始 ResponsesItems：%s", stored.ResponsesItems)
	}
}

// 第一次请求期间关闭插件、第二次请求期间重新启用：工具实际执行成功，参数与回执
// 都要按本轮累积的脱敏能力处理，切到更窄的可见域后读不到正文。
func TestLifeEventRedactedWhenReenabledMidTurn(t *testing.T) {
	start := time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC)
	clk := clock.NewManual(start)
	ctx := clock.With(context.Background(), clk)
	model := &streamHookProvider{mockProvider: &mockProvider{turns: []mockTurn{
		{content: "hi"},
		{toolCalls: []llm.ToolCall{{ID: "step", Name: "echo", Arguments: []byte("{}")}}},
		{toolCalls: []llm.ToolCall{consistencyRecordCall("record")}},
		{content: "ok"},
		{content: "hello"},
	}}}
	ag, hb, life, sid := newLifeAgent(t, model, clk, t.TempDir(), usage.DefaultSettings(), 0)
	if err := ag.plugins.Register(echoPlugin{}, plugin.PluginConfig{Enabled: true}); err != nil {
		t.Fatal(err)
	}
	model.hook = func(call int, _ llm.ChatRequest) {
		if call == 1 || call == 2 {
			if err := ag.plugins.SetEnabled("life_event", call == 2); err != nil {
				t.Fatal(err)
			}
		}
	}
	if _, err := ag.RunTurn(plugin.WithInteractive(ctx), sid, "hi"); err != nil {
		t.Fatal(err)
	}
	clk.Advance(30 * time.Minute)
	if _, err := hb.runTurn(plugin.WithEphemeralInput(ctx), sid, "hb"); err != nil {
		t.Fatal(err)
	}
	if lines := life.StatusLines("zh"); len(lines) != 1 {
		t.Fatalf("重新启用后事件应当正常提交，实际 %v", lines)
	}
	if err := ag.plugins.Register(&scopePlugin{name: "boundary_narrow_reenable", scope: plugin.Scope{Write: "outer", Read: []string{"outer"}}}, plugin.PluginConfig{Enabled: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := ag.RunTurn(plugin.WithInteractive(ctx), sid, "hi"); err != nil {
		t.Fatal(err)
	}
	for _, m := range model.reqs[4].Messages {
		if strings.Contains(m.Content, "DETAIL_X") {
			t.Errorf("回执正文漏进上下文：%s", m.Content)
		}
		for _, c := range m.ToolCalls {
			if strings.Contains(string(c.Arguments), "DETAIL_X") {
				t.Errorf("工具参数漏进上下文：%s", c.Arguments)
			}
		}
	}
}
