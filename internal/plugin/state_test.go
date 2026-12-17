package plugin

import (
	"strings"
	"testing"
)

// statePlugin 是实现了 StateReporter 的测试插件。
type statePlugin struct {
	fakePlugin
	sections []StateSection
	panic    bool
	category string
	lastQ    StateQuery
}

func (p *statePlugin) State(q StateQuery) []StateSection {
	if p.panic {
		panic("state boom")
	}
	p.lastQ = q
	return p.sections
}

func (p *statePlugin) Category() string { return p.category }

// 只取启用插件、按注册顺序、跳过没有块的插件；语言原样传给实现。
func TestStateCollectsEnabledInOrder(t *testing.T) {
	m := NewManager(InitContext{}, "")
	on := &statePlugin{fakePlugin: fakePlugin{name: "on"}, sections: []StateSection{
		{Key: "a", Title: "A", Rows: []StateRow{{Label: "所在", Value: "书房"}}},
	}}
	plain := &fakePlugin{name: "plain"}
	off := &statePlugin{fakePlugin: fakePlugin{name: "off"}, sections: []StateSection{{Key: "x", Title: "X"}}}
	empty := &statePlugin{fakePlugin: fakePlugin{name: "empty"}}

	for _, p := range []Plugin{on, plain, off, empty} {
		if err := m.Register(p, PluginConfig{Enabled: p != off}); err != nil {
			t.Fatal(err)
		}
	}

	snap := m.State("en", false)
	if len(snap.Plugins) != 1 || snap.Plugins[0].Name != "on" {
		t.Fatalf("State = %+v，期望只收到 on", snap)
	}
	if on.lastQ.Lang != "en" {
		t.Errorf("实现收到的语言 = %q，期望 en", on.lastQ.Lang)
	}
}

// 单个插件 panic 只少一块，后面的插件照常出现。
func TestStateIsolatesPanic(t *testing.T) {
	m := NewManager(InitContext{}, "")
	bad := &statePlugin{fakePlugin: fakePlugin{name: "bad"}, panic: true}
	good := &statePlugin{fakePlugin: fakePlugin{name: "good"}, sections: []StateSection{{Key: "a", Title: "A"}}}
	for _, p := range []Plugin{bad, good} {
		if err := m.Register(p, PluginConfig{Enabled: true}); err != nil {
			t.Fatal(err)
		}
	}
	snap := m.State("", false)
	if len(snap.Plugins) != 1 || snap.Plugins[0].Name != "good" {
		t.Fatalf("panic 后 State = %+v，期望只剩 good", snap)
	}
}

// 行数超过上限时截断并累加 More；插件自己的切片不能被改动。
func TestStateRowCapDoesNotMutatePlugin(t *testing.T) {
	m := NewManager(InitContext{}, "")
	rows := make([]StateRow, maxStateRows+7)
	for i := range rows {
		rows[i] = StateRow{Value: "v"}
	}
	p := &statePlugin{fakePlugin: fakePlugin{name: "many"}, sections: []StateSection{{Key: "a", Title: "A", Rows: rows}}}
	if err := m.Register(p, PluginConfig{Enabled: true}); err != nil {
		t.Fatal(err)
	}

	snap := m.State("", false)
	if len(snap.Plugins) != 1 {
		t.Fatalf("State = %+v，期望一个插件", snap)
	}
	if snap.Plugins[0].Truncated {
		t.Fatalf("行截断不该置 Truncated：%+v", snap.Plugins[0])
	}
	got := snap.Plugins[0].Sections[0]
	if len(got.Rows) != maxStateRows || got.More != 7 {
		t.Fatalf("rows=%d more=%d，期望 %d / 7", len(got.Rows), got.More, maxStateRows)
	}
	if len(p.sections[0].Rows) != maxStateRows+7 || p.sections[0].More != 0 {
		t.Errorf("插件返回的切片被改动了：len=%d more=%d", len(p.sections[0].Rows), p.sections[0].More)
	}
}

// 单块超过字节上限时整块丢掉；总上限触顶时停止收集并标记。
func TestStateByteCaps(t *testing.T) {
	m := NewManager(InitContext{}, "")
	big := &statePlugin{fakePlugin: fakePlugin{name: "big"}, sections: []StateSection{{
		Key: "a", Title: "A", Rows: []StateRow{{Value: strings.Repeat("x", maxStatePerPlugin+1)}},
	}}}
	if err := m.Register(big, PluginConfig{Enabled: true}); err != nil {
		t.Fatal(err)
	}
	if snap := m.State("", false); len(snap.Plugins) != 0 || !snap.Truncated {
		t.Fatalf("超字节上限后 State = %+v，期望空且标记截断", snap)
	}
}

// 总上限按插件累加：前面装得下，最后一份装不下就停，并标记截断。
func TestStateTotalCap(t *testing.T) {
	m := NewManager(InitContext{}, "")
	// 每份 40 KiB，十三份必然超过 512 KiB
	chunk := strings.Repeat("y", 40<<10)
	for i := 0; i < 13; i++ {
		p := &statePlugin{
			fakePlugin: fakePlugin{name: string(rune('a' + i))},
			sections:   []StateSection{{Key: "a", Title: "A", Rows: []StateRow{{Value: chunk}}}},
		}
		if err := m.Register(p, PluginConfig{Enabled: true}); err != nil {
			t.Fatal(err)
		}
	}
	snap := m.State("", false)
	if !snap.Truncated {
		t.Fatal("期望标记总上限截断")
	}
	if len(snap.Plugins) >= 13 {
		t.Fatalf("总上限没有生效，收到 %d 个插件", len(snap.Plugins))
	}
}

