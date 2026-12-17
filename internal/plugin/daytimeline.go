package plugin

import (
	"sort"
	"strings"
	"time"
)

// DayTimelineReporter 由能贡献「某一天发生了什么」的插件实现（可选）。
//
// 与 StateReporter 同族：插件报自己那一段事实，核心只负责按注册顺序收集、
// 按时间排序、执行上限，不解释内容——核心不知道「日程」「心情」这些概念。
// Web UI 的「她的一天」按日期向各个启用插件收集这些条目。
//
// 契约与 StateReporter 相同，另有两条：
//   - 只读：不写盘、不调模型、不发网络请求；页面打开或切日期时才调用。
//   - 只给人看：绝不进入模型上下文、不落进会话、不经 IM 转发。
//   - 自己加锁：可能与其他轮次的写入并发。
//   - 不返回 error：读不出来的那天返回 nil 并自行记日志，别让一个插件拖垮整页。
//
// q.Date 是本地时区的 2006-01-02。插件按事件自身的本地日期过滤；一个插件可以
// 返回多个可见域的条目，用 DayEvent.Domain 标出，由界面按当前人格过滤与折叠。
// At 为零值表示「没有时刻的当日摘要」（例如日记），界面把它放在时间线之上。
type DayTimelineReporter interface {
	DayEvents(q DayQuery) []DayEvent
}

// DayQuery 是一次按日查询的上下文。
type DayQuery struct {
	Lang string
	Date string // 本地日期 YYYY-MM-DD
}

// DayEvent 是某一天里的一条记录。
//
// Text / Detail 是运行时事实，原样返回、不翻译；需要静态措辞（如「朋友的消息」）
// 由插件按 q.Lang 经 i18n.T 译好后放进 Text / Detail。Kind 是插件自定义的稳定
// 标识，只用于前端样式，不承载语义。Tone 只影响颜色："" 正常、muted 次要、warn 需要注意。
type DayEvent struct {
	At     time.Time    `json:"at,omitzero"`
	Kind   string       `json:"kind,omitempty"`
	Text   string       `json:"text"`
	Detail string       `json:"detail,omitempty"`
	Tone   string       `json:"tone,omitempty"`
	Domain string       `json:"domain,omitempty"`
	Ref    *DayEventRef `json:"ref,omitempty"`
}

// DayEventRef 指回角色状态页里能修改这一条的位置。
//
// Section / Row 与 StateSection.Key / StateRow.ID 对应；跳转由界面完成，服务端
// 不据此写任何东西。没有可修改入口的条目留空。
type DayEventRef struct {
	Section string `json:"section"`
	Row     string `json:"row,omitempty"`
}

// DayEventItem 是带上来源插件名的一条记录；Source 由核心填写，插件不必设置。
type DayEventItem struct {
	DayEvent
	Source string `json:"source"`
}

// DaySnapshot 是 /api/day 的响应。
//
// Today 是服务端的本地自然日（YYYY-MM-DD）：界面用它决定日期上限、哪一天算
// 「今天」与「今天还没收束」，不拿浏览器所在的时区去猜——浏览器与服务器跨时区时
// 两边会各自认定今天是哪一天。
type DaySnapshot struct {
	Date      string         `json:"date"`
	Today     string         `json:"today"`
	Events    []DayEventItem `json:"events"`
	Truncated bool           `json:"truncated,omitempty"`
}

const (
	// maxDayEventsPerPlugin 是单个插件最多贡献几条；超出的丢掉并标记截断。
	maxDayEventsPerPlugin = 80
	// maxDayEventsTotal 是整页最多几条。
	maxDayEventsTotal = 200
	// maxDayEventBytesPerPlugin 是单个插件的字节上限，防止某个实现把整份文件倒出来。
	maxDayEventBytesPerPlugin = 32 << 10
	// maxDayTotalBytes 是整页的字节上限。
	maxDayTotalBytes = 128 << 10
)

// DayTimeline 汇总启用插件对某一天的记录。
//
// 与 State 一样：锁内只取插件实例，锁外再调插件代码；单个插件 panic 只少它那一段，
// 不影响整页。无时刻的条目（At 为零）排在最前，其余按时间升序；同一时刻保持
// 注册顺序与插件返回顺序。返回的 Ref 指针是副本，不改插件持有的数据。
func (m *Manager) DayTimeline(lang, date string) DaySnapshot {
	out := DaySnapshot{Date: date, Events: []DayEventItem{}}
	totalBytes := 0
	full := false

	for _, e := range enabledAs[DayTimelineReporter](m) {
		if full {
			break
		}
		var events []DayEvent
		q := DayQuery{Lang: lang, Date: date}
		safely(m.lang(), e.name, "DayEvents", func() { events = e.impl.DayEvents(q) })

		count, bytes := 0, 0
		for _, ev := range events {
			if strings.TrimSpace(ev.Text) == "" && strings.TrimSpace(ev.Detail) == "" {
				continue // 空条目没有可读信息，不占版面
			}
			if count >= maxDayEventsPerPlugin || len(out.Events) >= maxDayEventsTotal {
				out.Truncated = true
				break
			}
			n := dayEventSize(ev, e.name)
			if bytes+n > maxDayEventBytesPerPlugin {
				out.Truncated = true
				break
			}
			if totalBytes+n > maxDayTotalBytes {
				out.Truncated = true
				full = true
				break
			}
			if ev.Ref != nil {
				ref := *ev.Ref
				ev.Ref = &ref
			}
			out.Events = append(out.Events, DayEventItem{DayEvent: ev, Source: e.name})
			count++
			bytes += n
			totalBytes += n
		}
	}

	sort.SliceStable(out.Events, func(i, j int) bool {
		ai, aj := out.Events[i].At, out.Events[j].At
		zi, zj := ai.IsZero(), aj.IsZero()
		if zi != zj {
			return zi
		}
		if zi {
			return false
		}
		return ai.Before(aj)
	})
	return out
}

// dayEventSize 粗略估算一条记录的 UTF-8 字节数，只用于限幅，不做精确计量。
func dayEventSize(ev DayEvent, source string) int {
	n := len(ev.Kind) + len(ev.Text) + len(ev.Detail) + len(ev.Tone) + len(ev.Domain) + len(source)
	if ev.Ref != nil {
		n += len(ev.Ref.Section) + len(ev.Ref.Row)
	}
	return n
}
