package main

import "math"

// DeltaT 返回 ΔT = TT - UT（秒），用 NASA 公布的 Espenak-Meeus 多项式：
// https://eclipse.gsfc.nasa.gov/LEcat5/deltatpoly.html
//
// year、month 取自公历；多项式的自变量是年中的位置 y = year + (month-0.5)/12，
// 分段则按整数年判断。
func DeltaT(year, month int) float64 {
	y := float64(year) + (float64(month)-0.5)/12.0
	switch {
	case year < -500:
		u := (float64(year) - 1820.0) / 100.0
		return -20.0 + 32.0*u*u
	case year < 500:
		u := y / 100.0
		return 10583.6 + u*(-1014.41+u*(33.78311+u*(-5.952053+u*(-0.1798452+u*(0.022174192+0.0090316521*u)))))
	case year < 1600:
		u := (float64(year) - 1000.0) / 100.0
		return 1574.2 + u*(-556.01+u*(71.23472+u*(0.319781+u*(-0.8503463+u*(-0.005050998+0.0083572073*u)))))
	case year < 1700:
		t := y - 1600.0
		return 120.0 + t*(-0.9808+t*(-0.01532+t/7129.0))
	case year < 1800:
		t := y - 1700.0
		return 8.83 + t*(0.1603+t*(-0.0059285+t*(0.00013336-t/1174000.0)))
	case year < 1860:
		t := y - 1800.0
		return 13.72 + t*(-0.332447+t*(0.0068612+t*(0.0041116+t*(-0.00037436+t*(0.0000121272+t*(-0.0000001699+0.000000000875*t))))))
	case year < 1900:
		t := y - 1860.0
		return 7.62 + t*(0.5737+t*(-0.251754+t*(0.01680668+t*(-0.0004473624+t/233174.0))))
	case year < 1920:
		t := y - 1900.0
		return -2.79 + t*(1.494119+t*(-0.0598939+t*(0.0061966-0.000197*t)))
	case year < 1941:
		t := y - 1920.0
		return 21.20 + t*(0.84493+t*(-0.076100+0.0020936*t))
	case year < 1961:
		t := y - 1950.0
		return 29.07 + t*(0.407+t*(-1.0/233.0+t/2547.0))
	case year < 1986:
		t := y - 1975.0
		return 45.45 + t*(1.067+t*(-1.0/260.0-t/718.0))
	case year < 2005:
		t := y - 2000.0
		return 63.86 + t*(0.3345+t*(-0.060374+t*(0.0017275+t*(0.000651814+0.00002373599*t))))
	case year < 2050:
		t := y - 2000.0
		return 62.92 + t*(0.32217+0.005589*t)
	case year < 2150:
		u := (y - 1820.0) / 100.0
		return -20.0 + 32.0*u*u - 0.5628*(2150.0-y)
	default:
		u := (float64(year) - 1820.0) / 100.0
		return -20.0 + 32.0*u*u
	}
}

// mod360 把角度折回 [0, 360)。
func mod360(x float64) float64 {
	x = math.Mod(x, 360.0)
	if x < 0 {
		x += 360.0
	}
	return x
}
