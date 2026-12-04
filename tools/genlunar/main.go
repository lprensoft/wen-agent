// genlunar 生成 festival 插件使用的农历与节气数据表。
//
// 数据由 6tail/lunar-go（MIT，寿星天文历算法）计算，覆盖公历 1901-01-01 至
// 2100-12-31。生成结果写进 internal/plugin/builtin/festival/data/calendar.json，
// 随代码提交；运行时不依赖这个库。
//
// 用法（在仓库根目录）：
//
//	cd tools/genlunar && go run . ../../internal/plugin/builtin/festival/data/calendar.json
package main

import (
	"encoding/json"
	"fmt"
	"os"
	"sort"
	"strconv"
	"strings"

	"github.com/6tail/lunar-go/calendar"
)

const (
	firstLunarYear = 1900
	lastLunarYear  = 2101
	firstTermYear  = 1900
	lastTermYear   = 2101
)

// termNames 是 24 节气在一个公历年里的先后顺序。
var termNames = []string{
	"小寒", "大寒", "立春", "雨水", "惊蛰", "春分",
	"清明", "谷雨", "立夏", "小满", "芒种", "夏至",
	"小暑", "大暑", "立秋", "处暑", "白露", "秋分",
	"寒露", "霜降", "立冬", "小雪", "大雪", "冬至",
}

// termAlias 把库在跨年边界处使用的大写键换回规范节气名。
var termAlias = map[string]string{
	"DA_XUE":   "大雪",
	"DONG_ZHI": "冬至",
	"XIAO_HAN": "小寒",
	"DA_HAN":   "大寒",
	"LI_CHUN":  "立春",
	"YU_SHUI":  "雨水",
	"JING_ZHE": "惊蛰",
}

type lunarYear struct {
	Year  int    `json:"y"`
	Start string `json:"start"`
	Leap  int    `json:"leap"`
	Days  string `json:"days"`
}

type dataset struct {
	Source     string            `json:"source"`
	License    string            `json:"license"`
	Checked    string            `json:"checked_against"`
	Generated  string            `json:"generated"`
	Coverage   [2]string         `json:"coverage"`
	LunarYears []lunarYear       `json:"lunar_years"`
	Terms      map[string]string `json:"terms"`
}

func main() {
	if len(os.Args) != 2 {
		fmt.Fprintln(os.Stderr, "用法: go run . <输出路径>")
		os.Exit(2)
	}

	ds := dataset{
		Source:    "6tail/lunar-go v1.4.7 (MIT), ShouXing astronomical algorithm",
		License:   "MIT. The generated table may be used and redistributed under the MIT license.",
		Checked:   "Hong Kong Observatory Gregorian-Lunar Calendar Conversion Tables, https://www.hko.gov.hk/en/gts/time/conversion.htm",
		Generated: "2026-12-04",
		Coverage:  [2]string{"1901-01-01", "2100-12-31"},
		Terms:     map[string]string{},
	}

	for y := firstLunarYear; y <= lastLunarYear; y++ {
		ly := calendar.NewLunarYear(y)
		leap := ly.GetLeapMonth()
		var start string
		var days []string
		for e := ly.GetMonthsInYear().Front(); e != nil; e = e.Next() {
			m := e.Value.(*calendar.LunarMonth)
			s := calendar.NewSolarFromJulianDay(m.GetFirstJulianDay())
			if start == "" {
				start = fmt.Sprintf("%04d-%02d-%02d", s.GetYear(), s.GetMonth(), s.GetDay())
			}
			days = append(days, strconv.Itoa(m.GetDayCount()))
		}
		if start == "" || len(days) < 12 {
			fmt.Fprintf(os.Stderr, "农历年 %d 的数据不完整: start=%q months=%d\n", y, start, len(days))
			os.Exit(1)
		}
		ds.LunarYears = append(ds.LunarYears, lunarYear{
			Year: y, Start: start, Leap: leap, Days: strings.Join(days, ","),
		})
	}

	for y := firstTermYear; y <= lastTermYear; y++ {
		table := calendar.NewSolar(y, 6, 15, 12, 0, 0).GetLunar().GetJieQiTable()
		found := map[string]string{}
		for name := range termNamesSet() {
			found[name] = ""
		}
		for k, s := range table {
			if s.GetYear() != y {
				continue
			}
			// 跨年边界的几个节气在表里用大写别名表示，换回规范名
			if name, ok := termAlias[k]; ok {
				k = name
			}
			if _, ok := termNamesSet()[k]; !ok {
				continue
			}
			found[k] = fmt.Sprintf("%02d-%02d", s.GetMonth(), s.GetDay())
		}
		var out []string
		for _, name := range termNames {
			md := found[name]
			if md == "" {
				fmt.Fprintf(os.Stderr, "公历 %d 年缺少节气 %s\n", y, name)
				os.Exit(1)
			}
			out = append(out, md)
		}
		ds.Terms[strconv.Itoa(y)] = strings.Join(out, ",")
	}

	sort.Slice(ds.LunarYears, func(i, j int) bool { return ds.LunarYears[i].Year < ds.LunarYears[j].Year })

	data, err := json.MarshalIndent(ds, "", " ")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	if err := os.WriteFile(os.Args[1], append(data, '\n'), 0o644); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	fmt.Printf("写入 %s\n", os.Args[1])
}

func termNamesSet() map[string]struct{} {
	m := make(map[string]struct{}, len(termNames))
	for _, n := range termNames {
		m[n] = struct{}{}
	}
	return m
}
