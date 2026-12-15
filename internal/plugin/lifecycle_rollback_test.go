package plugin

import (
	"context"
	"errors"
	"os"
	"path/filepath"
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

// depReloadGate 是可配置、可停止且声明依赖的测试插件，Stop 中途可阻塞以制造重载窗口。
type depReloadGate struct {
	fakePlugin
	requires    []string
	stopStarted chan struct{}
	stopResume  chan struct{}
	stops       int
}

func (p *depReloadGate) ConfigFields() []ConfigField {
	return []ConfigField{{Key: "n", Label: "n", Type: FieldInt, Default: 1}}
}

func (p *depReloadGate) Requires() []string { return p.requires }

func (p *depReloadGate) Init(InitContext, map[string]any) error {
	p.inited = true
	return nil
}

func (p *depReloadGate) Stop() {
	p.stops++
	if p.stopStarted != nil {
		c := p.stopStarted
		p.stopStarted = nil
		close(c)
		<-p.stopResume
	}
}

func TestSetConfigReloadGuardsDependencies(t *testing.T) {
	t.Run("disable_dependency_blocked", func(t *testing.T) {
		m := NewManager(InitContext{}, "")
		base := &fakePlugin{name: "base"}
		started, resume := make(chan struct{}), make(chan struct{})
		child := &depReloadGate{
			fakePlugin:  fakePlugin{name: "child"},
			requires:    []string{"base"},
			stopStarted: started,
			stopResume:  resume,
		}
		for _, p := range []Plugin{base, child} {
			if err := m.Register(p, PluginConfig{Enabled: true}); err != nil {
				t.Fatal(err)
			}
		}
		done := make(chan error, 1)
		go func() { done <- m.SetConfig("child", map[string]any{"n": 2}) }()
		select {
		case <-started:
		case <-time.After(3 * time.Second):
			t.Fatal("timeout waiting for child Stop")
		}
		if err := m.SetEnabled("base", false); err == nil {
			t.Error("suspended dependent should block disabling its dependency")
		}
		if st := statusOf(m, "base"); !st.Enabled {
			t.Error("base should stay enabled")
		}
		close(resume)
		if err := <-done; err != nil {
			t.Fatalf("child reload failed: %v", err)
		}
		if st := statusOf(m, "child"); !st.Enabled || !st.Inited {
			t.Errorf("child should be active after reload: %+v", st)
		}
	})

	t.Run("recheck_before_reinit", func(t *testing.T) {
		m := NewManager(InitContext{}, "")
		base := &fakePlugin{name: "base"}
		started, resume := make(chan struct{}), make(chan struct{})
		child := &depReloadGate{
			fakePlugin:  fakePlugin{name: "child"},
			requires:    []string{"base"},
			stopStarted: started,
			stopResume:  resume,
		}
		for _, p := range []Plugin{base, child} {
			if err := m.Register(p, PluginConfig{Enabled: true}); err != nil {
				t.Fatal(err)
			}
		}
		done := make(chan error, 1)
		go func() { done <- m.SetConfig("child", map[string]any{"n": 2}) }()
		select {
		case <-started:
		case <-time.After(3 * time.Second):
			t.Fatal("timeout waiting for child Stop")
		}
		// 模拟依赖在 Stop 窗口里失效：重载必须在重新初始化前复核并拒绝启动。
		m.mu.Lock()
		m.entries["base"].enabled = false
		m.mu.Unlock()
		close(resume)
		if err := <-done; err == nil {
			t.Fatal("reload should fail when dependency became unmet")
		}
		st := statusOf(m, "child")
		if st.Enabled || st.Inited || st.InitError == "" {
			t.Errorf("child should be disabled with diagnostics: %+v", st)
		}
		if child.stops != 1 {
			t.Errorf("child stops = %d, want 1", child.stops)
		}
		if err := m.SetEnabled("base", true); err != nil {
			t.Fatalf("re-enable base: %v", err)
		}
		if err := m.SetEnabled("child", true); err != nil {
			t.Fatalf("child remained suspended or failed to enable: %v", err)
		}
		if st := statusOf(m, "child"); !st.Enabled || !st.Inited {
			t.Errorf("child should recover after dependency restored: %+v", st)
		}
	})
}

func TestSetConfigFailureCascadeStaysOnDependentChain(t *testing.T) {
	m := NewManager(InitContext{}, "")
	started, resume := make(chan struct{}), make(chan struct{})
	base := &depReloadGate{
		fakePlugin:  fakePlugin{name: "base"},
		stopStarted: started,
		stopResume:  resume,
	}
	child := &stoppableDep{name: "child", requires: []string{"base"}}
	failer := &rollbackPlugin806{fakePlugin: fakePlugin{name: "failer"}, mode: "restore_error"}
	other := &fakePlugin{name: "other", tools: []Tool{fakeTool{"shared"}}}
	for _, p := range []Plugin{base, child, failer, other} {
		if err := m.Register(p, PluginConfig{Enabled: true}); err != nil {
			t.Fatal(err)
		}
	}
	baseDone := make(chan error, 1)
	go func() { baseDone <- m.SetConfig("base", map[string]any{"n": 2}) }()
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("timeout waiting for base Stop")
	}
	if err := m.SetConfig("failer", map[string]any{"n": 2}); err == nil {
		t.Fatal("expected failer rollback failure")
	}
	if st := statusOf(m, "child"); !st.Enabled || !st.Inited {
		t.Errorf("unrelated dependent of reloading base was disabled: %+v", st)
	}
	if child.stops != 0 {
		t.Errorf("child stopped %d times, want 0", child.stops)
	}
	close(resume)
	if err := <-baseDone; err != nil {
		t.Fatalf("base reload failed: %v", err)
	}
	if st := statusOf(m, "base"); !st.Enabled || !st.Inited {
		t.Errorf("base should be restored: %+v", st)
	}
	if st := statusOf(m, "child"); !st.Enabled || !st.Inited || child.stops != 0 {
		t.Errorf("child should keep running after base recovery: %+v stops=%d", st, child.stops)
	}
}

