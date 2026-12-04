// genlunar 从香港天文台的《公历与农历日期对照表》生成 festival 插件使用的
// 农历与节气数据表。
//
// 每年一份文本表，地址形如：
//
//	https://www.hko.gov.hk/en/gts/time/calendar/text/files/T2025e.txt
//
// 生成结果写进 internal/plugin/builtin/festival/data/calendar.json，随代码提交；
// 运行时不联网，也不依赖任何历法库。
//
// 用法（在仓库根目录）：
//
//	cd tools/genlunar && go run . ../../internal/plugin/builtin/festival/data/calendar.json
//
// 生成器只在这一步联网。数据里的每一个月初、闰月与 24 节气都直接取自天文台原表，
// 不再经过算法推算。
package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	firstYear = 1901
	lastYear  = 2100
)

func yearURL(y int) string {
	return fmt.Sprintf("https://www.hko.gov.hk/en/gts/time/calendar/text/files/T%de.txt", y)
}

// termNamesZH 是 24 节气在一个公历年里的先后顺序。
var termNamesZH = []string{
	"小寒", "大寒", "立春", "雨水", "惊蛰", "春分",
	"清明", "谷雨", "立夏", "小满", "芒种", "夏至",
	"小暑", "大暑", "立秋", "处暑", "白露", "秋分",
	"寒露", "霜降", "立冬", "小雪", "大雪", "冬至",
}

// termEN 是天文台英文表里的节气名。与 termNamesZH 一一对应。
var termEN = map[string]string{
	"Moderate Cold":    "小寒",
	"Severe Cold":      "大寒",
	"Spring Commences": "立春",
	"Spring Showers":   "雨水",
	"Insects Waken":    "惊蛰",
	"Vernal Equinox":   "春分",
	"Bright & Clear":   "清明",
	"Corn Rain":        "谷雨",
	"Summer Commences": "立夏",
	"Corn Forms":       "小满",
	"Corn on Ear":      "芒种",
	"Summer Solstice":  "夏至",
	"Moderate Heat":    "小暑",
	"Great Heat":       "大暑",
	"Autumn Commences": "立秋",
	"End of Heat":      "处暑",
	"White Dew":        "白露",
	"Autumnal Equinox": "秋分",
	"Cold Dew":         "寒露",
	"Frost":            "霜降",
	"Winter Commences": "立冬",
	"Light Snow":       "小雪",
	"Heavy Snow":       "大雪",
	"Winter Solstice":  "冬至",
}

type monthRecord struct {
	Date    string `json:"d"`
	Month   int    `json:"m"`
	Leap    int    `json:"l"` // 0/1
	Days    int    `json:"n"`
	Partial int    `json:"p"` // 覆盖范围末端那个月，天数只到范围末尾
}

type dataset struct {
	Source    string            `json:"source"`
	License   string            `json:"license"`
	Generated string            `json:"generated"`
	Coverage  [2]string         `json:"coverage"`
	Months    []monthRecord     `json:"months"`
	Terms     map[string]string `json:"terms"`
}

// dayLine 是原表里的一行：日期、农历日（月初时为 0）、月初的月号。
type dayLine struct {
	date  time.Time
	lunar int // 农历日；月初那一行也为 1
	month int // 0 表示不是月初
	term  string
}

func main() {
	if len(os.Args) != 2 {
		fmt.Fprintln(os.Stderr, "用法: go run . <输出路径>")
		os.Exit(2)
	}

	lines, err := fetchAll(firstYear, lastYear)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}

	records, terms, err := build(lines)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}

	ds := dataset{
		Source:    "Hong Kong Observatory, Gregorian-Lunar Calendar Conversion Tables, https://www.hko.gov.hk/en/gts/time/conversion.htm",
		License:   "The dates are objective calendar facts. This table is our own encoding, generated directly from the Hong Kong Observatory's public conversion tables; HKO's own files are not redistributed and remain subject to the HKO Intellectual Property Rights Notice.",
		Generated: "2026-12-04",
		Coverage:  [2]string{"1901-01-01", "2100-12-31"},
		Months:    records,
		Terms:     terms,
	}
	out, err := json.MarshalIndent(ds, "", " ")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	if err := os.WriteFile(os.Args[1], append(out, '\n'), 0o644); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	fmt.Printf("写入 %s：%d 个月、%d 年的节气\n", os.Args[1], len(records), len(terms))
}

