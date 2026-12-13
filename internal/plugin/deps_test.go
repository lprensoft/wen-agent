package plugin

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// depPlugin 声明依赖与冲突，用于验证依赖机制。
type depPlugin struct {
	fakePlugin
	requires  []string
	conflicts []string
	// order 非 nil 时记下 Init 的先后，用来验证依赖先于依赖方初始化。
	order *[]string
}

func (p *depPlugin) Requires() []string  { return p.requires }
func (p *depPlugin) Conflicts() []string { return p.conflicts }

func (p *depPlugin) Init(ictx InitContext, cfg map[string]any) error {
	if p.order != nil {
		*p.order = append(*p.order, p.name)
	}
	return p.fakePlugin.Init(ictx, cfg)
}

func newDep(name string, requires ...string) *depPlugin {
	return &depPlugin{fakePlugin: fakePlugin{name: name}, requires: requires}
}

func statusOf(m *Manager, name string) Status {
	for _, st := range m.List() {
		if st.Name == name {
			return st
		}
	}
	return Status{}
}

func TestEnableBlockedByUnmetDependency(t *testing.T) {
	m := NewManager(InitContext{}, "")
	m.Register(&fakePlugin{name: "base"}, PluginConfig{Enabled: false})
	m.Register(newDep("top", "base"), PluginConfig{Enabled: false})

	err := m.SetEnabled("top", true)
	if err == nil {
		t.Fatal("依赖未启用时应拒绝启用")
	}
	if !strings.Contains(err.Error(), "base") {
		t.Errorf("错误文案应指明缺哪个依赖: %v", err)
	}
	if st := statusOf(m, "top"); st.Enabled || !slices.Equal(st.Unmet, []string{"base"}) {
		t.Errorf("top 状态不对: enabled=%v unmet=%v", st.Enabled, st.Unmet)
	}

	if err := m.SetEnabled("base", true); err != nil {
		t.Fatal(err)
	}
	if err := m.SetEnabled("top", true); err != nil {
		t.Fatalf("依赖满足后应可启用: %v", err)
	}
	if st := statusOf(m, "top"); len(st.Unmet) != 0 || !slices.Equal(st.Requires, []string{"base"}) {
		t.Errorf("top 状态不对: %+v", st)
	}
}

func TestEnableBlockedByMissingDependency(t *testing.T) {
	m := NewManager(InitContext{}, "")
	m.Register(newDep("top", "never_registered"), PluginConfig{Enabled: false})
	if err := m.SetEnabled("top", true); err == nil {
		t.Fatal("依赖未注册时也应拒绝启用")
	}
}

func TestEnableCheckedBeforeInit(t *testing.T) {
	m := NewManager(InitContext{}, "")
	m.Register(&fakePlugin{name: "base"}, PluginConfig{Enabled: false})
	top := newDep("top", "base")
	m.Register(top, PluginConfig{Enabled: false})

	_ = m.SetEnabled("top", true)
	if top.inited {
		t.Error("依赖不满足时不应调用 Init（不能产生副作用）")
	}
}

// 依赖只是「开着」但还没 Init（它自己被更下一层依赖卡住）时，不能抢先初始化依赖方。
func TestEnableRejectedWhileDependencyNotInited(t *testing.T) {
	m := NewManager(InitContext{}, "")
	base := newDep("base", "never_registered")
	if err := m.Register(base, PluginConfig{Enabled: true}); err != nil {
		t.Fatal(err)
	}
	if base.inited {
		t.Fatal("依赖未注册时 base 不该 Init")
	}
	top := newDep("top", "base")
	if err := m.Register(top, PluginConfig{Enabled: false}); err != nil {
		t.Fatal(err)
	}

	if err := m.SetEnabled("top", true); err == nil {
		t.Fatal("依赖尚未就绪时应拒绝启用")
	}
	if top.inited {
		t.Error("被拒绝的启用不该调用 Init")
	}
}

