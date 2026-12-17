package memory

import (
	"strings"

	"wen/internal/plugin"
)

// DayEvents 把某一天的已收束日记交给「她的一天」。
//
// 与 State 的日记块读同一份 timeline.json：只读已收束的条目，当日缓冲还没写完的
// 那一天不出现。没有时刻（At 为零值）的条目由界面放在时间线之上当当日摘要；
// Ref 指回角色状态页的日记行（Section 与 StateRow.ID 同义），那边可以改摘要或删除。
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
		for _, e := range f.Entries {
			if e.Date != q.Date {
				continue
			}
			detail := strings.Join(e.Facts, " · ")
			if e.Summary == "" && detail == "" {
				continue
			}
			out = append(out, plugin.DayEvent{
				Kind:   "diary",
				Text:   e.Summary,
				Detail: detail,
				Domain: tag,
				Ref:    &plugin.DayEventRef{Section: stateSectionDiary, Row: e.Date},
			})
		}
	}
	return out
}