// gatedDependent 在 Stop 时阻塞，用于验证待停止依赖方的生命周期保护。
type gatedDependent struct {
	*stoppableDep
	stopStarted chan struct{}
	stopResume  chan struct{}
}

func (p *gatedDependent) Stop() {
	if p.stopStarted != nil {
		c := p.stopStarted
		p.stopStarted = nil
		close(c)
		<-p.stopResume
	}
	p.stoppableDep.Stop()
}

func TestPendingDependentStopBlocksReenable(t *testing.T) {
	m := NewManager(InitContext{}, "")
	started, resume := make(chan struct{}), make(chan struct{})
	failer := &rollbackPlugin806{fakePlugin: fakePlugin{name: "failer"}, mode: "restore_error"}
	other := &fakePlugin{name: "other", tools: []Tool{fakeTool{"shared"}}}
	mid := &gatedDependent{
		stoppableDep: &stoppableDep{name: "mid", requires: []string{"failer"}},
		stopStarted:  started,
		stopResume:   resume,
	}
	top := &stoppableDep{name: "top", requires: []string{"mid"}}
	for _, p := range []Plugin{failer, other, mid, top} {
		if err := m.Register(p, PluginConfig{Enabled: true}); err != nil {
			t.Fatal(err)
		}
	}
	done := make(chan error, 1)
	go func() { done <- m.SetConfig("failer", map[string]any{"n": 2}) }()
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("timeout waiting for mid Stop")
	}
	// 后一个依赖方已在待停止名单里：重新启用必须被拒绝，不能被旧名单里的 Stop 停掉新实例。
	if err := m.SetEnabled("top", true); err == nil {
		t.Error("pending stop dependent should reject re-enable")
	} else if !strings.Contains(err.Error(), "正在重载配置") {
		t.Logf("re-enable rejected with: %v", err)
	}
	if st := statusOf(m, "top"); st.Enabled || st.Inited {
		t.Errorf("top should stay disabled while its Stop is pending: %+v", st)
	}
	close(resume)
	if err := <-done; err == nil {
		t.Fatal("expected failer rollback failure")
	}
	for _, name := range []string{"mid", "top"} {
		st := statusOf(m, name)
		if st.Enabled || st.Inited || !st.Wanted {
			t.Errorf("%s should be disabled with intent kept: %+v", name, st)
		}
	}
	if mid.stops != 1 || top.stops != 1 {
		t.Errorf("stops = mid:%d top:%d, want 1 each", mid.stops, top.stops)
	}
	if top.inits != 1 {
		t.Errorf("top inits = %d, want 1 (no restart after pending stop)", top.inits)
	}
}

// panicReloadPlugin 在指定序号的 Stop 中 panic，用于验证停止异常后的状态清理与诊断。
type panicReloadPlugin struct {
	fakePlugin
	mode      string
	panicAt   int
	stopCalls int
	phase     string
}

func (p *panicReloadPlugin) ConfigFields() []ConfigField {
	return []ConfigField{{Key: "n", Label: "n", Type: FieldInt, Default: 1}}
}

