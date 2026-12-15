package plugin

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

// rollbackPlugin806 在配置重载时先产出重名工具再按模式回滚，用于验证回滚的停止与失败处理。
type rollbackPlugin806 struct {
	fakePlugin
	phase  string
	mode   string
	events []string
	seen   int
}

func (p *rollbackPlugin806) ConfigFields() []ConfigField {
	return []ConfigField{{Key: "n", Label: "n", Type: FieldInt, Default: 1}}
}

func (p *rollbackPlugin806) Init(ic InitContext, cfg map[string]any) error {
	n := CfgInt(cfg, "n", 1)
	if n == 2 {
		p.events = append(p.events, "start-conflict")
		p.phase = "shared"
		return nil
	}
	if ic.Reload {
		p.events = append(p.events, "restore")
		if p.mode == "restore_error" {
			return errors.New("old endpoint unavailable")
		}
		if p.mode == "restore_duplicate" {
			p.phase = "shared"
			return nil
		}
	} else {
		p.events = append(p.events, "first")
	}
	p.phase = "own"
	return nil
}

func (p *rollbackPlugin806) Stop() {
	p.events = append(p.events, "stop-"+p.phase)
	p.phase = ""
}

func (p *rollbackPlugin806) Tools() []Tool {
	if p.phase == "" {
		return nil
	}
	return []Tool{fakeTool{p.phase}}
}

func (p *rollbackPlugin806) OnTurnEnd(context.Context, TurnEndEvent) { p.seen++ }

func TestSetConfigRollbackStopsConflictAndDisablesOnRestoreFailure(t *testing.T) {
	for _, mode := range []string{"restore_ok", "restore_error", "restore_duplicate"} {
		t.Run(mode, func(t *testing.T) {
			m := NewManager(InitContext{}, "")
			p := &rollbackPlugin806{fakePlugin: fakePlugin{name: "changer"}, mode: mode}
			for _, s := range []Plugin{p, &fakePlugin{name: "other", tools: []Tool{fakeTool{"shared"}}}} {
				if err := m.Register(s, PluginConfig{Enabled: true}); err != nil {
					t.Fatal(err)
				}
			}
			ctx := m.WithTurnScope(context.Background())
			if err := m.SetConfig(p.Name(), map[string]any{"n": 2}); err == nil {
				t.Fatal("no conflict")
			}
			st := m.List()[0]
			if mode == "restore_ok" {
				if !st.Enabled || !st.Inited {
					t.Errorf("restored plugin should stay active: %+v", st)
				}
				if len(p.events) < 5 || p.events[3] != "stop-shared" {
					t.Errorf("missing Stop before rollback: %v", p.events)
				}
			} else if st.Enabled || st.Inited || st.InitError == "" {
				t.Errorf("failed rollback should disable plugin with diagnostics: %+v", st)
			}
			shared := 0
			for _, tool := range m.EnabledTools() {
				if tool.Name() == "shared" {
					shared++
				}
			}
			if shared != 1 {
				t.Errorf("%d active tools named shared, want 1", shared)
			}
			m.NotifyTurnEnd(ctx, TurnEndEvent{})
			if p.seen != 0 {
				t.Error("old turn notified rebuilt plugin")
			}
		})
	}
}

type namePanicTool806 struct{ fakeTool }

func (namePanicTool806) Name() string { panic("cannot read metadata") }

type namePanicPlugin806 struct{ fakePlugin }

func (p *namePanicPlugin806) Tools() []Tool {
	if !p.inited {
		return nil
	}
	return []Tool{namePanicTool806{}}
}

func TestToolNamePanicFailsInitWithoutLeakingLock(t *testing.T) {
	m := NewManager(InitContext{}, "")
	p := &namePanicPlugin806{fakePlugin{name: "dynamic"}}
	if err := m.Register(p, PluginConfig{}); err != nil {
		t.Fatal(err)
	}
	func() {
		defer func() {
			if r := recover(); r != nil {
				t.Fatal("uncaught panic:", r)
			}
		}()
		err := m.SetEnabled("dynamic", true)
		if err == nil || !strings.Contains(err.Error(), "初始化失败") {
			t.Errorf("SetEnabled error = %v, want init error", err)
		}
	}()
	if !m.mu.TryRLock() {
		t.Fatal("manager lock leaked")
	}
	m.mu.RUnlock()
	st := m.List()[0]
	if st.Enabled || st.Inited || st.InitError == "" {
		t.Errorf("panic plugin should stay disabled with diagnostics: %+v", st)
	}
}

