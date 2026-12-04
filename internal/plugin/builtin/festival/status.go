package festival

import (
	"strings"

	"wen/internal/i18n"
	"wen/internal/plugin"
)

// StatusLines 报一行今天的农历与节日状况。
//
// 它与 TurnPrompt 回答的是同一件事，但界面上的用法不同：状态行要能一眼看出「今天
// 有没有可说的」，因此在没有节日时也要给出农历日期，让人知道插件在工作。
func (p *Plugin) StatusLines(lang string) []string {
	ds, err := calendar()
	if err != nil {
		return []string{i18n.T(lang, "plugin.festival.status.unavailable", "🎋 节气与节日：数据不可用")}
	}
	ev, ok := ds.eventsOn(p.nowTime())
	if !ok {
		return []string{i18n.T(lang, "plugin.festival.status.out_of_range", "🎋 节气与节日：超出数据覆盖范围")}
	}
	s := p.snapshot()
	lunar := ""
	if s.injectLunar && ev.hasLunar {
		lunar = lunarText(lang, ev.lunar)
	}
	if ev.hasEvent() {
		names := strings.Join(eventNames(lang, ev), i18n.T(lang, "plugin.festival.status.join", "、"))
		if lunar != "" {
			return []string{i18n.Tf(lang, "plugin.festival.status.event", "🎋 节气与节日：今天是%s（农历%s）", names, lunar)}
		}
		return []string{i18n.Tf(lang, "plugin.festival.status.event_plain", "🎋 节气与节日：今天是%s", names)}
	}
	if lunar != "" {
		return []string{i18n.Tf(lang, "plugin.festival.status.none", "🎋 节气与节日：农历%s，今天没有节日或节气", lunar)}
	}
	return []string{i18n.T(lang, "plugin.festival.status.none_plain", "🎋 节气与节日：今天没有节日或节气")}
}

var _ plugin.StatusReporter = (*Plugin)(nil)
