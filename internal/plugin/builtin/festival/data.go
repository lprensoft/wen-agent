package festival

// 农历、节气数据来自同目录 data/calendar.json，由 tools/genlunar 生成，随代码提交。
//
// 数据由 6tail/lunar-go（MIT，寿星天文历算法）计算，覆盖公历 1901-01-01 至
// 2100-12-31；运行时不依赖该库。生成器与数据文件头都写明来源、覆盖范围与许可。
//
// 越界即沉默：超出覆盖范围的日期一律当作不知道，不注入、不报错、不猜。这一点在
// lookupLunar / lookupTerm 里统一判，调用方不必各自再判一次。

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

// lunarYear 是生成器写出的一条农历年记录。days 是各月的天数，按时间顺序排列，
// 闰月也在其中（位置由 leap 推出）。
type lunarYear struct {
	Year  int    `json:"y"`
	Start string `json:"start"`
	Leap  int    `json:"leap"`
	Days  string `json:"days"`
}

type rawData struct {
	Source     string            `json:"source"`
	Generated  string            `json:"generated"`
	Coverage   [2]string         `json:"coverage"`
	LunarYears []lunarYear       `json:"lunar_years"`
	Terms      map[string]string `json:"terms"`
}

type yearRecord struct {
	year  int
	start time.Time // UTC 零点，只用来做日期差
	leap  int
	days  []int
}

type dataset struct {
	years    []yearRecord // 按 start 升序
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
		for _, y := range raw.LunarYears {
			start, err := time.Parse(dateLayout, y.Start)
			if err != nil {
				dataErr = err
				return
			}
			parts := strings.Split(y.Days, ",")
			days := make([]int, 0, len(parts))
			for _, s := range parts {
				n, err := strconv.Atoi(s)
				if err != nil {
					dataErr = err
					return
				}
				days = append(days, n)
			}
			ds.years = append(ds.years, yearRecord{year: y.Year, start: start, leap: y.Leap, days: days})
		}
		sort.Slice(ds.years, func(i, j int) bool { return ds.years[i].start.Before(ds.years[j].start) })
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
	year      int // 农历年
	month     int // 1-12
	day       int // 1-30
	leap      bool
	monthDays int // 本月天数，判断除夕要用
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
	if !ds.inRange(d) || len(ds.years) == 0 {
		return lunarDate{}, false
	}
	// 找最后一个起始日不晚于 d 的农历年
	i := sort.Search(len(ds.years), func(i int) bool { return ds.years[i].start.After(d) }) - 1
	if i < 0 {
		return lunarDate{}, false
	}
	y := ds.years[i]
	offset := int(d.Sub(y.start).Hours() / 24)
	for idx, n := range y.days {
		if offset < n {
			month, leap := monthAtIndex(y.leap, idx)
			return lunarDate{
				year: y.year, month: month, day: offset + 1, leap: leap,
				monthDays: n,
			}, true
		}
		offset -= n
	}
	return lunarDate{}, false
}

// monthAtIndex 把年内的第 idx 个月（0 起，含闰月）换成月号与是否闰月。
func monthAtIndex(leap, idx int) (month int, isLeap bool) {
	if leap <= 0 {
		return idx + 1, false
	}
	switch {
	case idx < leap:
		return idx + 1, false
	case idx == leap:
		return leap, true
	default:
		return idx, false
	}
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
