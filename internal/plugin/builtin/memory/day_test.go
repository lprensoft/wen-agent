package memory

import (
	"testing"

	"wen/internal/plugin"
)

func TestDayEventsReturnsDiaryForDateAcrossDomains(t *testing.T) {
	p := stateTestPlugin(t)
	shared := plugin.DomainDir(p.libBase, "")
	inner := plugin.DomainDir(p.libBase, "inner")
	p.appendTimeline(shared, timelineEntry{Date: "2026-12-16", Summary: "前一天的日记"})
	p.appendTimeline(shared, timelineEntry{Date: "2026-12-17", Summary: "一起炖排骨汤", Facts: []string{"天气：小雨"}})
	p.appendTimeline(inner, timelineEntry{Date: "2026-12-17", Summary: "里人格的一天"})

	got := p.DayEvents(plugin.DayQuery{Lang: "zh", Date: "2026-12-17"})
	if len(got) != 2 {
		t.Fatalf("DayEvents = %+v，期望共享与里域各一条", got)
	}
	byDomain := map[string]plugin.DayEvent{}
	for _, ev := range got {
		byDomain[ev.Domain] = ev
	}
	sh := byDomain[""]
	if sh.Kind != "diary" || sh.Text != "一起炖排骨汤" || sh.Detail != "天气：小雨" || !sh.At.IsZero() {
		t.Errorf("共享日记 = %+v", sh)
	}
	if sh.Ref == nil || sh.Ref.Section != "diary" || sh.Ref.Row != "2026-12-17" {
		t.Errorf("共享日记的 Ref = %+v", sh.Ref)
	}
	if in := byDomain["inner"]; in.Text != "里人格的一天" {
		t.Errorf("里域日记 = %+v", in)
	}
}

func TestDayEventsEmptyWhenNoRecord(t *testing.T) {
	p := stateTestPlugin(t)
	if got := p.DayEvents(plugin.DayQuery{Lang: "zh", Date: "2026-12-17"}); len(got) != 0 {
		t.Fatalf("DayEvents = %+v，期望空", got)
	}
}
