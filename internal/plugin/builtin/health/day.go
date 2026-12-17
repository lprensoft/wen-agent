package health

import (
	"sort"
	"strings"
	"time"

	"wen/internal/i18n"
	"wen/internal/plugin"
)

// DayEvents 把一天的病程记录交给「她的一天」。
//
// 读每域自己的病程快照：已经写进 history.json 的记录、身体状况里待写的队列，
// 以及还没被写入路径落盘的到点发作与自然痊愈，都在同一把锁内一次取齐。事件按
// 自身本地自然日过滤，并滤掉保留期外的记录。历史条目没有可直接修改的状态页行，
// 因此不带 Ref。
func (p *Plugin) DayEvents(q plugin.DayQuery) []plugin.DayEvent {
	now := p.nowTime()
	if _, err := time.ParseInLocation(historyDateLayout, q.Date, now.Location()); err != nil {
		return nil
	}
	cutoffDay := retentionCutoffDay(now)
	base, tags := p.allDomains()
	if base == "" {
		return nil
	}
	var out []plugin.DayEvent
	for _, tag := range tags {
		st := p.storeFor(tag)
		if st == nil {
			continue
		}
		entries, herr, serr := st.DayEntries(now)
		if herr != nil {
			i18n.Logf(p.langOf(), "log.health.history_read_failed", "health: 读取健康状况历史失败（域 %q）: %v", tag, herr)
		}
		if serr != nil {
			i18n.Logf(p.langOf(), "log.health.state_failed", "读取身体状况失败（域 %q）: %v", tag, serr)
		}
		for _, e := range entries {
			if e.At.IsZero() {
				continue
			}
			date := e.At.Format(historyDateLayout)
			if date != q.Date || !withinHistoryRetention(e, cutoffDay) {
				continue
			}
			switch e.Kind {
			case historyOnset:
				out = append(out, plugin.DayEvent{
					At:     e.At,
					Kind:   "health",
					Text:   i18n.Tf(q.Lang, "plugin.health.day.onset", "%s了", e.Name),
					Detail: historyDetail(q.Lang, e),
					Domain: tag,
				})
			case historyRecovered:
				out = append(out, plugin.DayEvent{
					At:     e.At,
					Kind:   "health",
					Text:   i18n.Tf(q.Lang, "plugin.health.day.recovered", "%s好了", e.Name),
					Tone:   plugin.StateToneMuted,
					Domain: tag,
				})
			}
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].At.Before(out[j].At) })
	return out
}

// appendHistoryEntries 把还没出现过的记录并进列表：历史与读取路径补记可能描述
// 同一件事（写入历史后状态保存失败时），按同种记录、同名、同一时刻去重。
func appendHistoryEntries(dst []HistoryEntry, src ...HistoryEntry) []HistoryEntry {
	for _, e := range src {
		if !historyHas(dst, e) {
			dst = append(dst, e)
		}
	}
	return dst
}

// historyDetail 把发作时的严重度与处理方式拼成补充说明；都没有时为空。
func historyDetail(lang string, e HistoryEntry) string {
	var parts []string
	if e.Peak > 0 {
		parts = append(parts, severityLabel(lang, severityWord(e.Peak)))
	}
	if validCare(e.Care) {
		parts = append(parts, careLabel(lang, e.Care))
	}
	if len(parts) == 0 {
		return ""
	}
	return strings.Join(parts, i18n.T(lang, "plugin.health.day.detail_sep", "，"))
}

var _ plugin.DayTimelineReporter = (*Plugin)(nil)
