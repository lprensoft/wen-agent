package agenda

import (
	"sort"
	"strings"
	"time"

	"wen/internal/i18n"
	"wen/internal/plugin"
)

// DayEvents 把一天的日程交给「她的一天」。
//
// 读的是每张表保存时留下的归档（history/<日期>.json）：每项按保存时记下的绝对
// 开始时刻贡献一条（老归档没有记下时才按当前配置重算），跨零点（day_start_hour
// 之前的 01:00）归到实际开始的那个本地自然日；日界线配置以后改了，历史日程也不会
// 跟着换日期。取消的项不出现。只有自然日当天的未结束项仍能在角色状态页修改，
// 因此带 Ref 指回当前表里那一行；过去的日子没有可修改的入口，不带 Ref。
// 日界线之前的凌晨仍属于前一个逻辑日，但自然日已经翻篇，前一天的时间线同样只读。
func (p *Plugin) DayEvents(q plugin.DayQuery) []plugin.DayEvent {
	s := p.snapshot()
	if s.base == "" {
		return nil
	}
	now := p.now()
	if _, err := time.ParseInLocation(dateLayout, q.Date, now.Location()); err != nil {
		return nil
	}
	cutoffDay := now.AddDate(0, 0, -historyRetentionDays).Format(dateLayout)
	todayLogical := logicalDay(now, s.dayStartHour).Format(dateLayout)
	todayNatural := now.Format(dateLayout)

	var out []plugin.DayEvent
	for _, tag := range p.allDomains() {
		st := p.storeFor(tag)
		if st == nil {
			continue
		}
		cur, curErr := st.LoadPlan()
		if curErr != nil {
			i18n.Logf(p.langOf(), "log.agenda.read_plan_failed", "agenda: 读取日程表失败: %v", curErr)
		}
		curOK := curErr == nil
		for _, ar := range st.HistoryArchives() {
			pl := ar.Plan
			day, derr := time.ParseInLocation(dateLayout, pl.Date, now.Location())
			if derr != nil {
				continue
			}
			for i := range pl.Items {
				it := &pl.Items[i]
				if it.Status == statusCancelled || strings.TrimSpace(it.Title) == "" {
					continue
				}
				start, ok := ar.Starts[it.ID]
				if !ok || start.IsZero() {
					start, _ = it.span(day, s.dayStartHour)
				}
				if start.IsZero() {
					continue
				}
				date := start.Format(dateLayout)
				if date != q.Date || date < cutoffDay {
					continue
				}
				ev := plugin.DayEvent{
					At:     start,
					Kind:   "agenda",
					Text:   it.Title,
					Detail: agendaDayDetail(q.Lang, it),
					Domain: tag,
				}
				switch it.Status {
				case statusDone, statusSkipped, statusDeferred:
					ev.Tone = plugin.StateToneMuted
				}
				if curOK && cur.Date != "" && cur.Date == todayLogical && cur.Date == pl.Date &&
					q.Date == todayNatural &&
					planVersion(cur) == planVersion(pl) && cur.Rev == pl.Rev {
					if ci := cur.item(it.ID); ci != nil && !ci.terminal() {
						ev.Ref = &plugin.DayEventRef{Section: stateSection, Row: planToken(cur, ci.ID)}
					}
				}
				out = append(out, ev)
			}
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].At.Before(out[j].At) })
	return out
}

// agendaDayDetail 把状态、地点、同行人与结果拼成一行补充说明；都查不到时只剩状态。
func agendaDayDetail(lang string, it *Item) string {
	parts := []string{agendaStatusLabel(lang, it.Status)}
	if it.Place != "" {
		parts = append(parts, it.Place)
	}
	if len(it.With) > 0 || it.WithUser {
		names := append([]string(nil), it.With...)
		if it.WithUser {
			names = append(names, i18n.T(lang, "plugin.agenda.day.other_party", "对方"))
		}
		sep := i18n.T(lang, "plugin.agenda.day.name_sep", "、")
		parts = append(parts, i18n.Tf(lang, "plugin.agenda.day.with", "和 %s", strings.Join(names, sep)))
	}
	if it.Outcome != "" {
		parts = append(parts, it.Outcome)
	}
	return strings.Join(parts, " · ")
}

var _ plugin.DayTimelineReporter = (*Plugin)(nil)
