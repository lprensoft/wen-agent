package agent

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"wen/internal/llm"
	"wen/internal/plugin"
	"wen/internal/plugin/builtin/growth"
)

// stopLaterOnEnd 在 OnTurnEnd 里禁用并停止后面注册的插件，用于验证收尾回调逐个复核生命周期。
type stopLaterOnEnd struct {
	depStub
	stop func()
}

func (p stopLaterOnEnd) OnTurnEnd(context.Context, plugin.TurnEndEvent)     { p.stop() }
func (p stopLaterOnEnd) OnTurnAbort(context.Context, plugin.TurnAbortEvent) { p.stop() }

func TestTurnEndSkipsObserverStoppedByEarlierCallback(t *testing.T) {
	dir := t.TempDir()
	m := plugin.NewManager(plugin.InitContext{ManualTime: true}, "", plugin.WithStateDir(dir))
	reg := func(p plugin.Plugin) {
		if err := m.Register(p, plugin.PluginConfig{Enabled: true}); err != nil {
			t.Fatal(err)
		}
	}
	// growth 依赖 roleplay 与 memory，按真实依赖顺序注册。
	reg(depStub{name: "roleplay"})
	reg(depStub{name: "memory"})
	reg(stopLaterOnEnd{depStub: depStub{name: "first"}, stop: func() {
		if err := m.SetEnabled("growth", false); err != nil {
			t.Fatal(err)
		}
	}})
	reg(growth.New())
	m.Resolve()
	t.Cleanup(m.StopAll)

	ctx := m.WithTurnScope(context.Background())
	m.TurnPrompts(ctx, plugin.TurnEvent{SessionID: "s"})
	m.NotifyTurnEnd(ctx, plugin.TurnEndEvent{SessionID: "s", Interactive: true})

	st, err := growth.NewStore("zh", filepath.Join(dir, "growth", "growth")).Load()
	if err != nil {
		t.Fatal(err)
	}
	if st.Dirty || st.LastReflect != "" {
		t.Errorf("growth wrote after Stop: dirty=%v lastReflect=%q", st.Dirty, st.LastReflect)
	}
}

// lateAbortObserver 在 Stop 后仍能记录是否被回调，用于验证失败收尾不回调已停止插件。
type lateAbortObserver struct {
	depStub
	stopped, called bool
}

func (p *lateAbortObserver) Stop()                                              { p.stopped = true }
func (p *lateAbortObserver) OnTurnAbort(context.Context, plugin.TurnAbortEvent) { p.called = true }

func TestTurnAbortSkipsObserverStoppedByEarlierCallback(t *testing.T) {
	m := plugin.NewManager(plugin.InitContext{}, "")
	tail := &lateAbortObserver{depStub: depStub{name: "last"}}
	first := stopLaterOnEnd{depStub: depStub{name: "first"}, stop: func() {
		if err := m.SetEnabled("last", false); err != nil {
			t.Fatal(err)
		}
	}}
	for _, p := range []plugin.Plugin{first, tail} {
		if err := m.Register(p, plugin.PluginConfig{Enabled: true}); err != nil {
			t.Fatal(err)
		}
	}
	ctx := m.WithTurnScope(context.Background())
	m.NotifyTurnAbort(ctx, plugin.TurnAbortEvent{SessionID: "s"})
	if !tail.stopped {
		t.Fatal("expected stopped")
	}
	if tail.called {
		t.Error("OnTurnAbort after Stop returned")
	}
}

// reinitTarget 停止后可在同一回调里重新初始化，验证旧轮次不会回调新生命周期的实例。
type reinitTarget struct {
	depStub
	calls int
}

func (p *reinitTarget) Stop() {}
func (p *reinitTarget) OnTurnEnd(context.Context, plugin.TurnEndEvent) {
	p.calls++
}

type reinitTrigger struct {
	depStub
	m *plugin.Manager
}

func (p *reinitTrigger) OnTurnEnd(context.Context, plugin.TurnEndEvent) {
	_ = p.m.SetEnabled("target", false)
	_ = p.m.SetEnabled("target", true)
}

func TestTurnEndSkipsObserverReinitializedAfterStop(t *testing.T) {
	m := plugin.NewManager(plugin.InitContext{}, "")
	trigger := &reinitTrigger{depStub: depStub{name: "trigger"}, m: m}
	target := &reinitTarget{depStub: depStub{name: "target"}}
	for _, p := range []plugin.Plugin{trigger, target} {
		if err := m.Register(p, plugin.PluginConfig{Enabled: true}); err != nil {
			t.Fatal(err)
		}
	}
	ctx := m.WithTurnScope(context.Background())
	m.NotifyTurnEnd(ctx, plugin.TurnEndEvent{SessionID: "s"})
	if target.calls != 0 {
		t.Errorf("old turn notified reinitialized instance: calls=%d", target.calls)
	}
}

// maskedTool705 实现历史脱敏，但插件在 Stop 后会释放工具清单。
type maskedTool705 struct{ echoTool }

func (maskedTool705) RedactHistoryArgs(context.Context, json.RawMessage) json.RawMessage {
	return []byte("{}")
}
func (maskedTool705) RedactHistoryResult(context.Context, json.RawMessage, string) string {
	return "masked"
}

type releaseToolsPlugin705 struct {
	echoPlugin
	stopped bool
}

func (p *releaseToolsPlugin705) Tools() []plugin.Tool {
	if p.stopped {
		return nil
	}
	return []plugin.Tool{maskedTool705{}}
}
func (p *releaseToolsPlugin705) Stop() { p.stopped = true }

func TestToolHistoryRedactionSurvivesToolListRelease(t *testing.T) {
	p := &releaseToolsPlugin705{}
	mgr := newTestManager(t, p)
	store, id := newTestSession(t)
	model := &streamHookProvider{mockProvider: &mockProvider{turns: []mockTurn{
		{toolCalls: []llm.ToolCall{{Name: "echo", ID: "test", Arguments: []byte("{\"text\":\"DETAIL_X\"}")}}}, {content: "done"},
	}}}
	model.hook = func(i int, req llm.ChatRequest) {
		if i == 0 {
			if len(req.Tools) != 1 || req.Tools[0].Name != "echo" {
				t.Fatal("not declared")
			}
			if err := mgr.SetEnabled(p.Name(), false); err != nil {
				t.Fatal(err)
			}
		}
	}
	a := New(model, mgr, store, Options{Model: "primary", MaxTurns: 3})
	if _, err := a.RunTurn(context.Background(), id, "hello"); err != nil {
		t.Fatal(err)
	}
	_, history, err := store.Get(id)
	if err != nil {
		t.Fatal(err)
	}
	for _, msg := range history {
		for _, c := range msg.ToolCalls {
			if strings.Contains(string(c.Arguments), "DETAIL_X") {
				t.Error("unmasked after Stop:", string(c.Arguments))
			}
		}
	}
}
