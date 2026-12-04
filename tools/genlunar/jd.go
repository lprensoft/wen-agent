package main

import (
	"fmt"
	"math"
	"strconv"
	"strings"
)

// YMDToJD 把公历日期换成儒略日（当日 0 时）。
func YMDToJD(y, m, d int) float64 {
	if m <= 2 {
		y--
		m += 12
	}
	a := y / 100
	b := 2 - a + a/4
	return math.Floor(365.25*float64(y+4716)) + math.Floor(30.6001*float64(m+1)) + float64(d) + float64(b) - 1524.5
}

// jdToYMD 把儒略日换成公历年、月、日（Meeus 的算法）。
func jdToYMD(jd float64) (int, int, int) {
	z := math.Floor(jd + 0.5)
	f := jd + 0.5 - z
	var a float64
	if z < 2299161 {
		a = z
	} else {
		alpha := math.Floor((z - 1867216.25) / 36524.25)
		a = z + 1 + alpha - math.Floor(alpha/4)
	}
	b := a + 1524
	c := math.Floor((b - 122.1) / 365.25)
	d := math.Floor(365.25 * c)
	e := math.Floor((b - d) / 30.6001)
	day := b - d - math.Floor(30.6001*e) + f
	month := int(e) - 1
	if e >= 14 {
		month = int(e) - 13
	}
	year := int(c) - 4716
	if month <= 2 {
		year = int(c) - 4715
	}
	return year, month, int(math.Floor(day))
}

// JDToDate 把儒略日换成 "YYYY-MM-DD"。
func JDToDate(jd float64) string {
	y, m, d := jdToYMD(jd)
	return fmt.Sprintf("%04d-%02d-%02d", y, m, d)
}

// DateToJD 把 "YYYY-MM-DD" 换成儒略日。
func DateToJD(s string) float64 {
	p := strings.Split(s, "-")
	y, _ := strconv.Atoi(p[0])
	m, _ := strconv.Atoi(p[1])
	d, _ := strconv.Atoi(p[2])
	return YMDToJD(y, m, d)
}

// AddDays 返回 s 之后 n 天的日期。
func AddDays(s string, n int) string { return JDToDate(DateToJD(s) + float64(n)) }

// DaysBetween 返回两个日期相差的天数（b 减 a）。
func DaysBetween(a, b string) int { return int(math.Round(DateToJD(b) - DateToJD(a))) }

// TTToBeijing 把力学时（TT）的儒略日换成北京时间的儒略日（UTC+8）。
//
// ΔT 按年、月取值，所以要迭代一次：先按 TT 的年、月估一个 UT，再按 UT 的
// 年、月取 ΔT 重算。
func TTToBeijing(jtt float64) float64 {
	y, m, _ := jdToYMD(jtt)
	ut := jtt - DeltaT(y, m)/86400.0
	y, m, _ = jdToYMD(ut)
	ut = jtt - DeltaT(y, m)/86400.0
	return ut + 8.0/24.0
}

// BJDate 返回某个 TT 时刻落在北京时间的哪一天。
func BJDate(jtt float64) string { return JDToDate(TTToBeijing(jtt)) }
