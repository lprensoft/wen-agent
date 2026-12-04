package festival

// 农历、节气数据来自同目录 data/calendar.json，由 tools/genlunar 用公开星历推算
// （太阳走 VSOP87、月球走 Meeus 第 47 章）并按北京时间定日，随代码提交。运行时
// 不联网，也不依赖任何历法库。
//
// 数据覆盖公历 1901-01-01 至 2100-12-31；这个范围之外一律当作不知道——不注入、
// 不报错、不猜。这一点在 inRange 里统一判，调用方不必各自再判一次。

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

//go:embed data/calendar.json
var calendarJSON []byte

const dateLayout = "2006-01-02"

type monthJSON struct {
	Date    string `json:"d"`
	Month   int    `json:"m"`
	Leap    int    `json:"l"`
	Days    int    `json:"n"`
	Partial int    `json:"p"`
}

type rawData struct {
	Source    string            `json:"source"`
	License   string            `json:"license"`
	Generated string            `json:"generated"`
	Coverage  [2]string         `json:"coverage"`
	Months    []monthJSON       `json:"months"`
	Terms     map[string]string `json:"terms"`
}

// monthEntry 是一个农历月：从 start 起，共 days 天。
type monthEntry struct {
	start   time.Time
	month   int
	leap    bool
	days    int
	partial bool // 覆盖范围末端那个月，天数只记到范围末尾
}

type dataset struct {
	months   []monthEntry // 按 start 升序
	terms    map[int][24]string
	from, to time.Time
}

var (
	dataOnce sync.Once
	data     *dataset
	dataErr  error
)

// calendar 返回解析好的数据；解析失败时返回 nil 与错误。
// 数据是随二进制嵌入的，正常不会失败；失败时按「不知道」处理，不影响插件启用。
func calendar() (*dataset, error) {
	dataOnce.Do(func() {
		var raw rawData
		if err := json.Unmarshal(calendarJSON, &raw); err != nil {
			dataErr = err
			return
		}
		from, err := time.Parse(dateLayout, raw.Coverage[0])
		if err != nil {
			dataErr = err
			return
		}
		to, err := time.Parse(dateLayout, raw.Coverage[1])
		if err != nil {
			dataErr = err
			return
		}
		ds := &dataset{terms: map[int][24]string{}, from: from, to: to}
		for _, m := range raw.Months {
			start, err := time.Parse(dateLayout, m.Date)
			if err != nil {
				dataErr = err
				return
			}
			ds.months = append(ds.months, monthEntry{
				start: start, month: m.Month, leap: m.Leap != 0, days: m.Days, partial: m.Partial != 0,
			})
		}
		sort.Slice(ds.months, func(i, j int) bool { return ds.months[i].start.Before(ds.months[j].start) })
		for ys, line := range raw.Terms {
			year, err := strconv.Atoi(ys)
			if err != nil {
				dataErr = err
				return
			}
			parts := strings.Split(line, ",")
			if len(parts) != 24 {
				dataErr = fmt.Errorf("节气数据 %d 年有 %d 项，应为 24", year, len(parts))
				return
			}
			var arr [24]string
			copy(arr[:], parts)
			ds.terms[year] = arr
		}
		data = ds
	})
	return data, dataErr
}

// lunarDate 是一个公历日期对应的农历日期。
type lunarDate struct {
	month     int // 1-12
	day       int // 1-30
	leap      bool
	monthDays int  // 本月天数，判断除夕要用；末月只记到范围末尾
	partial   bool // 末月不完整，除夕判定跳过
}

// dateOnly 把时刻截成 UTC 的日历日，跨夏令时也不会把日期算错。
func dateOnly(t time.Time) time.Time {
	y, m, d := t.Date()
	return time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
}

// inRange 报告这一天是否在数据覆盖范围内。
func (ds *dataset) inRange(date time.Time) bool {
	d := dateOnly(date)
	return !d.Before(ds.from) && !d.After(ds.to)
}

// lookupLunar 把公历日期换成农历日期；越界或数据缺失时返回 false。
func (ds *dataset) lookupLunar(date time.Time) (lunarDate, bool) {
	d := dateOnly(date)
	if !ds.inRange(d) || len(ds.months) == 0 {
		return lunarDate{}, false
	}
	// 找最后一个初一不晚于 d 的月份
	i := sort.Search(len(ds.months), func(i int) bool { return ds.months[i].start.After(d) }) - 1
	if i < 0 {
		return lunarDate{}, false
	}
	m := ds.months[i]
	offset := int(d.Sub(m.start).Hours() / 24)
	if offset < 0 || (!m.partial && offset >= m.days) {
		return lunarDate{}, false
	}
	return lunarDate{
		month: m.month, day: offset + 1, leap: m.leap,
		monthDays: m.days, partial: m.partial,
	}, true
}

// lookupTerm 返回某一天的节气规范名（中文）；当天不是节气时返回空串。
func (ds *dataset) lookupTerm(date time.Time) string {
	d := dateOnly(date)
	if !ds.inRange(d) {
		return ""
	}
	terms, ok := ds.terms[d.Year()]
	if !ok {
		return ""
	}
	md := fmt.Sprintf("%02d-%02d", int(d.Month()), d.Day())
	for i, v := range terms {
		if v == md {
			return termNamesZH[i]
		}
	}
	return ""
}

// dayKey 是本地日历日的字符串形式。
func dayKey(t time.Time) string { return t.Format(dateLayout) }

// parseDay 解析一个本地日历日（只取年月日）。
func parseDay(s string) (time.Time, bool) {
	t, err := time.Parse(dateLayout, s)
	if err != nil {
		return time.Time{}, false
	}
	return t, true
}

// addDays 返回 d 之后 n 天的日历日（UTC 零点），不经过本地时区。
func addDays(d time.Time, n int) time.Time {
	return d.AddDate(0, 0, n)
}
