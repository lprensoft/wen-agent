package agent

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"wen/internal/llm"
	"wen/internal/plugin"
	"wen/internal/session"
)

// countingTool 数自己被真正执行了多少次——护栏拦下的那些不该走到这里。
type countingTool struct{ runs *int }

func (countingTool) Name() string        { return "echo" }
func (countingTool) Description() string { return "echo text back" }
func (countingTool) Schema() json.RawMessage {
	return json.RawMessage(`{"type":"object","properties":{"text":{"type":"string"}}}`)
}
func (t countingTool) Execute(context.Context, json.RawMessage) (string, error) {
	*t.runs++
	return "ok", nil
}

func TestGuardBlocksIdenticalCall(t *testing.T) {
	var g toolGuard
	call := llm.ToolCall{ID: "1", Name: "echo", Arguments: json.RawMessage(`{"a":1,"b":2}`)}
	if msg := g.check("", call); msg != "" {
		t.Fatalf("第一次调用不该被拦: %s", msg)
	}
	g.done(call) // 真的执行成功了，之后才算「已经做过」
	// 同一次调用换个键序、加些空白，仍是同一次调用
	same := llm.ToolCall{ID: "2", Name: "echo", Arguments: json.RawMessage(`{ "b": 2, "a": 1 }`)}
	msg := g.check("", same)
	if msg == "" {
		t.Fatal("同名同参的重复调用该被拦下")
	}
	if !strings.Contains(msg, "结束本轮") {
		t.Fatalf("拦截说明没告诉模型该怎么办: %s", msg)
	}
	// 参数不同就该放行：绕圈的那种每次都会变一点，靠下面的次数上限管
	other := llm.ToolCall{ID: "3", Name: "echo", Arguments: json.RawMessage(`{"a":1,"b":3}`)}
	if msg := g.check("", other); msg != "" {
		t.Fatalf("参数不同不该被拦: %s", msg)
	}
}

// 失败不是「已经做成」。第一次返回 error 后，模型用同样的参数重试必须放行；
// 只有成功执行过的那一次才进入去重表。
func TestGuardAllowsRetryAfterFailure(t *testing.T) {
	var g toolGuard
	call := llm.ToolCall{ID: "1", Name: "echo", Arguments: json.RawMessage(`{"a":1}`)}
	if msg := g.check("", call); msg != "" {
		t.Fatalf("第一次调用不该被拦: %s", msg)
	}
	// 执行失败：不调 done
	if msg := g.check("", call); msg != "" {
		t.Fatalf("失败后的同参重试不该被当成重复: %s", msg)
	}
	g.done(call)
	if msg := g.check("", call); msg == "" {
		t.Fatal("成功执行后再用同参调用才该被拦下")
	}
}

func TestGuardBlocksTooManySameTool(t *testing.T) {
	var g toolGuard
	for i := range maxSameTool {
		call := llm.ToolCall{Name: "echo", Arguments: json.RawMessage(`{"n":` + string(rune('0'+i)) + `}`)}
		if msg := g.check("", call); msg != "" {
			t.Fatalf("第 %d 次就被拦了: %s", i+1, msg)
		}
	}
	over := llm.ToolCall{Name: "echo", Arguments: json.RawMessage(`{"n":"x"}`)}
	if msg := g.check("", over); msg == "" {
		t.Fatalf("同一工具第 %d 次调用该被拦下", maxSameTool+1)
	}
	// 另一个工具不受影响：上限是按工具名各算各的
	if msg := g.check("", llm.ToolCall{Name: "other", Arguments: json.RawMessage(`{}`)}); msg != "" {
		t.Fatalf("别的工具不该受牵连: %s", msg)
	}
}

func TestGuardCanonicalArgsFallsBackOnBadJSON(t *testing.T) {
	if got := canonicalArgs(json.RawMessage(`不是 JSON`)); got != "不是 JSON" {
		t.Fatalf("解析不了时该用原文: %q", got)
	}
}

// 端到端：模型反复提交同一个调用，工具只被执行一次，轮次被护栏中止。
func TestRunAbortsOnRepeatedToolCalls(t *testing.T) {
	store, err := session.NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	meta, _ := store.Create()

	same := []llm.ToolCall{{ID: "c", Name: "echo", Arguments: json.RawMessage(`{"text":"hi"}`)}}
	provider := &mockProvider{turns: []mockTurn{
		{toolCalls: same}, {toolCalls: same}, {toolCalls: same},
		{toolCalls: same}, {toolCalls: same}, {toolCalls: same},
	}}
	runs := 0
	ag := New(provider, newTestManager(t, toolOnlyPlugin{countingTool{runs: &runs}}), store,
		Options{Model: "test", MaxTurns: 20})

	_, err = ag.RunTurn(context.Background(), meta.ID, "你好")
	if !errors.Is(err, errToolLoop) {
		t.Fatalf("该被护栏中止，实际 err=%v", err)
	}
	if runs != 1 {
		t.Fatalf("工具只该真正执行一次，实际 %d 次", runs)
	}
	// 拦了 maxGuardHits 次就收手，不该跑满 MaxTurns
	if provider.calls > maxGuardHits+1 {
		t.Fatalf("模型调用了 %d 次，护栏收手太晚", provider.calls)
	}

	// 每个 tool_call 都要有对应的结果，拦下也不例外——否则历史里留下悬挂的调用
	_, msgs, err := store.Get(meta.ID)
	if err != nil {
		t.Fatal(err)
	}
	calls, results := 0, 0
	for _, m := range msgs {
		calls += len(m.Message.ToolCalls)
		if m.Message.Role == llm.RoleTool {
			results++
		}
	}
	if calls != results {
		t.Fatalf("调用 %d 次、结果 %d 条，对不上", calls, results)
	}
}

