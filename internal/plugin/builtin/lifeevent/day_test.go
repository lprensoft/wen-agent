package lifeevent

import (
	"fmt"
	"testing"
	"time"

	"wen/internal/plugin"
)

func TestDayEventsFiltersDateAndLocalizesKind(t *testing.T) {
	p := New()
	p.lang = "zh"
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
