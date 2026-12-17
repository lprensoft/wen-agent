package plugin

import (
	"strings"
	"testing"
	"time"
)

// dayTimelinePlugin 是实现了 DayTimelineReporter 的测试插件。
type dayTimelinePlugin struct {
	fakePlugin
	events []DayEvent
	panic  bool
	lastQ  DayQuery
}

func (p *dayTimelinePlugin) DayEvents(q DayQuery) []DayEvent {
	if p.panic {
		panic("day events boom")
	}
	p.lastQ = q
	return p.events
}

func dayAt(s string) time.Time {
	t, err := time.ParseInLocation("2006-01-02 15:04", s, time.Local)
	if err != nil {
		panic(err)
	}
	return t
}

// 只问启用的插件，语言与日期原样传入；无时刻的摘要置顶，其余按时间升序，
// 同一时刻保持注册顺序；Source 由核心填上。
func TestDayTimelineCollectsEnabledSortsAndTagsSource(t *testing.T) {
	m := NewManager(InitContext{}, "")
	a := &dayTimelinePlugin{fakePlugin: fakePlugin{name: "a"}, events: []DayEvent{
		{At: dayAt("2026-12-17 10:30"), Text: "十点半"},
		{Text: "摘要 A"},
	}}
	plain := &fakePlugin{name: "plain"}
	off := &dayTimelinePlugin{fakePlugin: fakePlugin{name: "off"}, events: []DayEvent{{Text: "不该出现"}}}
	b := &dayTimelinePlugin{fakePlugin: fakePlugin{name: "b"}, events: []DayEvent{
		{At: dayAt("2026-12-17 08:00"), Text: "八点"},
		{At: dayAt("2026-12-17 10:30"), Text: "十点半 B"},
	}}
	for _, p := range []Plugin{a, plain, off, b} {
		if err := m.Register(p, PluginConfig{Enabled: p != off}); err != nil {
			t.Fatal(err)
		}
	}

	snap := m.DayTimeline("en", "2026-12-17")
	if snap.Date != "2026-12-17" || snap.Truncated {
		t.Fatalf("snapshot header = %+v", snap)
	}
	if a.lastQ.Lang != "en" || a.lastQ.Date != "2026-12-17" {
		t.Errorf("插件收到的查询 = %+v", a.lastQ)
	}
	if len(snap.Events) != 4 {
		t.Fatalf("events = %+v，期望 4 条", snap.Events)
	}
	want := []struct{ source, text string }{
		{"a", "摘要 A"},
		{"b", "八点"},
		{"a", "十点半"},
		{"b", "十点半 B"},
	}
	for i, w := range want {
		got := snap.Events[i]
		if got.Source != w.source || got.Text != w.text {
			t.Errorf("events[%d] = %s/%q，期望 %s/%q", i, got.Source, got.Text, w.source, w.text)
		}
	}
}

// 空条目被跳过；单个插件 panic 只少它那一段，后面的插件照常出现。
func TestDayTimelineSkipsEmptyAndIsolatesPanic(t *testing.T) {
	m := NewManager(InitContext{}, "")
	bad := &dayTimelinePlugin{fakePlugin: fakePlugin{name: "bad"}, panic: true}
	empty := &dayTimelinePlugin{fakePlugin: fakePlugin{name: "empty"}, events: []DayEvent{{}, {Text: "  "}}}
	good := &dayTimelinePlugin{fakePlugin: fakePlugin{name: "good"}, events: []DayEvent{{At: dayAt("2026-12-17 09:00"), Text: "在"}}}
	for _, p := range []Plugin{bad, empty, good} {
		if err := m.Register(p, PluginConfig{Enabled: true}); err != nil {
			t.Fatal(err)
		}
	}
	snap := m.DayTimeline("zh", "2026-12-17")
	if len(snap.Events) != 1 || snap.Events[0].Source != "good" {
		t.Fatalf("events = %+v，期望只剩 good", snap.Events)
	}
}

// 条数超上限时截断并标记；插件返回的切片与 Ref 指针不被改动。
func TestDayTimelineCapsCountAndDoesNotMutatePlugin(t *testing.T) {
	m := NewManager(InitContext{}, "")
	events := make([]DayEvent, maxDayEventsPerPlugin+5)
	for i := range events {
		events[i] = DayEvent{At: dayAt("2026-12-17 09:00"), Text: "v", Ref: &DayEventRef{Section: "s", Row: "r"}}
	}
	p := &dayTimelinePlugin{fakePlugin: fakePlugin{name: "many"}, events: events}
	if err := m.Register(p, PluginConfig{Enabled: true}); err != nil {
		t.Fatal(err)
	}
	snap := m.DayTimeline("zh", "2026-12-17")
	if !snap.Truncated {
		t.Fatal("期望标记截断")
	}
	if len(snap.Events) != maxDayEventsPerPlugin {
		t.Fatalf("events = %d，期望 %d", len(snap.Events), maxDayEventsPerPlugin)
	}
	if len(p.events) != maxDayEventsPerPlugin+5 || p.events[0].Ref == snap.Events[0].Ref {
		t.Errorf("插件返回的切片或 Ref 被改动了")
	}
}

// 单插件超过字节上限时停下并标记；后面的插件仍可继续贡献。
func TestDayTimelineBytesCapPerPlugin(t *testing.T) {
	m := NewManager(InitContext{}, "")
	big := &dayTimelinePlugin{fakePlugin: fakePlugin{name: "big"}, events: []DayEvent{
		{At: dayAt("2026-12-17 09:00"), Text: strings.Repeat("x", maxDayEventBytesPerPlugin+1)},
	}}
	ok := &dayTimelinePlugin{fakePlugin: fakePlugin{name: "ok"}, events: []DayEvent{
		{At: dayAt("2026-12-17 10:00"), Text: "还在"},
	}}
	for _, p := range []Plugin{big, ok} {
		if err := m.Register(p, PluginConfig{Enabled: true}); err != nil {
			t.Fatal(err)
		}
	}
	snap := m.DayTimeline("zh", "2026-12-17")
	if !snap.Truncated || len(snap.Events) != 1 || snap.Events[0].Source != "ok" {
		t.Fatalf("snap = %+v，期望截断且只剩 ok", snap)
	}
}