func TestDisableRejectedWhileDepended(t *testing.T) {
	m := NewManager(InitContext{}, "")
	m.Register(&fakePlugin{name: "base"}, PluginConfig{Enabled: true})
	m.Register(newDep("top", "base"), PluginConfig{Enabled: true})

	err := m.SetEnabled("base", false)
	if err == nil {
		t.Fatal("被依赖的插件不应能直接禁用")
	}
	if !strings.Contains(err.Error(), "top") {
		t.Errorf("错误文案应指明该先关谁: %v", err)
	}
	if !statusOf(m, "base").Enabled {
		t.Error("被拒绝的禁用不应改动状态")
	}

	// 自上而下关就没问题
	if err := m.SetEnabled("top", false); err != nil {
		t.Fatal(err)
	}
	if err := m.SetEnabled("base", false); err != nil {
		t.Fatalf("依赖方已关闭后应可禁用: %v", err)
	}
}

func TestResolveIndependentOfRegistrationOrder(t *testing.T) {
	// 依赖方先注册：register 阶段无法校验，必须靠 Resolve 收尾
	m := NewManager(InitContext{}, "")
	m.Register(newDep("top", "base"), PluginConfig{Enabled: true})
	m.Register(&fakePlugin{name: "base"}, PluginConfig{Enabled: false})

	if !statusOf(m, "top").Enabled {
		t.Fatal("Resolve 之前 top 应仍是配置里的启用状态")
	}
	m.Resolve()
	if statusOf(m, "top").Enabled {
		t.Error("Resolve 应关掉依赖未满足的插件")
	}
	if initedOf(m, "top") {
		t.Error("依赖未满足的插件不该在 Resolve 里被 Init（不能产生副作用）")
	}
}

// initedOf 读一个插件的初始化标记；测试用它验证「还没轮到 Init」。
func initedOf(m *Manager, name string) bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	e, ok := m.entries[name]
	return ok && e.inited
}

// 依赖方先注册时不能在 Register 里 Init：依赖还没轮到，Init 会产生副作用。
func TestRegisterDefersInitUntilDependenciesReady(t *testing.T) {
	m := NewManager(InitContext{}, "")
	top := newDep("top", "base")
	if err := m.Register(top, PluginConfig{Enabled: true}); err != nil {
		t.Fatal(err)
	}
	if top.inited {
		t.Error("依赖未注册时不应 Init")
	}

	base := &fakePlugin{name: "base"}
	if err := m.Register(base, PluginConfig{Enabled: true}); err != nil {
		t.Fatal(err)
	}
	if !base.inited {
		t.Error("没有依赖的插件注册后应已 Init")
	}
	if top.inited {
		t.Error("Resolve 之前依赖方仍不应 Init")
	}

	m.Resolve()
	if !top.inited {
		t.Error("依赖就绪后 Resolve 应补上 Init")
	}
	if st := statusOf(m, "top"); !st.Enabled {
		t.Error("依赖满足的插件 Resolve 后应保持启用")
	}
}

// 注册顺序与依赖顺序相反时，Resolve 仍要按依赖先后 Init。
func TestResolveInitializesDependenciesFirst(t *testing.T) {
	var order []string
	m := NewManager(InitContext{}, "")
	top := newDep("top", "mid")
	top.order = &order
	mid := newDep("mid", "base")
	mid.order = &order
	base := newDep("base")
	base.order = &order

	// 故意反着注册：依赖链是 top → mid → base。
	for _, p := range []*depPlugin{top, mid, base} {
		if err := m.Register(p, PluginConfig{Enabled: true}); err != nil {
			t.Fatal(err)
		}
	}
	m.Resolve()

	if !slices.Equal(order, []string{"base", "mid", "top"}) {
		t.Errorf("Init 顺序 = %v，期望 base → mid → top", order)
	}
	for _, p := range []*depPlugin{top, mid, base} {
		if !p.inited {
			t.Errorf("%s 没有初始化", p.name)
		}
	}
}

// 依赖在 Resolve 之前失效时，已经初始化过的插件要真的 Stop，不能只翻开关。
func TestResolveStopsForceOffPlugin(t *testing.T) {
	m := NewManager(InitContext{}, "")
	base := &fakePlugin{name: "base"}
	top := &stoppableDep{name: "top", requires: []string{"base"}}
	if err := m.Register(base, PluginConfig{Enabled: true}); err != nil {
		t.Fatal(err)
	}
	if err := m.Register(top, PluginConfig{Enabled: true}); err != nil {
		t.Fatal(err)
	}
	if top.inits != 1 {
		t.Fatalf("依赖就绪时应已 Init，inits=%d", top.inits)
	}

	// 模拟依赖在注册完成之前失效（例如它自己的 Init 失败后被停掉）。
	m.mu.Lock()
	m.entries["base"].enabled = false
	m.mu.Unlock()

	m.Resolve()
	if top.stops != 1 {
		t.Errorf("被强制关闭的已初始化插件应 Stop，stops=%d", top.stops)
	}
	if statusOf(m, "top").Enabled {
		t.Error("依赖未满足时应保持禁用")
	}
}

