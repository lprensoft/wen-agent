package main

import (
	"bufio"
	_ "embed"
	"fmt"
	"math"
	"strconv"
	"strings"

	"github.com/soniakeys/meeus/v3/moonposition"
	"github.com/soniakeys/meeus/v3/nutation"
)

//go:embed data/vsop87D-earth.txt
var vsop87EarthData string

// arcsec 是 1 角秒对应的弧度。
const arcsec = math.Pi / (180 * 3600)

// vsopTerm 是 VSOP87 级数里的一项：A*cos(B + C*tau)。
type vsopTerm struct{ a, b, c float64 }

// Earth 持有地球的 VSOP87D 级数，L、B、R 各按 tau 的 0..5 次幂分组。
type Earth struct{ l, b, r [6][]vsopTerm }

// LoadEarth 解析内嵌的 VSOP87D 地球系数。
func LoadEarth() (*Earth, error) {
	e := &Earth{}
	sc := bufio.NewScanner(strings.NewReader(vsop87EarthData))
	sc.Buffer(make([]byte, 0, 1<<20), 1<<20)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		f := strings.Fields(line)
		if len(f) != 5 {
			return nil, fmt.Errorf("VSOP87 数据行格式不对: %q", line)
		}
		pow, err := strconv.Atoi(f[1])
		if err != nil || pow < 0 || pow > 5 {
			return nil, fmt.Errorf("VSOP87 幂次无法识别: %q", line)
		}
		var t vsopTerm
		if t.a, err = strconv.ParseFloat(f[2], 64); err != nil {
			return nil, fmt.Errorf("VSOP87 系数无法识别: %q", line)
		}
		if t.b, err = strconv.ParseFloat(f[3], 64); err != nil {
			return nil, fmt.Errorf("VSOP87 系数无法识别: %q", line)
		}
		if t.c, err = strconv.ParseFloat(f[4], 64); err != nil {
			return nil, fmt.Errorf("VSOP87 系数无法识别: %q", line)
		}
		var dst *[6][]vsopTerm
		switch f[0] {
		case "L":
			dst = &e.l
		case "B":
			dst = &e.b
		case "R":
			dst = &e.r
		default:
			return nil, fmt.Errorf("VSOP87 变量名无法识别: %q", line)
		}
		dst[pow] = append(dst[pow], t)
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	if len(e.l[0]) == 0 || len(e.r[0]) == 0 {
		return nil, fmt.Errorf("VSOP87 地球系数缺失")
	}
	return e, nil
}

func sumTerms(ts []vsopTerm, tau float64) float64 {
	v := 0.0
	for _, t := range ts {
		v += t.a * math.Cos(t.b+t.c*tau)
	}
	return v
}

// horner 按 tau 的幂次把各级数合成一个值（VSOP87 的标准求法）。
func horner(g [6][]vsopTerm, tau float64) float64 {
	v := 0.0
	for i := 5; i >= 1; i-- {
		v = (v + sumTerms(g[i], tau)) * tau
	}
	return v + sumTerms(g[0], tau)
}

// heliocentric 返回地球的日心黄经、黄纬（弧度）与日地距离（AU），
// 参考系是当日平黄道与平春分点。
func (e *Earth) heliocentric(jde float64) (L, B, R float64) {
	tau := (jde - 2451545.0) / 365250.0
	return horner(e.l, tau), horner(e.b, tau), horner(e.r, tau)
}

// SunLon 返回太阳的地心视黄经（度，0..360），已含 FK5 修正、章动与光行差。
func (e *Earth) SunLon(jde float64) float64 {
	L, B, R := e.heliocentric(jde)
	// FK5 修正（Meeus 25.9）
	t := (jde - 2451545.0) / 36525.0
	lp := L - t*(1.397+0.00031*t)*math.Pi/180
	dL := -0.09033 + 0.03916*(math.Cos(lp)+math.Sin(lp))*math.Tan(B)
	L += dL * arcsec
	// 太阳的地心黄经 = 地球日心黄经 + 180°；再加章动与光行差（Meeus 25.10）
	dpsi, _ := nutation.Nutation(jde)
	lam := L + math.Pi + dpsi.Rad() - 20.4898*arcsec/R
	return mod360(lam * 180 / math.Pi)
}

// MoonLon 返回月球的地心视黄经（度，0..360），已含章动。
func MoonLon(jde float64) float64 {
	lam, _, _ := moonposition.Position(jde)
	dpsi, _ := nutation.Nutation(jde)
	return mod360((lam + dpsi).Rad() * 180 / math.Pi)
}