// toolOnlyPlugin 是只提供一个工具的测试插件。
type toolOnlyPlugin struct{ tool plugin.Tool }

func (toolOnlyPlugin) Name() string                                  { return "counting_plugin" }
func (toolOnlyPlugin) Description() string                           { return "测试插件" }
func (toolOnlyPlugin) Init(plugin.InitContext, map[string]any) error { return nil }
func (toolOnlyPlugin) SystemPrompt() string                          { return "" }
func (p toolOnlyPlugin) Tools() []plugin.Tool                        { return []plugin.Tool{p.tool} }

// flakyTool 第一次用可重试错误失败，第二次成功。
type flakyTool struct{ runs *int }

func (flakyTool) Name() string            { return "flaky" }
func (flakyTool) Description() string     { return "fails once then succeeds" }
func (flakyTool) Schema() json.RawMessage { return json.RawMessage(`{"type":"object"}`) }
func (t flakyTool) Execute(context.Context, json.RawMessage) (string, error) {
	*t.runs++
	if *t.runs == 1 {
		return "", plugin.Retryable(errors.New("temporary"))
	}
	return "ok", nil
}

// terminalTool 每次都按不可重试的错误失败（像用户拒绝或送达状态未知）。
type terminalTool struct{ runs *int }

func (terminalTool) Name() string            { return "terminal" }
func (terminalTool) Description() string     { return "always fails terminally" }
func (terminalTool) Schema() json.RawMessage { return json.RawMessage(`{"type":"object"}`) }
func (t terminalTool) Execute(context.Context, json.RawMessage) (string, error) {
	*t.runs++
	return "", errors.New("denied")
}

// 可重试的失败不记「已经做过」：模型用原参数再试必须真正执行。
func TestRunRetriesRetryableToolError(t *testing.T) {
	store, err := session.NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	meta, _ := store.Create()
	call := llm.ToolCall{ID: "c", Name: "flaky", Arguments: json.RawMessage(`{"x":1}`)}
	provider := &mockProvider{turns: []mockTurn{
		{toolCalls: []llm.ToolCall{call}},
		{toolCalls: []llm.ToolCall{call}},
		{content: "done"},
	}}
	runs := 0
	ag := New(provider, newTestManager(t, toolOnlyPlugin{flakyTool{runs: &runs}}), store,
		Options{Model: "test", MaxTurns: 10})

	if _, err := ag.RunTurn(context.Background(), meta.ID, "你好"); err != nil {
		t.Fatal(err)
	}
	if runs != 2 {
		t.Fatalf("可重试的失败后应再执行一次，实际 %d 次", runs)
	}
	// 模型受系统提示约束，不会主动重试；可重试的失败回执必须把这句话带给它。
	_, msgs, err := store.Get(meta.ID)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, m := range msgs {
		if m.Message.Role == llm.RoleTool && strings.Contains(m.Message.Content, guardRetryableZH) {
			found = true
			break
		}
	}
	if !found {
		t.Fatal("可重试的失败回执应明确告诉模型可以原参数重试")
	}
}

// 送达未知、用户拒绝这类失败按「已经试过」处理：同参重试不执行。
func TestRunBlocksRetryAfterTerminalToolError(t *testing.T) {
	store, err := session.NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	meta, _ := store.Create()
	call := llm.ToolCall{ID: "c", Name: "terminal", Arguments: json.RawMessage(`{}`)}
	provider := &mockProvider{turns: []mockTurn{
		{toolCalls: []llm.ToolCall{call}},
		{toolCalls: []llm.ToolCall{call}},
		{content: "done"},
	}}
	runs := 0
	ag := New(provider, newTestManager(t, toolOnlyPlugin{terminalTool{runs: &runs}}), store,
		Options{Model: "test", MaxTurns: 10})

	if _, err := ag.RunTurn(context.Background(), meta.ID, "你好"); err != nil {
		t.Fatal(err)
	}
	if runs != 1 {
		t.Fatalf("不可重试的失败后同参调用不该再执行，实际 %d 次", runs)
	}
}