func (p *panicReloadPlugin) Init(ic InitContext, cfg map[string]any) error {
	n := CfgInt(cfg, "n", 1)
	if n == 2 {
		switch p.mode {
		case "conflict":
			p.phase = "shared"
			return nil
		case "restore_stop":
			return errors.New("new config invalid")
		default:
			p.phase = "own"
			return nil
		}
	}
	if ic.Reload && p.mode == "restore_stop" {
		p.phase = "shared"
		return nil
	}
	p.phase = "own"
	return nil
}

func (p *panicReloadPlugin) Tools() []Tool {
	if p.phase == "" {
		return nil
	}
	return []Tool{fakeTool{p.phase}}
}

func (p *panicReloadPlugin) Stop() {
	p.stopCalls++
	if p.stopCalls == p.panicAt {
		panic("stop exploded")
	}
	p.phase = ""
}

func TestSetConfigStopPanicClearsSuspendedAndRecordsDiagnostics(t *testing.T) {
	cases := []struct {
		name    string
		mode    string
		panicAt int
		wantErr string
	}{
		{name: "initial_stop", panicAt: 1, wantErr: "Stop"},
		{name: "conflict_stop", mode: "conflict", panicAt: 2, wantErr: "停止新配置实例失败"},
		{name: "restore_stop", mode: "restore_stop", panicAt: 2, wantErr: "停止恢复实例失败"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			statePath := filepath.Join(dir, "plugins.state.json")
			m := NewManager(InitContext{}, statePath)
			p := &panicReloadPlugin{
				fakePlugin: fakePlugin{name: "changer"},
				mode:       tc.mode,
				panicAt:    tc.panicAt,
			}
			plugins := []Plugin{p}
			if tc.mode != "" {
				plugins = append(plugins, &fakePlugin{name: "other", tools: []Tool{fakeTool{"shared"}}})
			}
			for _, pl := range plugins {
				if err := m.Register(pl, PluginConfig{Enabled: true}); err != nil {
					t.Fatal(err)
				}
			}
			if err := m.SetConfig("changer", map[string]any{"n": 2}); err == nil {
				t.Fatal("expected config failure")
			}
			st := statusOf(m, "changer")
			if st.Enabled || st.Inited || st.InitError == "" {
				t.Errorf("plugin should be disabled with diagnostics: %+v", st)
			}
			if !strings.Contains(st.InitError, tc.wantErr) || !strings.Contains(st.InitError, "Stop") {
				t.Errorf("initError = %q, want %q and Stop", st.InitError, tc.wantErr)
			}
			raw, err := os.ReadFile(filepath.Join(dir, "plugins.diagnostics.json"))
			if err != nil || !strings.Contains(string(raw), "stop exploded") {
				t.Errorf("diagnostics file missing stop panic: %v %s", err, raw)
			}
			// 暂停状态必须已清理：重新启用不再返回“正在重载配置”。
			if err := m.SetEnabled("changer", true); err != nil {
				t.Fatalf("plugin stuck suspended after Stop panic: %v", err)
			}
			if st := statusOf(m, "changer"); !st.Enabled || !st.Inited {
				t.Errorf("plugin should be re-enable after Stop panic cleanup: %+v", st)
			}
		})
	}
}

