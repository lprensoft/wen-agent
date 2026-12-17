package mood

import (
	"sort"
	"time"

	"wen/internal/i18n"
	"wen/internal/plugin"
)

// DayEvents 把一天的心情分档变化交给「她的一天」。
//
// 每域读自己的 history.json：只返回分档变化记下的那几条，按事件自身的本地自然日
// 过滤，并滤掉超出保留期的记录。历史条目的起因是运行时事实，原样放在 Detail。
func (p *Plugin) DayEvents(q plugin.DayQuery) []plugin.DayEvent {
	s := p.snapshot()
	if s.base == "" {
		return nil
	}
	now := p.nowTime()
	if _, err := time.ParseInLocation(historyDateLayout, q.Date, now.Location()); err != nil {
		return nil
	}
	cutoff := now.AddDate(0, 0, -historyRetentionDays)
	var out []plugin.DayEvent
	for _, tag := range plugin.ReadDomains(s.base, plugin.Scope{}) {
		st := p.storeFor(tag)
		if st == nil {
			continue
		}
		entries, err := st.History()
		if err != nil {
			i18n.Logf(p.langOf(), "log.mood.history_read_failed", "mood: 读取心情历史失败（域 %q）: %v", tag, err)
			continue
		}
		for _, e := range entries {
			if e.At.IsZero() || e.At.Before(cutoff) || e.At.Format(historyDateLayout) != q.Date {
				continue
			}
			text := i18n.Tf(q.Lang, "plugin.mood.day.change", "%s → %s",
				moodBandLabel(q.Lang, e.From), moodBandLabel(q.Lang, e.To))
			out = append(out, plugin.DayEvent{
				At:     e.At,
				Kind:   "mood",
				Text:   text,
				Detail: e.Reason,
				Domain: tag,
			})
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].At.Before(out[j].At) })
	return out
}

var _ plugin.DayTimelineReporter = (*Plugin)(nil)