// fetchAll 并发下载全部年份的文本表。
func fetchAll(from, to int) (map[int]string, error) {
	client := &http.Client{Timeout: 40 * time.Second}
	out := map[int]string{}
	var mu sync.Mutex
	var firstErr error
	sem := make(chan struct{}, 6)
	var wg sync.WaitGroup
	for y := from; y <= to; y++ {
		wg.Add(1)
		go func(y int) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			body, err := fetch(client, yearURL(y))
			mu.Lock()
			defer mu.Unlock()
			if err != nil && firstErr == nil {
				firstErr = fmt.Errorf("%d 年: %w", y, err)
			}
			out[y] = body
		}(y)
	}
	wg.Wait()
	if firstErr != nil {
		return nil, firstErr
	}
	return out, nil
}

func fetch(client *http.Client, url string) (string, error) {
	var last error
	for i := 0; i < 5; i++ {
		req, err := http.NewRequest(http.MethodGet, url, nil)
		if err != nil {
			return "", err
		}
		req.Header.Set("User-Agent", "wen-festival-generator")
		resp, err := client.Do(req)
		if err != nil {
			last = err
			time.Sleep(time.Duration(i+1) * time.Second)
			continue
		}
		body, err := io.ReadAll(resp.Body)
		resp.Body.Close()
		if err != nil || resp.StatusCode != http.StatusOK {
			last = fmt.Errorf("HTTP %d: %w", resp.StatusCode, err)
			time.Sleep(time.Duration(i+1) * time.Second)
			continue
		}
		if !strings.Contains(string(body), "Gregorian-Lunar Calendar Conversion Table") {
			last = fmt.Errorf("返回的不是对照表（可能超出可查范围）")
			time.Sleep(time.Duration(i+1) * time.Second)
			continue
		}
		return string(body), nil
	}
	return "", last
}

// build 把逐年文本解析成月初记录与节气表。
func build(files map[int]string) ([]monthRecord, map[string]string, error) {
	var all []dayLine
	for y := firstYear; y <= lastYear; y++ {
		lines, err := parseYear(y, files[y])
		if err != nil {
			return nil, nil, err
		}
		all = append(all, lines...)
	}
	sort.Slice(all, func(i, j int) bool { return all[i].date.Before(all[j].date) })

	// 第一条记录补上 1900 年的腊月：原表从 1901-01-01 开始，那天是农历十一月的
	// 某一天，往前推就能得到该月的初一。1901 年月首行必定是十二月初一。
	first := all[0]
	firstMonthStart := -1
	for _, l := range all {
		if l.month != 0 {
			firstMonthStart = l.month
			break
		}
	}
	if firstMonthStart <= 0 {
		return nil, nil, fmt.Errorf("1901 年没有找到月初")
	}
	if first.lunar < 1 {
		return nil, nil, fmt.Errorf("1901-01-01 的农历日异常: %d", first.lunar)
	}
	start := first.date.AddDate(0, 0, -(first.lunar - 1))
	if start.After(first.date) {
		return nil, nil, fmt.Errorf("推算 1900 年腊月初一失败")
	}

	var recs []monthRecord
	prevMonth := firstMonthStart - 1
	if prevMonth < 1 {
		prevMonth = 12
	}
	var prevStart time.Time
	var prevMonthNo int
	recs = append(recs, monthRecord{Date: start.Format("2006-01-02"), Month: prevMonth, Leap: 0, Days: 0})
	prevStart = start
	prevMonthNo = prevMonth

	for _, l := range all {
		if l.month == 0 {
			continue
		}
		// 同一个数字连着出现就是闰月（闰月跟在同名月之后）。
		leap := 0
		if l.month == prevMonthNo {
			leap = 1
		}
		days := int(l.date.Sub(prevStart).Hours() / 24)
		recs[len(recs)-1].Days = days
		recs = append(recs, monthRecord{Date: l.date.Format("2006-01-02"), Month: l.month, Leap: leap, Days: 0})
		prevStart, prevMonthNo = l.date, l.month
	}

	// 覆盖范围末端那个月：原表到 2100-12-31 为止，该月是否延续到 2101 年不得而知。
	// 只记到范围末尾，并标 partial，除夕判定据此跳过。
	end, _ := time.Parse("2006-01-02", "2100-12-31")
	last := &recs[len(recs)-1]
	last.Days = int(end.Sub(prevStart).Hours()/24) + 1
	last.Partial = 1

	// 逐日核对：原表每一天的农历日都必须与由月初推算出的日号一致。
	// 这是「逐日对照权威表」的校验步骤，月界或大小月解析错了会在这里当场失败。
	starts := make([]time.Time, len(recs))
	for i, r := range recs {
		starts[i] = mustDay(r.Date)
	}
	for _, l := range all {
		i := sort.Search(len(starts), func(i int) bool { return starts[i].After(l.date) }) - 1
		if i < 0 {
			continue
		}
		if off := int(l.date.Sub(starts[i]).Hours()/24) + 1; off != l.lunar {
			return nil, nil, fmt.Errorf("%s 原表记为农历 %d 日，按月初推算为 %d 日",
				l.date.Format("2006-01-02"), l.lunar, off)
		}
	}

	terms := map[string]string{}
	for y := firstYear; y <= lastYear; y++ {
		var got [24]string
		for _, l := range all {
			if l.date.Year() != y || l.term == "" {
				continue
			}
			idx := -1
			for i, n := range termNamesZH {
				if n == l.term {
					idx = i
					break
				}
			}
			if idx < 0 {
				return nil, nil, fmt.Errorf("%d 年出现未知节气 %q", y, l.term)
			}
			if got[idx] != "" {
				return nil, nil, fmt.Errorf("%d 年节气 %s 出现两次", y, l.term)
			}
			got[idx] = l.date.Format("01-02")
		}
		for i, n := range termNamesZH {
			if got[i] == "" {
				return nil, nil, fmt.Errorf("%d 年缺少节气 %s", y, n)
			}
		}
		terms[strconv.Itoa(y)] = strings.Join(got[:], ",")
	}

	// 自检：相邻月初的间隔必须等于前一个月的天数，且每月 29/30 天。
	for i := 0; i+1 < len(recs); i++ {
		days := int(mustDay(recs[i+1].Date).Sub(mustDay(recs[i].Date)).Hours() / 24)
		if recs[i].Days != days {
			return nil, nil, fmt.Errorf("%s 的天数 %d 与下一个月首 %s 不符（实际 %d）",
				recs[i].Date, recs[i].Days, recs[i+1].Date, days)
		}
		if days != 29 && days != 30 {
			return nil, nil, fmt.Errorf("%s 的月长 %d 天，不是 29 或 30", recs[i].Date, days)
		}
	}
	return recs, terms, nil
}

