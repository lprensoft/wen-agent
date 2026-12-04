package festival

// 节日与节气当天向 internal/cue 投一条开口理由，由心跳带进主动开口的轮次。
//
// 只报「值得现在说的事」，不报状态：今天的节日本来就在 TurnPrompt 每轮注入的
// 事实里，普通日子更不该投——重复报状态只是噪声。当天有节日或节气才投一次，
// 投过的落盘，重启不重投。

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"time"

	"wen/internal/atomicfile"
	"wen/internal/clock"
	"wen/internal/cue"
	"wen/internal/plugin"
	"wen/internal/prompt"
)

const (
	cueSource = "festival"
	// cuedFile 是去重记录。存「投递键 → 投递那一轮的日期」，剪枝用。
	cuedFile = "cued.json"
	// cuedKeepDays 是去重记录的保留天数。再久之前的键不会被重投，留着只占地方。
	cuedKeepDays = 14
)

// cueTodayExpireHour 是「今天」的理由在当天几点失效。过了这个点再说「今天是中秋」
// 已经不像此刻该说的话了。
const cueTodayExpireHour = 21

func todayKey(day string) string { return "festival|" + day + "|today" }

func tomorrowKey(day string) string { return "festival|" + day + "|tomorrow" }

// loop 是后台投递循环。
func (p *Plugin) loop(ctx context.Context) {
	defer p.wg.Done()
	t := time.NewTicker(cueTick)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			_ = p.RunBackground(ctx, p.nowTime())
		}
	}
}

// NextBackgroundAt 返回下一个投递时刻；已到期返回 now，没有安排返回 false。
// 它必须无副作用：只读配置、数据与去重记录。
func (p *Plugin) NextBackgroundAt(now time.Time) (time.Time, bool) {
	s := p.snapshot()
	if !s.cueEnabled {
		return time.Time{}, false
	}
	ds, err := calendar()
	if err != nil {
		return time.Time{}, false
	}
	today := dateOnly(now)
	var next time.Time
	consider := func(t time.Time) {
		if next.IsZero() || t.Before(next) {
			next = t
		}
	}

	if ev, ok := ds.eventsOn(today); ok && ev.hasEvent() &&
		!p.isCued(todayKey(dayKey(today))) && now.Before(todayExpire(now, s.cueHour)) {
		at := timeInDay(now, s.cueHour)
		if !at.After(now) {
			return now, true
		}
		consider(at)
	}

	tomorrow := today.AddDate(0, 0, 1)
	expire, ok := clock.FirstInstantOfDate(dayKey(tomorrow), now.Location())
	if ok {
		if ev, ok := ds.eventsOn(tomorrow); ok && ev.hasEvent() &&
			!p.isCued(tomorrowKey(dayKey(tomorrow))) && now.Before(expire) {
			at := timeInDay(now, s.tomorrowFrom)
			if !at.After(now) {
				return now, true
			}
			consider(at)
		}
	}
	return next, !next.IsZero()
}

// RunBackground 投递 now 时刻到期的理由；手动时间线下由评测调用。
func (p *Plugin) RunBackground(_ context.Context, now time.Time) error {
	s := p.snapshot()
	if !s.cueEnabled {
		return nil
	}
	ds, err := calendar()
	if err != nil {
		return nil
	}
	today := dateOnly(now)
	p.postDay(s, ds, now, today, todayKey(dayKey(today)), s.cueHour, todayExpire(now, s.cueHour), true)

	tomorrow := today.AddDate(0, 0, 1)
	if expire, ok := clock.FirstInstantOfDate(dayKey(tomorrow), now.Location()); ok {
		p.postDay(s, ds, now, tomorrow, tomorrowKey(dayKey(tomorrow)), s.tomorrowFrom, expire, false)
	}
	return nil
}

// postDay 在当天/明天的投递窗口里投一次理由，并把键记下来（投了或已错过都记）。
func (p *Plugin) postDay(s settings, ds *dataset, now, day time.Time, key string, startHour int, expire time.Time, isToday bool) {
	if p.isCued(key) {
		return
	}
	ev, ok := ds.eventsOn(day)
	if !ok || !ev.hasEvent() {
		return
	}
	if now.Before(timeInDay(now, startHour)) {
		return // 还没到投递的钟点
	}
	if !now.Before(expire) {
		p.markCued(key, dayKey(day)) // 过了有效期，错误已经错过，记下免得一直重试
		return
	}
	cue.Post(cue.Cue{
		Source: cueSource,
		Key:    key,
		Text:   cueText(s.lang, ev, isToday, s.injectLunar),
		Expire: expire,
	})
	p.markCued(key, dayKey(day))
}

