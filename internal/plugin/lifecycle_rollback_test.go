package plugin

import (
	"context"
	"errors"
	"strings"
	"testing"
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
