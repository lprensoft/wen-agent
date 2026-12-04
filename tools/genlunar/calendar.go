package main

import (
	"fmt"
	"math"
	"strconv"
	"strings"
)

const (
	// FirstYear、LastYear 是数据覆盖的公历年范围。
	FirstYear = 1901
	LastYear  = 2100
	// CoverFrom、CoverTo 是数据覆盖的起止日期。
	CoverFrom = "1901-01-01"
	CoverTo   = "2100-12-31"
)

// MonthRecord 是一个农历月：从 Date 起共 Days 天。
type MonthRecord struct {
	Date    string
	Month   int
	Leap    int
	Days    int
	Partial int // 覆盖范围末端那个月，天数只记到范围末尾
}

type lunarMonth struct {
	start, end string
	hasZhongqi bool
	leap       bool
	num        int
}

// isZhongqi 报告这个黄经是不是中气（中气落在 30° 的整数倍上）。
func isZhongqi(lon float64) bool { return math.Mod(lon, 30.0) == 0 }

// Build 把节气与朔的瞬时时刻装配成农历月序列与逐年节气表。
func Build(terms []TermEvent, newMoons []float64) ([]MonthRecord, map[string]string, error) {
	nmDates := make([]string, len(newMoons))
	for i, j := range newMoons {
		nmDates[i] = BJDate(j)
	}
	months := make([]lunarMonth, 0, len(nmDates)-1)
	starts := make([]float64, 0, len(nmDates)-1)
	for i := 0; i+1 < len(nmDates); i++ {
		months = append(months, lunarMonth{start: nmDates[i], end: AddDays(nmDates[i+1], -1)})
		starts = append(starts, DateToJD(nmDates[i]))
	}

	// 某一天落在哪个月：最后一个初一不晚于它的月。
	monthIndexOf := func(bjd string) int {
		j := DateToJD(bjd)
		lo, hi := 0, len(starts)-1
		for lo < hi {
			mid := (lo + hi + 1) / 2
			if starts[mid] <= j {
				lo = mid
			} else {
				hi = mid - 1
			}
		}
		return lo
	}

	// 中气按北京日期落进哪个月，这个月就含不含中气。
	for _, t := range terms {
		if isZhongqi(t.Lon) {
			months[monthIndexOf(t.BJ)].hasZhongqi = true
		}
	}

	// 冬至所在月的下标。
	var dongzhi []int
	for year := 1900; year <= LastYear+1; year++ {
		for _, t := range terms {
			if t.Year == year && t.Idx == 23 {
				dongzhi = append(dongzhi, monthIndexOf(t.BJ))
				break
			}
		}
	}
	if len(dongzhi) < 2 {
		return nil, nil, fmt.Errorf("冬至月不足两处，无法定闰")
	}

	// 相邻两个冬至月之间满 13 个月就置闰：取其中第一个无中气的月。
	leapIdx := map[int]bool{}
	for i := 0; i+1 < len(dongzhi); i++ {
		a, b := dongzhi[i], dongzhi[i+1]
		if b-a != 13 {
			continue
		}
		for k := a + 1; k < b; k++ {
			if !months[k].hasZhongqi {
				leapIdx[k] = true
				break
			}
		}
	}

	// 冬至月为十一月，逐月加一；闰月沿用前一月的月号。
	num := 11
	for k := dongzhi[0]; k < len(months); k++ {
		if leapIdx[k] {
			months[k].num = months[k-1].num
			months[k].leap = true
			continue
		}
		months[k].num = num
		num = num%12 + 1
	}

	var recs []MonthRecord
	for _, m := range months {
		if m.end < CoverFrom || m.start > CoverTo {
			continue
		}
		p := 0
		end := m.end
		if end > CoverTo {
			end = CoverTo
			p = 1
		}
		leap := 0
		if m.leap {
			leap = 1
		}
		recs = append(recs, MonthRecord{
			Date: m.start, Month: m.num, Leap: leap,
			Days: DaysBetween(m.start, end) + 1, Partial: p,
		})
	}
	if len(recs) == 0 {
		return nil, nil, fmt.Errorf("没有落在覆盖范围内的月份")
	}

	// 自检：相邻月初的间隔等于前一个月的天数，且每月 29 或 30 天。
	for i := 0; i+1 < len(recs); i++ {
		days := DaysBetween(recs[i].Date, recs[i+1].Date)
		if days != recs[i].Days {
			return nil, nil, fmt.Errorf("%s 的天数 %d 与下一个月首 %s 不符（实际 %d）",
				recs[i].Date, recs[i].Days, recs[i+1].Date, days)
		}
		if days != 29 && days != 30 {
			return nil, nil, fmt.Errorf("%s 的月长 %d 天，不是 29 或 30", recs[i].Date, days)
		}
	}
	if recs[len(recs)-1].Partial != 1 {
		return nil, nil, fmt.Errorf("末月应标记为不完整")
	}

	termMap := map[string]string{}
	for year := FirstYear; year <= LastYear; year++ {
		var got [24]string
		for _, t := range terms {
			if t.Year == year {
				got[t.Idx] = t.BJ[5:]
			}
		}
		for i, v := range got {
			if v == "" {
				return nil, nil, fmt.Errorf("%d 年缺少第 %d 个节气", year, i)
			}
		}
		termMap[strconv.Itoa(year)] = strings.Join(got[:], ",")
	}
	return recs, termMap, nil
}