// Stop 的 panic 要被隔离：一个插件出错不能拦住后面的插件停下来。
func TestResolveStopPanicIsolated(t *testing.T) {
	m := NewManager(InitContext{}, "")
	base := &fakePlugin{name: "base"}
	bad := &stoppableDep{name: "bad", requires: []string{"base"}, panicOnStop: true}
	good := &stoppableDep{name: "good", requires: []string{"base"}}
	for _, p := range []Plugin{base, bad, good} {
		if err := m.Register(p, PluginConfig{Enabled: true}); err != nil {
			t.Fatal(err)
		}
	}
	if bad.stops != 0 || good.stops != 0 {
		t.Fatal("此时还没有被强制关闭")
	}

	m.mu.Lock()
	m.entries["base"].enabled = false
	m.mu.Unlock()

	m.Resolve()
	if bad.stops != 1 || good.stops != 1 {
		t.Errorf("两个插件都应被 Stop，stops = bad:%d good:%d", bad.stops, good.stops)
	}
}

// stoppableDep 是同时声明依赖与 Stop 的测试插件。
type stoppableDep struct {
	name        string
	requires    []string
	inits       int
	stops       int
	panicOnStop bool
}

func (p *stoppableDep) Name() string        { return p.name }
func (p *stoppableDep) Description() string { return "测试依赖停止" }
func (p *stoppableDep) Init(InitContext, map[string]any) error {
	p.inits++
	return nil
}
func (p *stoppableDep) SystemPrompt() string { return "" }
func (p *stoppableDep) Tools() []Tool        { return nil }
func (p *stoppableDep) Requires() []string   { return p.requires }
func (p *stoppableDep) Stop() {
	p.stops++
	if p.panicOnStop {
		panic("boom")
	}
}

// 离线模式不初始化，但强制关闭仍要沿依赖链迭代到稳定（依赖方可能排在前面）。
func TestResolveTransitiveInNoInitMode(t *testing.T) {
	m := NewManager(InitContext{}, "", WithoutInit())
	m.Register(newDep("top", "base"), PluginConfig{Enabled: true})
	m.Register(newDep("base", "ghost"), PluginConfig{Enabled: true})

	m.Resolve()
	if statusOf(m, "base").Enabled || statusOf(m, "top").Enabled {
		t.Error("依赖未满足的插件及其依赖方都应被强制关闭")
	}
}

func TestResolveIsTransitive(t *testing.T) {
	m := NewManager(InitContext{}, "")
	m.Register(&fakePlugin{name: "base"}, PluginConfig{Enabled: false})
	m.Register(newDep("mid", "base"), PluginConfig{Enabled: true})
	m.Register(newDep("top", "mid"), PluginConfig{Enabled: true})

	m.Resolve()
	if statusOf(m, "mid").Enabled || statusOf(m, "top").Enabled {
		t.Error("关掉 base 应连带让 mid 与 top 都判定为依赖未满足")
	}
}

func TestResolveKeepsUserIntentPersisted(t *testing.T) {
	statePath := filepath.Join(t.TempDir(), "plugins.state.json")

	// 用户开着 top，但这次启动时 base 是关的
	m1 := NewManager(InitContext{}, statePath)
	m1.Register(&fakePlugin{name: "base"}, PluginConfig{Enabled: false})
	m1.Register(newDep("top", "base"), PluginConfig{Enabled: true})
	m1.Resolve()
	if statusOf(m1, "top").Enabled {
		t.Fatal("依赖未满足时 top 应被强制关闭")
	}
	// 任何后续的开关操作都会全量重写状态文件，此时不能把强制关闭固化成用户意图
	if err := m1.SetEnabled("base", true); err != nil {
		t.Fatal(err)
	}

	raw, err := os.ReadFile(statePath)
	if err != nil {
		t.Fatal(err)
	}
	var state map[string]persistedEntry
	if err := json.Unmarshal(raw, &state); err != nil {
		t.Fatal(err)
	}
	if !state["top"].Enabled {
		t.Error("被强制关闭的插件应按「用户想开」持久化，否则依赖恢复后也回不来")
	}

	// 重启且依赖已满足：top 自动回来
	m2 := NewManager(InitContext{}, statePath)
	m2.Register(&fakePlugin{name: "base"}, PluginConfig{Enabled: true})
	m2.Register(newDep("top", "base"), PluginConfig{Enabled: false})
	m2.Resolve()
	if !statusOf(m2, "top").Enabled {
		t.Error("依赖恢复后 top 应自动回到启用状态")
	}
}

