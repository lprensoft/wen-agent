package lifeevent

import (
	"slices"

	"wen/internal/i18n"
	"wen/internal/plugin"
)

// DayEvents 把某一天发生的外部事件交给「她的一天」。
//
// 只读内存里的事件表（随 state.json 持久化）：按事件自身的本地自然日过滤，
// 同时滤掉已超出保留期的记录——保留期不能只靠收尾时的写入清理，否则长时间
// 没有新事件时旧事仍会留在查询结果里。条目没有可修改的状态页入口，因此不带 Ref。
func (p *Plugin) DayEvents(q plugin.DayQuery) []plugin.DayEvent {
	p.mu.RLock()
	events := slices.Clone(p.st.Events)
	p.mu.RUnlock()

	cutoff := p.nowTime().AddDate(0, 0, -eventRetentionDays)
	var out []plugin.DayEvent
	for _, ev := range events {
		if ev.At.IsZero() || ev.At.Before(cutoff) || ev.At.Format(dateLayout) != q.Date {
			continue
		}
		kind := lifeKindLabel(q.Lang, ev.Kind)
		text, detail := ev.Text, kind
		if text == "" {
			text, detail = kind, ""
		}
		if text == "" && detail == "" {
			continue
		}
		out = append(out, plugin.DayEvent{
			At:     ev.At,
			Kind:   "life_event",
			Text:   text,
			Detail: detail,
			Domain: ev.Domain,
		})
	}
	return out
}

// lifeKindLabel 把落盘的规范中文性质换成界面语言。键写成字面量：语言包覆盖检查
// 是静态扫 (键, 中文) 这一对的，拼出来的键它看不见。
func lifeKindLabel(lang, kind string) string {
	switch kind {
	case "朋友的消息":
		return i18n.T(lang, "plugin.life_event.day.kind.friend", "朋友的消息")
	case "一通电话":
		return i18n.T(lang, "plugin.life_event.day.kind.call", "一通电话")
	case "临时找上门的邀约":
		return i18n.T(lang, "plugin.life_event.day.kind.invite", "临时找上门的邀约")
	case "旧关系冒头":
		return i18n.T(lang, "plugin.life_event.day.kind.past", "旧关系冒头")
	case "外面来的一件事":
		return i18n.T(lang, "plugin.life_event.day.kind.outside", "外面来的一件事")
	}
	return kind
}