// rollbackBarrier906 在冲突实例的 Stop 中途停住，用于制造回滚期间的操作窗口。
type rollbackBarrier906 struct {
	*rollbackPlugin806
	started chan struct{}
	resume  chan struct{}
}

func (p *rollbackBarrier906) Stop() {
	if p.phase == "shared" && p.started != nil {
		c := p.started
		p.started = nil
		close(c)
		select {
		case <-p.resume:
		case <-time.After(3 * time.Second):
			panic("timeout")
		}
	}
	p.rollbackPlugin806.Stop()
}

func TestSetConfigRollbackWindowIsolation(t *testing.T) {
	for _, mode := range []string{"other_save", "disable_self"} {
		t.Run(mode, func(t *testing.T) {
			state := t.TempDir() + "/plugins.state.json"
			m := NewManager(InitContext{}, state)
			start := make(chan struct{})
			p := &rollbackBarrier906{
				rollbackPlugin806: &rollbackPlugin806{fakePlugin: fakePlugin{name: "changer"}, mode: "restore_ok"},
				started:           start,
				resume:            make(chan struct{}),
			}
			for _, s := range []Plugin{p, &fakePlugin{name: "other", tools: []Tool{fakeTool{"shared"}}}, &fakePlugin{name: "unrelated"}} {
				if err := m.Register(s, PluginConfig{Enabled: true}); err != nil {
					t.Fatal(err)
				}
			}
			ctx := m.WithTurnScope(context.Background())
			done := make(chan error, 1)
			go func() { done <- m.SetConfig("changer", map[string]any{"n": 2}) }()
			select {
			case err := <-done:
				if err == nil {
					t.Fatal("expected conflict")
				}
				return
			case <-start:
			case <-time.After(3 * time.Second):
				t.Fatal("timeout")
			}
			if mode == "other_save" {
				shared := 0
				for _, tool := range m.EnabledTools() {
					if tool.Name() == "shared" {
						shared++
					}
				}
				if shared != 1 {
					t.Errorf("visible tools named shared during rollback = %d, want 1", shared)
				}
				m.NotifyTurnEnd(ctx, TurnEndEvent{})
				if p.seen != 0 {
					t.Error("rejected instance received old turn")
				}
				if err := m.SetEnabled("unrelated", false); err != nil {
					t.Error(err)
				}
			} else if err := m.SetEnabled("changer", false); err != nil {
				t.Error(err)
			}
			close(p.resume)
			if err := <-done; err == nil {
				t.Fatal("expected conflict")
			}
			st := statusOf(m, "changer")
			if n := CfgInt(m.loadState()["changer"].Config, "n", 1); n != 1 {
				t.Errorf("rejected config persisted: n=%d", n)
			}
			if mode == "disable_self" && (p.phase != "" || st.Enabled || st.Inited) {
				t.Errorf("disabled plugin restarted: phase=%q enabled=%v inited=%v", p.phase, st.Enabled, st.Inited)
			}
		})
	}
}

func TestSetConfigRollbackFailureDisablesDependents(t *testing.T) {
	m := NewManager(InitContext{}, "")
	p := &rollbackPlugin806{fakePlugin: fakePlugin{name: "changer"}, mode: "restore_error"}
	mid := &stoppableDep{name: "mid", requires: []string{"changer"}}
	top := &stoppableDep{name: "top", requires: []string{"mid"}}
	for _, s := range []Plugin{p, &fakePlugin{name: "other", tools: []Tool{fakeTool{"shared"}}}, mid, top} {
		if err := m.Register(s, PluginConfig{Enabled: true}); err != nil {
			t.Fatal(err)
		}
	}
	m.Resolve()
	if err := m.SetConfig("changer", map[string]any{"n": 2}); err == nil {
		t.Fatal("expected error")
	}
	if statusOf(m, "changer").Enabled {
		t.Fatal("base plugin should be disabled")
	}
	for _, d := range []*stoppableDep{mid, top} {
		st := statusOf(m, d.name)
		if st.Enabled || st.Inited || d.stops != 1 {
			t.Errorf("%s still running without dependency: enabled=%v inited=%v stops=%d", d.name, st.Enabled, st.Inited, d.stops)
		}
		if !st.Wanted {
			t.Errorf("%s lost user enable intent", d.name)
		}
	}
}