func TestDependencyCycleDetected(t *testing.T) {
	m := NewManager(InitContext{}, "")
	m.Register(newDep("a", "b"), PluginConfig{Enabled: true})
	m.Register(newDep("b", "a"), PluginConfig{Enabled: true})

	// 不能栈溢出，且成环的插件一律判为依赖不满足
	m.Resolve()
	if statusOf(m, "a").Enabled || statusOf(m, "b").Enabled {
		t.Error("成环的插件应保持禁用")
	}
	if err := m.SetEnabled("a", true); err == nil {
		t.Error("成环的插件不应能启用")
	}
}

func TestSelfDependencyDetected(t *testing.T) {
	m := NewManager(InitContext{}, "")
	m.Register(newDep("solo", "solo"), PluginConfig{Enabled: true})
	m.Resolve()
	if statusOf(m, "solo").Enabled {
		t.Error("自依赖等同成环，应保持禁用")
	}
}

func TestConflictsReportedSymmetrically(t *testing.T) {
	m := NewManager(InitContext{}, "")
	m.Register(&fakePlugin{name: "shell"}, PluginConfig{Enabled: true})
	isolator := &depPlugin{fakePlugin: fakePlugin{name: "isolator"}, conflicts: []string{"shell"}}
	m.Register(isolator, PluginConfig{Enabled: true})

	if got := statusOf(m, "isolator").Conflicting; !slices.Equal(got, []string{"shell"}) {
		t.Errorf("声明方应看到冲突: %v", got)
	}
	// 只有一方声明，双方都应看到——否则被冲突的那张卡片上什么都没有
	if got := statusOf(m, "shell").Conflicting; !slices.Equal(got, []string{"isolator"}) {
		t.Errorf("被声明方也应看到冲突: %v", got)
	}

	// 冲突只告警不阻止启用
	if err := m.SetEnabled("isolator", false); err != nil {
		t.Fatal(err)
	}
	if err := m.SetEnabled("isolator", true); err != nil {
		t.Errorf("冲突不应阻止启用: %v", err)
	}
	if got := statusOf(m, "shell").Conflicting; len(got) != 1 {
		t.Errorf("重新启用后冲突应重新出现: %v", got)
	}
}

func TestConflictsOnlyCountEnabled(t *testing.T) {
	m := NewManager(InitContext{}, "")
	m.Register(&fakePlugin{name: "shell"}, PluginConfig{Enabled: false})
	m.Register(&depPlugin{fakePlugin: fakePlugin{name: "isolator"}, conflicts: []string{"shell"}},
		PluginConfig{Enabled: true})

	if got := statusOf(m, "isolator").Conflicting; len(got) != 0 {
		t.Errorf("未启用的冲突项不该告警: %v", got)
	}
}

func TestStateFilePermissions(t *testing.T) {
	if os.PathSeparator == '\\' {
		t.Skip("Windows 不按 Unix 权限位表达文件权限")
	}
	statePath := filepath.Join(t.TempDir(), "plugins.state.json")
	m := NewManager(InitContext{}, statePath)
	m.Register(&fakePlugin{name: "x"}, PluginConfig{Enabled: true})
	if err := m.SetEnabled("x", false); err != nil {
		t.Fatal(err)
	}
	fi, err := os.Stat(statePath)
	if err != nil {
		t.Fatal(err)
	}
	if perm := fi.Mode().Perm(); perm != 0o600 {
		t.Errorf("状态文件含插件配置，权限应为 0600，得到 %o", perm)
	}
}