// cueText 是开口理由的措辞。农历日期能给出时才附上。
func cueText(lang string, ev dayEvent, isToday, showLunar bool) string {
	names := strings.Join(eventNames(lang, ev), prompt.T(lang, "prompt.festival.join", "、"))
	lunar := ""
	if showLunar && ev.hasLunar {
		lunar = lunarText(lang, ev.lunar)
	}
	switch {
	case isToday && lunar != "":
		return prompt.Tf(lang, "prompt.festival.cue.today", "今天是%s（农历%s）。", names, lunar)
	case isToday:
		return prompt.Tf(lang, "prompt.festival.cue.today_plain", "今天是%s。", names)
	case lunar != "":
		return prompt.Tf(lang, "prompt.festival.cue.tomorrow", "明天是%s（农历%s）。", names, lunar)
	default:
		return prompt.Tf(lang, "prompt.festival.cue.tomorrow_plain", "明天是%s。", names)
	}
}

// dropPending 撤回今天与明天还没送达的理由。关掉 cue 时用：已经送达的收不回。
func (p *Plugin) dropPending(now time.Time) {
	today := dateOnly(now)
	cue.Drop(cueSource, todayKey(dayKey(today)))
	tomorrow := today.AddDate(0, 0, 1)
	cue.Drop(cueSource, tomorrowKey(dayKey(tomorrow)))
}

// todayExpire 返回今天理由的失效时刻。
//
// 默认到当天 21:00；投递钟点本身就在 21 点之后时，那条理由至少保留到次日零点，
// 否则配置成 21–23 点等于永远投不出去（到点即过期）。
func todayExpire(now time.Time, cueHour int) time.Time {
	if cueHour >= cueTodayExpireHour {
		tomorrow := dateOnly(now).AddDate(0, 0, 1)
		if t, ok := clock.FirstInstantOfDate(dayKey(tomorrow), now.Location()); ok {
			return t
		}
	}
	y, m, d := now.Date()
	return time.Date(y, m, d, cueTodayExpireHour, 0, 0, 0, now.Location())
}

// timeInDay 返回 now 所在日历日的某个钟点。
func timeInDay(now time.Time, hour int) time.Time {
	y, m, d := now.Date()
	return time.Date(y, m, d, hour, 0, 0, 0, now.Location())
}

// ---------- 去重记录 ----------

type cuedRecord struct {
	Cued map[string]string `json:"cued"`
}

// isCued 报告某个键是否已经投过。
func (p *Plugin) isCued(key string) bool {
	p.stateMu.Lock()
	defer p.stateMu.Unlock()
	_, ok := p.cued[key]
	return ok
}

// markCued 记下一个键并落盘。
func (p *Plugin) markCued(key, day string) {
	p.stateMu.Lock()
	if p.cued == nil {
		p.cued = map[string]string{}
	}
	p.cued[key] = day
	pruneCued(p.cued, day)
	p.stateMu.Unlock()
	p.saveState()
}

// pruneCued 丢掉保留期之外的记录。日期是 ISO 格式，字符串比较即时间先后。
func pruneCued(cued map[string]string, newest string) {
	cut, ok := parseDay(newest)
	if !ok {
		return
	}
	limit := addDays(cut, -cuedKeepDays).Format(dateLayout)
	for k, v := range cued {
		if v < limit {
			delete(cued, k)
		}
	}
}

// loadState 读回上次的去重记录。没有持久化目录时保留内存里已有的那份。
func (p *Plugin) loadState() {
	dir, ok := p.stateAvailable()
	if !ok {
		return
	}
	b, err := os.ReadFile(filepath.Join(dir, cuedFile))
	if err != nil {
		if !os.IsNotExist(err) {
			p.noteStateError(err)
		}
		return
	}
	var rec cuedRecord
	if err := json.Unmarshal(b, &rec); err != nil {
		p.noteStateError(err)
		return
	}
	if rec.Cued == nil {
		return
	}
	p.stateMu.Lock()
	p.cued = rec.Cued
	p.stateMu.Unlock()
}

// saveState 把去重记录落盘。没有持久化目录时什么都不做。
func (p *Plugin) saveState() {
	dir, ok := p.stateAvailable()
	if !ok {
		return
	}
	p.stateMu.Lock()
	snapshot := make(map[string]string, len(p.cued))
	for k, v := range p.cued {
		snapshot[k] = v
	}
	p.stateMu.Unlock()

	b, err := json.MarshalIndent(cuedRecord{Cued: snapshot}, "", " ")
	if err != nil {
		p.noteStateError(err)
		return
	}
	if err := atomicfile.WriteFile(filepath.Join(dir, cuedFile), append(b, '\n'), 0o600); err != nil {
		p.noteStateError(err)
	}
}

var _ plugin.BackgroundWorker = (*Plugin)(nil)
