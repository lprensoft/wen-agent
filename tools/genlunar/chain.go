package main

import (
	"fmt"
	"math"
)

// TermLon 是 24 节气在一个公历年里的先后顺序对应的太阳视黄经（度）。
var TermLon = [24]float64{
	285, 300, 315, 330, 345, 0, 15, 30, 45, 60, 75, 90,
	105, 120, 135, 150, 165, 180, 195, 210, 225, 240, 255, 270,
}

// TermEvent 是一个节气：所在公历年、年内序号、太阳视黄经、力学时儒略日、北京日期。
type TermEvent struct {
	Year, Idx int
	Lon       float64
	JTT       float64
	BJ        string
}

func (e *Earth) termF(jde, target float64) float64 {
	return mod360(e.SunLon(jde)-target+180.0) - 180.0
}

func (e *Earth) nmF(jde float64) float64 {
	return mod360(MoonLon(jde)-e.SunLon(jde)+180.0) - 180.0
}

// findRoot 从 t 起向前找 f 的零点。
//
// 只认「负变正且跳变小于 90°」的变号：望与背点处黄经差会从 +180 跳到 -180，
// 那是跳变不是零点，不排除就会把望当成朔。
func findRoot(f func(float64) float64, t float64) (float64, error) {
	a, fa := t, f(t)
	var b, fb float64
	found := false
	for i := 0; i < 600; i++ {
		b = a + 0.5
		fb = f(b)
		if fa < 0 && fb >= 0 && fb-fa < 90 {
			found = true
			break
		}
		a, fa = b, fb
	}
	if !found {
		return 0, fmt.Errorf("从 %v 起找不到零点", t)
	}
	// 区间 0.5 天，二分 22 次，分辨率约 0.01 秒。
	for i := 0; i < 22; i++ {
		m := (a + b) / 2
		fm := f(m)
		if fm < 0 {
			a, fa = m, fm
		} else {
			b, fb = m, fm
		}
	}
	r := (a + b) / 2
	if math.Abs(f(r)) > 1e-6 {
		return 0, fmt.Errorf("零点 %v 处残差 %v 过大", r, f(r))
	}
	return r, nil
}

// Terms 逐年推算 24 节气，从 1900 年小寒起顺推。
func (e *Earth) Terms(lastYear int) ([]TermEvent, error) {
	cur, err := findRoot(func(t float64) float64 { return e.termF(t, TermLon[0]) }, YMDToJD(1899, 12, 20))
	if err != nil {
		return nil, err
	}
	var out []TermEvent
	for year := 1900; year <= lastYear+1; year++ {
		for i := 0; i < 24; i++ {
			if !(year == 1900 && i == 0) {
				cur, err = findRoot(func(t float64) float64 { return e.termF(t, TermLon[i]) }, cur+14.0)
				if err != nil {
					return nil, fmt.Errorf("%d 年第 %d 个节气: %w", year, i, err)
				}
			}
			out = append(out, TermEvent{Year: year, Idx: i, Lon: TermLon[i], JTT: cur, BJ: BJDate(cur)})
		}
	}
	return out, nil
}

// NewMoons 顺推全部朔，直到北京日期晚于 limit。
func (e *Earth) NewMoons(limit string) ([]float64, error) {
	cur, err := findRoot(e.nmF, YMDToJD(1900, 10, 1))
	if err != nil {
		return nil, err
	}
	out := []float64{cur}
	for {
		cur, err = findRoot(e.nmF, cur+28.0)
		if err != nil {
			return nil, err
		}
		out = append(out, cur)
		if BJDate(cur) > limit {
			break
		}
	}
	return out, nil
}
