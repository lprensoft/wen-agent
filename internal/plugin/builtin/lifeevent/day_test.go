package lifeevent

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"wen/internal/clock"
	"wen/internal/plugin"
)

func TestDayEventsFiltersDateAndLocalizesKind(t *testing.T) {
	p := New()
	p.lang = "zh"
	p.clock = clock.NewManual(time.Date(2026, 12, 17, 12, 0, 0, 0, time.Local))
	at1 := time.Date(2026, 12, 17, 9, 30, 0, 0, time.Local)
	at2 := time.Date(2026, 12, 16, 21, 0, 0, 0, time.Local)
	p.st.Events = []Event{
		{ID: "1", At: at2, Kind: "朋友的消息", Text: "昨天的事", Domain: ""},
		{ID: "2", At: at1, Kind: "朋友的消息", Text: "问周末去不去爬山", Domain: "inner"},
		{ID: "3", At: at1.Add(time.Hour), Kind: "一通电话", Text: "", Domain: ""},
	}

	got := p.DayEvents(plugin.DayQuery{Lang: "zh", Date: "2026-12-17"})
	if len(got) != 2 {
		t.Fatalf("DayEvents = %+v，期望 2 条", got)
	}
	if got[0].Text != "问周末去不去爬山" || got[0].Detail != "朋友的消息" || got[0].Domain != "inner" || got[0].Kind != "life_event" {
		t.Errorf("有正文的事件 = %+v", got[0])
	}
	if got[1].Text != "一通电话" || got[1].Detail != "" {
		t.Errorf("没记下正文的事件 = %+v", got[1])
	}

	en := p.DayEvents(plugin.DayQuery{Lang: "en", Date: "2026-12-17"})
	if en[0].Detail != "A message from a friend" || en[1].Text != "A phone call" {
		t.Errorf("英文标签 = %+v / %+v", en[0], en[1])
	}
}

func TestDayEventsSkipsExpiredEvents(t *testing.T) {
	now := time.Date(2026, 12, 17, 12, 0, 0, 0, time.Local)
	p := New()
	p.lang = "zh"
	p.clock = clock.NewManual(now)
	oldAt := now.AddDate(0, 0, -(eventRetentionDays + 1))
	edgeAt := now.AddDate(0, 0, -eventRetentionDays)
	p.st.Events = []Event{
		{ID: "old", At: oldAt, Kind: "朋友的消息", Text: "过期的事", Domain: ""},
		{ID: "edge", At: edgeAt, Kind: "朋友的消息", Text: "边界上的事", Domain: ""},
	}
	if got := p.DayEvents(plugin.DayQuery{Lang: "zh", Date: oldAt.Format(dateLayout)}); len(got) != 0 {
		t.Fatalf("过期事件仍被返回：%+v", got)
	}
	if got := p.DayEvents(plugin.DayQuery{Lang: "zh", Date: edgeAt.Format(dateLayout)}); len(got) != 1 || got[0].Text != "边界上的事" {
		t.Fatalf("边界上的事件 = %+v", got)
	}
}

func TestTrimEventsKeepsRecentAndCapsCount(t *testing.T) {
	now := time.Date(2026, 12, 17, 12, 0, 0, 0, time.Local)
	old := now.AddDate(0, 0, -(eventRetentionDays + 1))
	fresh := now.Add(-time.Hour)
	events := []Event{{ID: "old", At: old, Kind: "一通电话"}, {ID: "new", At: fresh, Kind: "一通电话"}}
	got := trimEvents(events, now)
	if len(got) != 1 || got[0].ID != "new" {
		t.Fatalf("trimEvents = %+v，期望只剩 new", got)
	}
	if len(events) != 2 {
		t.Errorf("trimEvents 原地改写了入参")
	}

	many := make([]Event, maxKept+10)
	for i := range many {
		many[i] = Event{ID: fmt.Sprint(i), At: fresh, Kind: "一通电话"}
	}
	capped := trimEvents(many, now)
	if len(capped) != maxKept || capped[0].ID != "10" {
		t.Fatalf("条数上限后 len=%d first=%q", len(capped), capped[0].ID)
	}
}