// PinnedOnly 只收 Pinned 块，普通查询照旧全收。
func TestStatePinnedOnly(t *testing.T) {
	m := NewManager(InitContext{}, "")
	p := &statePlugin{fakePlugin: fakePlugin{name: "mixed"}, sections: []StateSection{
		{Key: "on", Title: "On", Pinned: true},
		{Key: "off", Title: "Off"},
	}}
	if err := m.Register(p, PluginConfig{Enabled: true}); err != nil {
		t.Fatal(err)
	}

	pinned := m.State("", true)
	if len(pinned.Plugins) != 1 || len(pinned.Plugins[0].Sections) != 1 || pinned.Plugins[0].Sections[0].Key != "on" {
		t.Fatalf("PinnedOnly = %+v", pinned)
	}
	all := m.State("", false)
	if len(all.Plugins) != 1 || len(all.Plugins[0].Sections) != 2 {
		t.Fatalf("全量 State = %+v", all)
	}
}

// 整页快照被单插件字节上限截断时，按身份定向查询仍能取到被丢掉的块与行。
func TestStateFocusedBypassesPluginCap(t *testing.T) {
	m := NewManager(InitContext{}, "")
	pluginSections := []StateSection{
		{Key: "big", Title: "Big", Rows: []StateRow{{Value: strings.Repeat("x", 49130)}}},
		{Key: "diary", Title: "Diary", Domain: "inner", Rows: []StateRow{
			{ID: "2026-12-16", Value: "内人格的日记", Edits: []StateEdit{{Op: "edit", Label: "修改"}}},
		}},
	}
	p := &statePlugin{fakePlugin: fakePlugin{name: "memory"}, sections: pluginSections}
	if err := m.Register(p, PluginConfig{Enabled: true}); err != nil {
		t.Fatal(err)
	}
	full := m.State("zh", false)
	if len(full.Plugins) != 1 || !full.Plugins[0].Truncated || len(full.Plugins[0].Sections) != 1 {
		t.Fatalf("整页快照 = %+v，期望第二块被上限截断", full)
	}
	domain := "inner"
	focused := m.StateFocused("zh", false, StateFocus{Plugin: "memory", Domain: &domain, Section: "diary", RowID: "2026-12-16"})
	if len(focused.Plugins) != 1 || len(focused.Plugins[0].Sections) != 1 {
		t.Fatalf("定向查询 = %+v，期望取回 diary 块", focused)
	}
	sec := focused.Plugins[0].Sections[0]
	if sec.Domain != "inner" || len(sec.Rows) != 1 || sec.Rows[0].ID != "2026-12-16" || len(sec.Rows[0].Edits) != 1 {
		t.Fatalf("定向查询的行 = %+v", sec)
	}
	if len(p.sections[1].Rows) != 1 || len(p.sections[0].Rows) != 1 {
		t.Errorf("定向查询改动了插件持有的切片：%+v", p.sections)
	}
}

// 定向查询与 pinned 组合时仍遵守置顶规则：只留置顶块，行身份与编辑描述照样裁掉。
func TestStateFocusedPinnedOnly(t *testing.T) {
	m := NewManager(InitContext{}, "")
	p := &statePlugin{fakePlugin: fakePlugin{name: "mixed"}, sections: []StateSection{
		{Key: "on", Title: "On", Pinned: true, Domain: "inner", Summary: "pinned", Rows: []StateRow{
			{ID: "r1", Meta: "m", Value: "显示", Edits: []StateEdit{{Op: "edit", Label: "修改"}}},
		}},
		{Key: "off", Title: "Off", Domain: "inner", Rows: []StateRow{
			{ID: "r2", Value: "隐藏", Edits: []StateEdit{{Op: "edit", Label: "修改"}}},
		}},
	}}
	if err := m.Register(p, PluginConfig{Enabled: true}); err != nil {
		t.Fatal(err)
	}
	domain := "inner"
	pinned := m.StateFocused("zh", true, StateFocus{Plugin: "mixed", Domain: &domain})
	if len(pinned.Plugins) != 1 || len(pinned.Plugins[0].Sections) != 1 {
		t.Fatalf("pinned 定向查询 = %+v", pinned)
	}
	sec := pinned.Plugins[0].Sections[0]
	if sec.Key != "on" || len(sec.Rows) != 1 || sec.Rows[0].ID != "" || len(sec.Rows[0].Edits) != 0 {
		t.Fatalf("pinned 定向查询的块 = %+v", sec)
	}
	// 置顶查询里行身份已经被裁掉，再按行号定向也不该把行捞回来。
	byRow := m.StateFocused("zh", true, StateFocus{Plugin: "mixed", Domain: &domain, Section: "on", RowID: "r1"})
	if len(byRow.Plugins) != 0 {
		t.Fatalf("pinned 按行定向查询 = %+v，期望为空", byRow)
	}
	// 指向非置顶块也不该返回内容。
	off := m.StateFocused("zh", true, StateFocus{Plugin: "mixed", Domain: &domain, Section: "off"})
	if len(off.Plugins) != 0 {
		t.Fatalf("pinned 指向非置顶块 = %+v，期望为空", off)
	}
	// 不带 pinned 的定向查询仍拿得到行与编辑描述。
	all := m.StateFocused("zh", false, StateFocus{Plugin: "mixed", Domain: &domain, Section: "on", RowID: "r1"})
	if len(all.Plugins) != 1 || len(all.Plugins[0].Sections) != 1 ||
		len(all.Plugins[0].Sections[0].Rows) != 1 || all.Plugins[0].Sections[0].Rows[0].ID != "r1" ||
		len(all.Plugins[0].Sections[0].Rows[0].Edits) != 1 {
		t.Fatalf("非 pinned 定向查询 = %+v", all)
	}
}
