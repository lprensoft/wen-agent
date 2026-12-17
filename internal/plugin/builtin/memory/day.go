package memory

import (
	"sort"
	"strings"

	"wen/internal/plugin"
)

// DayEvents 把某一天的已收束日记交给「她的一天」。
//
// 与 State 的日记块读同一份 timeline.json：只读已收束的条目，当日缓冲还没写完的
// 那一天不出现。没有时刻（At 为零值）的条目由界面放在时间线之上当当日摘要；
// Ref 只给状态页里真的会列出来的那几天——状态页只显示最近 stateDiaryLimit 条，
// 更早的日记没有可修改的入口，界面据此不显示跳转按钮。Ref 的 Section/Row 与
// 状态页的块 key 与行 ID 同义。
func (p *Plugin) DayEvents(q plugin.DayQuery) []plugin.DayEvent {
	s := p.snapshot()
	if s.libBase == "" {
		return nil
	}
	var out []plugin.DayEvent
	for _, tag := range plugin.ReadDomains(s.libBase, plugin.Scope{}) {
		dir := plugin.DomainDir(s.libBase, tag)
		p.timelineMu.Lock()
		f := loadTimeline(dir)
		p.timelineMu.Unlock()
		if len(f.Entries) == 0 {
			continue
		}
		// 与 diarySections 同一套排序与上限：按日期从新到旧取前 stateDiaryLimit 天。
		recent := append([]timelineEntry(nil), f.Entries...)
		sort.SliceStable(recent, func(i, j int) bool { return recent[i].Date > recent[j].Date })
		editable := make(map[string]bool, len(recent))
		for i, e := range recent {
			if i >= stateDiaryLimit {
				break
			}
			editable[e.Date] = true
		}
		for _, e := range f.Entries {
			if e.Date != q.Date {
				continue
			}
			detail := strings.Join(e.Facts, " · ")
			if e.Summary == "" && detail == "" {
				continue
			}
			var ref *plugin.DayEventRef
			if editable[e.Date] {
				ref = &plugin.DayEventRef{Section: stateSectionDiary, Row: e.Date}
			}
			out = append(out, plugin.DayEvent{
				Kind:   "diary",
				Text:   e.Summary,
				Detail: detail,
				Domain: tag,
				Ref:    ref,
			})
		}
	}
	return out
}