func TestConcurrentReloadOfDependentPlugins(t *testing.T) {
	wait := func(t *testing.T, ch <-chan struct{}, what string) {
		t.Helper()
		select {
		case <-ch:
		case <-time.After(3 * time.Second):
			t.Fatalf("timeout waiting for %s", what)
		}
	}
	assertBothActive := func(t *testing.T, m *Manager, names ...string) {
		t.Helper()
		for _, name := range names {
			st := statusOf(m, name)
			if !st.Enabled || !st.Inited || len(st.Unmet) != 0 {
				t.Errorf("%s should stay active with dependencies satisfied: %+v", name, st)
			}
		}
	}

	t.Run("dependency_reload_first", func(t *testing.T) {
		m := NewManager(InitContext{}, "")
		started, resume := make(chan struct{}), make(chan struct{})
		memory := &depReloadGate{
			fakePlugin:  fakePlugin{name: "memory"},
			stopStarted: started,
			stopResume:  resume,
		}
		growth := &depReloadGate{
			fakePlugin: fakePlugin{name: "growth"},
			requires:   []string{"memory"},
		}
		for _, p := range []Plugin{memory, growth} {
			if err := m.Register(p, PluginConfig{Enabled: true}); err != nil {
				t.Fatal(err)
			}
		}
		memDone := make(chan error, 1)
		go func() { memDone <- m.SetConfig("memory", map[string]any{"n": 2}) }()
		wait(t, started, "memory Stop")
		if err := m.SetConfig("growth", map[string]any{"n": 2}); err != nil {
			t.Fatalf("growth reload should tolerate temporarily paused dependency: %v", err)
		}
		close(resume)
		if err := <-memDone; err != nil {
			t.Fatalf("memory reload failed: %v", err)
		}
		assertBothActive(t, m, "memory", "growth")
	})

	t.Run("dependent_reload_first", func(t *testing.T) {
		m := NewManager(InitContext{}, "")
		started, resume := make(chan struct{}), make(chan struct{})
		memory := &depReloadGate{fakePlugin: fakePlugin{name: "memory"}}
		growth := &depReloadGate{
			fakePlugin:  fakePlugin{name: "growth"},
			requires:    []string{"memory"},
			stopStarted: started,
			stopResume:  resume,
		}
		for _, p := range []Plugin{memory, growth} {
			if err := m.Register(p, PluginConfig{Enabled: true}); err != nil {
				t.Fatal(err)
			}
		}
		growthDone := make(chan error, 1)
		go func() { growthDone <- m.SetConfig("growth", map[string]any{"n": 2}) }()
		wait(t, started, "growth Stop")
		memDone := make(chan error, 1)
		go func() { memDone <- m.SetConfig("memory", map[string]any{"n": 2}) }()
		if err := <-memDone; err != nil {
			t.Fatalf("memory reload failed: %v", err)
		}
		close(resume)
		if err := <-growthDone; err != nil {
			t.Fatalf("growth reload failed after dependency restored: %v", err)
		}
		assertBothActive(t, m, "memory", "growth")
	})

	t.Run("dependency_rollback_window", func(t *testing.T) {
		m := NewManager(InitContext{}, "")
		started, resume := make(chan struct{}), make(chan struct{})
		memory := &rollbackBarrier906{
			rollbackPlugin806: &rollbackPlugin806{fakePlugin: fakePlugin{name: "memory"}, mode: "restore_ok"},
			started:           started,
			resume:            resume,
		}
		growth := &depReloadGate{
			fakePlugin: fakePlugin{name: "growth"},
			requires:   []string{"memory"},
		}
		other := &fakePlugin{name: "other", tools: []Tool{fakeTool{"shared"}}}
		for _, p := range []Plugin{memory, growth, other} {
			if err := m.Register(p, PluginConfig{Enabled: true}); err != nil {
				t.Fatal(err)
			}
		}
		memDone := make(chan error, 1)
		go func() { memDone <- m.SetConfig("memory", map[string]any{"n": 2}) }()
		wait(t, started, "memory rollback Stop")
		if err := m.SetConfig("growth", map[string]any{"n": 2}); err != nil {
			t.Fatalf("growth reload should tolerate dependency in rollback window: %v", err)
		}
		close(resume)
		if err := <-memDone; err == nil {
			t.Fatal("memory config conflict should still fail")
		}
		assertBothActive(t, m, "memory", "growth")
	})

	t.Run("dependent_reload_during_dependency_rollback", func(t *testing.T) {
		m := NewManager(InitContext{}, "")
		memStarted, memResume := make(chan struct{}), make(chan struct{})
		growthStarted, growthResume := make(chan struct{}), make(chan struct{})
		memory := &rollbackBarrier906{
			rollbackPlugin806: &rollbackPlugin806{fakePlugin: fakePlugin{name: "memory"}, mode: "restore_ok"},
			started:           memStarted,
			resume:            memResume,
		}
		growth := &depReloadGate{
			fakePlugin:  fakePlugin{name: "growth"},
			requires:    []string{"memory"},
			stopStarted: growthStarted,
			stopResume:  growthResume,
		}
		other := &fakePlugin{name: "other", tools: []Tool{fakeTool{"shared"}}}
		for _, p := range []Plugin{memory, growth, other} {
			if err := m.Register(p, PluginConfig{Enabled: true}); err != nil {
				t.Fatal(err)
			}
		}
		growthDone := make(chan error, 1)
		go func() { growthDone <- m.SetConfig("growth", map[string]any{"n": 2}) }()
		wait(t, growthStarted, "growth Stop")
		memDone := make(chan error, 1)
		go func() { memDone <- m.SetConfig("memory", map[string]any{"n": 2}) }()
		wait(t, memStarted, "memory rollback Stop")
		close(growthResume)
		if err := <-growthDone; err != nil {
			t.Fatalf("growth reload should tolerate dependency in rollback window: %v", err)
		}
		close(memResume)
		if err := <-memDone; err == nil {
			t.Fatal("memory config conflict should still fail")
		}
		assertBothActive(t, m, "memory", "growth")
	})
}

