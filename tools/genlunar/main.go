// genlunar 用公开星历推算农历与节气，生成 festival 插件使用的数据表。
//
// 太阳的视黄经来自 VSOP87 级数：地球的日心位置取自 data/vsop87D-earth.txt（系数
// 来自 astronomia 包，MIT），再经 FK5 修正、章动与光行差；月球的视黄经来自
// Meeus《Astronomical Algorithms》第 47 章，章动来自第 22 章，两者都取
// github.com/soniakeys/meeus/v3（MIT）。时刻按 NASA 的 Espenak-Meeus ΔT 多项式
// 换算成北京时间（UTC+8），再按北京日期定朔、节气与置闰——「这个月含不含中气」
// 「冬至落在哪个月」都只看日期，不看瞬时时刻。
//
// 生成结果写进 internal/plugin/builtin/festival/data/calendar.json，随代码提交；
// 运行时不联网，也不依赖任何历法库。
//
// 用法（在仓库根目录）：
//
//	cd tools/genlunar && go run . ../../internal/plugin/builtin/festival/data/calendar.json
//
// 生成器本身不联网：VSOP87 系数随代码提交。它也不再抓取任何第三方对照表——拿
// 天文台原表逐日核验是另一件事，由独立程序完成。
package main

import (
	"encoding/json"
	"fmt"
	"os"
	"time"
)

type monthRecord struct {
	Date    string `json:"d"`
	Month   int    `json:"m"`
	Leap    int    `json:"l"`
	Days    int    `json:"n"`
	Partial int    `json:"p"`
}

type dataset struct {
	Source    string            `json:"source"`
	License   string            `json:"license"`
	Generated string            `json:"generated"`
	Coverage  [2]string         `json:"coverage"`
	Months    []monthRecord     `json:"months"`
	Terms     map[string]string `json:"terms"`
}

func main() {
	if len(os.Args) != 2 {
		fmt.Fprintln(os.Stderr, "用法: go run . <输出路径>")
		os.Exit(2)
	}
	earth, err := LoadEarth()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	terms, err := earth.Terms(LastYear)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	newMoons, err := earth.NewMoons("2101-03-01")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	recs, termMap, err := Build(terms, newMoons)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	months := make([]monthRecord, len(recs))
	for i, r := range recs {
		months[i] = monthRecord{Date: r.Date, Month: r.Month, Leap: r.Leap, Days: r.Days, Partial: r.Partial}
	}
	ds := dataset{
		Source:    "Computed in-house from published ephemerides: the apparent geocentric ecliptic longitude of the Sun from the VSOP87 series of Bretagnon and Francou, and of the Moon from Meeus's ELP2000-based algorithms; instants are converted to Beijing time (UTC+8) with the Espenak-Meeus DeltaT polynomials.",
		License:   "The dates are objective calendar facts and this table is our own computation; no third-party calendar table is redistributed. The VSOP87 Earth coefficients come from the astronomia package (MIT).",
		Generated: time.Now().Format("2006-01-02"),
		Coverage:  [2]string{CoverFrom, CoverTo},
		Months:    months,
		Terms:     termMap,
	}
	f, err := os.Create(os.Args[1])
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	enc := json.NewEncoder(f)
	enc.SetIndent("", " ")
	if err := enc.Encode(ds); err != nil {
		f.Close()
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	if err := f.Close(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	fmt.Printf("写入 %s：%d 个月、%d 年的节气", os.Args[1], len(months), len(termMap))
	fmt.Println()
}