func mustDay(s string) time.Time {
	t, err := time.Parse("2006-01-02", s)
	if err != nil {
		panic(err)
	}
	return t
}

// parseYear 解析一年的原表。
func parseYear(year int, text string) ([]dayLine, error) {
	var out []dayLine
	for _, raw := range strings.Split(text, "\n") {
		line := strings.TrimSpace(raw)
		if line == "" || !strings.Contains(line, "/") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		date, err := time.Parse("2006/1/2", fields[0])
		if err != nil {
			continue // 表头等
		}
		l := dayLine{date: date, lunar: atoiSafe(fields[1])}
		if l.lunar == 0 {
			// 月初：形如 "1st Lunar Month" / "12th Lunar month"
			for i := 1; i < len(fields); i++ {
				if !strings.EqualFold(fields[i], "Lunar") {
					continue
				}
				n := ordinal(fields[i-1])
				if n < 1 || n > 12 {
					return nil, fmt.Errorf("%d 年的月号无法识别: %q", year, line)
				}
				l.month, l.lunar = n, 1
				break
			}
			if l.month == 0 {
				return nil, fmt.Errorf("%d 年有一行既不是农历日也不是月初: %q", year, line)
			}
		}
		for en, zh := range termEN {
			if strings.Contains(line, en) {
				if l.term != "" {
					return nil, fmt.Errorf("%d 年一行里出现两个节气: %q", year, line)
				}
				l.term = zh
			}
		}
		out = append(out, l)
	}
	if len(out) < 300 {
		return nil, fmt.Errorf("%d 年解析出的天数只有 %d，原表不完整", year, len(out))
	}
	return out, nil
}

func atoiSafe(s string) int {
	n, _ := strconv.Atoi(s)
	return n
}

// ordinal 把 "1st"/"12th" 换成数字。
func ordinal(s string) int {
	s = strings.ToLower(s)
	for _, suf := range []string{"st", "nd", "rd", "th"} {
		s = strings.TrimSuffix(s, suf)
	}
	return atoiSafe(s)
}