// plainDepConfig 是非 Stoppable、声明依赖且可配置的测试插件：停用后仍保留
// inited=true，用于验证停用状态下的配置保存行为。
type plainDepConfig struct {
	fakePlugin
	requires  []string
	initCalls int
	chance    int
}

func (p *plainDepConfig) ConfigFields() []ConfigField {
	return []ConfigField{{
		Key: "chance", Label: "chance", Type: FieldInt, Default: 50,
		Min: IntPtr(5), Max: IntPtr(100),
	}}
}

func (p *plainDepConfig) Requires() []string { return p.requires }

func (p *plainDepConfig) Init(_ InitContext, cfg map[string]any) error {
	p.initCalls++
	p.chance = CfgInt(cfg, "chance", 50)
	p.inited = true
	return nil
}

func TestSetConfigAllowedOnDisabledNonStoppablePlugin(t *testing.T) {
	t.Run("runtime_disabled", func(t *testing.T) {
		statePath := filepath.Join(t.TempDir(), "plugins.state.json")
		m := NewManager(InitContext{}, statePath)
		people := &fakePlugin{name: "people"}
		life := &plainDepConfig{fakePlugin: fakePlugin{name: "life"}, requires: []string{"people"}}
		for _, p := range []Plugin{people, life} {
			if err := m.Register(p, PluginConfig{Enabled: true}); err != nil {
				t.Fatal(err)
			}
		}
		if life.initCalls != 1 || life.chance != 50 {
			t.Fatalf("init state wrong: calls=%d chance=%d", life.initCalls, life.chance)
		}
		if err := m.SetEnabled("life", false); err != nil {
			t.Fatal(err)
		}
		if st := statusOf(m, "life"); st.Enabled || !st.Inited {
			t.Fatalf("non-stoppable plugin should stay inited when disabled: %+v", st)
		}
		if err := m.SetEnabled("people", false); err != nil {
			t.Fatal(err)
		}
		if err := m.SetConfig("life", map[string]any{"chance": 97}); err != nil {
			t.Fatalf("disabled plugin config save should not require enabled dependency: %v", err)
		}
		if life.chance != 97 || life.initCalls != 2 {
			t.Errorf("new config not applied to plugin: chance=%d calls=%d", life.chance, life.initCalls)
		}
		if got := CfgInt(m.loadState()["life"].Config, "chance", 50); got != 97 {
			t.Errorf("saved chance = %d, want 97", got)
		}
		if err := m.SetEnabled("people", true); err != nil {
			t.Fatal(err)
		}
		if err := m.SetEnabled("life", true); err != nil {
			t.Fatal(err)
		}
		if st := statusOf(m, "life"); !st.Enabled || !st.Inited {
			t.Errorf("life should be active after re-enable: %+v", st)
		}
		if life.chance != 97 {
			t.Errorf("re-enabled plugin chance = %d, want 97", life.chance)
		}
	})

	t.Run("startup_disabled", func(t *testing.T) {
		statePath := filepath.Join(t.TempDir(), "plugins.state.json")
		m := NewManager(InitContext{}, statePath)
		people := &fakePlugin{name: "people"}
		life := &plainDepConfig{fakePlugin: fakePlugin{name: "life"}, requires: []string{"people"}}
		for _, p := range []Plugin{people, life} {
			if err := m.Register(p, PluginConfig{Enabled: false}); err != nil {
				t.Fatal(err)
			}
		}
		if err := m.SetConfig("life", map[string]any{"chance": 97}); err != nil {
			t.Fatalf("disabled startup plugin config save failed: %v", err)
		}
		if life.initCalls != 0 {
			t.Errorf("config save on uninitialized plugin called Init %d times", life.initCalls)
		}
		if got := CfgInt(m.loadState()["life"].Config, "chance", 50); got != 97 {
			t.Errorf("saved chance = %d, want 97", got)
		}
		if err := m.SetEnabled("people", true); err != nil {
			t.Fatal(err)
		}
		if err := m.SetEnabled("life", true); err != nil {
			t.Fatal(err)
		}
		if life.chance != 97 || life.initCalls != 1 {
			t.Errorf("re-enabled plugin did not apply latest config: chance=%d calls=%d", life.chance, life.initCalls)
		}
	})
}
