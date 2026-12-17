package memory

import (
	"fmt"
	"testing"
	"time"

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

// 状态页只列最近 stateDiaryLimit 天，更早的日记没有可修改的行，不能挂 Ref。
func TestDayEventsOmitsRefBeyondStateLimit(t *testing.T) {
	p := stateTestPlugin(t)
	dir := plugin.DomainDir(p.libBase, "")
	base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.Local)
	for i := 0; i <= stateDiaryLimit; i++ {
		p.appendTimeline(dir, timelineEntry{
			Date:    base.AddDate(0, 0, i).Format("2006-01-02"),
			Summary: fmt.Sprintf("第 %d 天", i),
		})
	}

	oldest := base.Format("2006-01-02")
	got := p.DayEvents(plugin.DayQuery{Lang: "zh", Date: oldest})
	if len(got) != 1 || got[0].Ref != nil {
		t.Fatalf("超出状态页范围的日记仍带 Ref：%+v", got)
	}
	edge := base.AddDate(0, 0, 1).Format("2006-01-02")
	got = p.DayEvents(plugin.DayQuery{Lang: "zh", Date: edge})
	if len(got) != 1 || got[0].Ref == nil {
		t.Fatalf("仍在状态页范围内的日记缺少 Ref：%+v", got)
	}
}