// 长期没有新事件时，初始化也要把盘上的过期记录清掉。
func TestInitTrimsExpiredEvents(t *testing.T) {
	now := time.Date(2026, 12, 17, 12, 0, 0, 0, time.Local)
	dir := t.TempDir()
	oldAt := now.AddDate(0, 0, -(eventRetentionDays + 5))
	freshAt := now.Add(-time.Hour)
	raw, err := json.Marshal(state{Events: []Event{
		{ID: "old", At: oldAt, Kind: "一通电话", Text: "很久以前", Read: []string{}},
		{ID: "fresh", At: freshAt, Kind: "一通电话", Text: "刚刚", Read: []string{}},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "state.json"), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	p := New()
	if err := p.Init(plugin.InitContext{StateDir: dir, Lang: "zh", Clock: clock.NewManual(now)}, nil); err != nil {
		t.Fatal(err)
	}
	p.mu.RLock()
	inMem := append([]Event(nil), p.st.Events...)
	p.mu.RUnlock()
	if len(inMem) != 1 || inMem[0].ID != "fresh" {
		t.Fatalf("初始化后内存里的过期事件未清理：%+v", inMem)
	}
	disk, err := os.ReadFile(filepath.Join(dir, "state.json"))
	if err != nil {
		t.Fatal(err)
	}
	var st state
	if err := json.Unmarshal(disk, &st); err != nil {
		t.Fatal(err)
	}
	if len(st.Events) != 1 || st.Events[0].ID != "fresh" {
		t.Fatalf("初始化后盘上的过期事件未清理：%+v", st.Events)
	}
}

// 重启后事件仍在；状态文件损坏时插件照常启动、DayEvents 返回空而不是崩掉。
func TestDayEventsAfterRestartAndCorruptState(t *testing.T) {
	now := time.Date(2026, 12, 17, 12, 0, 0, 0, time.Local)
	dir := t.TempDir()
	raw, err := json.Marshal(state{Events: []Event{
		{ID: "1", At: now.Add(-time.Hour), Kind: "朋友的消息", Text: "重启前的事", Read: []string{}},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "state.json"), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	p := New()
	if err := p.Init(plugin.InitContext{StateDir: dir, Lang: "zh", Clock: clock.NewManual(now)}, nil); err != nil {
		t.Fatal(err)
	}
	got := p.DayEvents(plugin.DayQuery{Lang: "zh", Date: now.Format(dateLayout)})
	if len(got) != 1 || got[0].Text != "重启前的事" {
		t.Fatalf("重启后 DayEvents = %+v", got)
	}

	if err := os.WriteFile(filepath.Join(dir, "state.json"), []byte("{坏掉的状态"), 0o600); err != nil {
		t.Fatal(err)
	}
	p2 := New()
	if err := p2.Init(plugin.InitContext{StateDir: dir, Lang: "zh", Clock: clock.NewManual(now)}, nil); err != nil {
		t.Fatalf("坏状态文件不该让插件起不来: %v", err)
	}
	if got := p2.DayEvents(plugin.DayQuery{Lang: "zh", Date: now.Format(dateLayout)}); len(got) != 0 {
		t.Fatalf("坏状态文件仍返回事件: %+v", got)
	}
}

// 每次落盘都执行保留期清理：心跳概率未中等分支触发保存时，盘上不能留下过期事件。
func TestSaveStateTrimsExpiredEvents(t *testing.T) {
	now := time.Date(2026, 12, 17, 12, 0, 0, 0, time.Local)
	dir := t.TempDir()
	p := New()
	p.lang = "zh"
	p.clock = clock.NewManual(now)
	p.base = dir
	p.st.Events = []Event{
		{ID: "old", At: now.AddDate(0, 0, -(eventRetentionDays + 1)), Kind: "一通电话", Text: "过期的事", Read: []string{}},
		{ID: "fresh", At: now.Add(-time.Hour), Kind: "一通电话", Text: "刚刚", Read: []string{}},
	}
	p.saveState()

	disk, err := os.ReadFile(filepath.Join(dir, "state.json"))
	if err != nil {
		t.Fatal(err)
	}
	var st state
	if err := json.Unmarshal(disk, &st); err != nil {
		t.Fatal(err)
	}
	if len(st.Events) != 1 || st.Events[0].ID != "fresh" {
		t.Fatalf("落盘后盘上的过期事件未清理：%+v", st.Events)
	}
	p.mu.RLock()
	inMem := append([]Event(nil), p.st.Events...)
	p.mu.RUnlock()
	if len(inMem) != 1 || inMem[0].ID != "fresh" {
		t.Fatalf("落盘后内存里的过期事件未清理：%+v", inMem)
	}
}
