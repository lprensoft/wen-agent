package festival

import (
	"strings"
	"testing"
	"time"
	"unicode"

	"wen/internal/clock"
	"wen/internal/cue"
	"wen/internal/i18n"
	"wen/internal/plugin"
)

// 数据表由 tools/genlunar 用公开星历推算，不取自任何第三方对照表。下面的向量逐条拿
// 香港天文台《公历与农历日期对照表》（https://www.hko.gov.hk/en/gts/time/calendar/text/files/T<年份>e.txt）
// 独立核对过；与天文台不一致的那几处按算值保留，source 记为「算值」。

// 农历日期向量。每条都能在对应年份的对照表里逐日核对。
func TestLunarDates(t *testing.T) {
	ds, err := calendar()
	if err != nil {
		t.Fatalf("数据加载失败: %v", err)
	}
	cases := []struct {
		date       string
		month, day int
		leap       bool
		source     string
		note       string
	}{
		{"2025-01-29", 1, 1, false, "T2025e.txt", "春节（1 月）"},
		{"2024-02-10", 1, 1, false, "T2024e.txt", "春节（2 月）"},
		{"2023-01-22", 1, 1, false, "T2023e.txt", "春节（1 月）"},
		{"2020-01-25", 1, 1, false, "T2020e.txt", "闰四月年"},
		{"2020-05-23", 4, 1, true, "T2020e.txt", "闰四月初一"},
		{"2025-07-25", 6, 1, true, "T2025e.txt", "闰六月初一"},
		{"2025-07-28", 6, 4, true, "T2025e.txt", "闰六月初四"},
		{"2024-02-09", 12, 30, false, "T2024e.txt", "除夕，腊月大月"},
		{"2025-01-28", 12, 29, false, "T2025e.txt", "除夕，腊月小月"},
		{"2025-01-01", 12, 2, false, "T2025e.txt", "跨年仍在腊月"},
		{"2024-02-29", 1, 20, false, "T2024e.txt", "闰年 2 月 29 日"},
		{"2057-09-28", 9, 1, false, "T2057e.txt", "八月只有 29 天，九月初一"},
		{"1901-01-01", 11, 11, false, "T1901e.txt", "覆盖范围首日，农历十一月十一"},
		{"2100-12-31", 12, 1, false, "T2100e.txt", "覆盖范围末日，腊月初一"},
	}
	for _, c := range cases {
		d, ok := parseDay(c.date)
		if !ok {
			t.Fatalf("日期 %q 解析失败", c.date)
		}
		got, ok := ds.lookupLunar(d)
		if !ok {
			t.Fatalf("%s（%s）没有农历数据", c.date, c.note)
		}
		if got.month != c.month || got.day != c.day || got.leap != c.leap {
			t.Errorf("%s（%s）: got %d/%d leap=%v，期望 %d/%d leap=%v；来源 %s",
				c.date, c.note, got.month, got.day, got.leap, c.month, c.day, c.leap, c.source)
		}
	}
}

// 节气向量，核对来源同上（表内以节气英文名标出当天）。
func TestSolarTerms(t *testing.T) {
	ds, err := calendar()
	if err != nil {
		t.Fatalf("数据加载失败: %v", err)
	}
	cases := []struct {
		date, term, source string
	}{
		{"2025-01-05", "小寒", "T2025e.txt"},
		{"2025-02-03", "立春", "T2025e.txt"},
		{"2025-04-04", "清明", "T2025e.txt"},
		{"2025-12-21", "冬至", "T2025e.txt"},
		{"2023-03-06", "惊蛰", "T2023e.txt"},
		{"2024-02-04", "立春", "T2024e.txt"},
		{"1912-11-22", "小雪", "算值，天文台记 11-23"},
		{"1917-12-08", "大雪", "算值，天文台记 12-07"},
		{"1928-06-22", "夏至", "算值，天文台记 06-21"},
	}
	for _, c := range cases {
		d, _ := parseDay(c.date)
		if got := ds.lookupTerm(d); got != c.term {
			t.Errorf("%s 节气 = %q，期望 %q；来源 %s", c.date, got, c.term, c.source)
		}
	}
}

func TestFestivals(t *testing.T) {
	ds, err := calendar()
	if err != nil {
		t.Fatalf("数据加载失败: %v", err)
	}
	cases := []struct {
		date, festival, term string
	}{
		{"2025-01-29", festSpring, ""},
		{"2025-01-28", festEve, ""},
		{"2025-10-06", festMidAutumn, ""},
		{"2025-05-31", festDragonBoat, ""}, // 农历五月初五
		{"2025-04-04", "", "清明"},           // 清明只报一次
		{"2025-05-11", festMothersDay, ""}, // 五月第二个周日
		{"2025-06-15", festFathersDay, ""}, // 六月第三个周日
		{"2025-10-01", festNationalDay, ""},
		{"2025-10-07", "", ""},            // 普通日子
		{"2057-10-06", festChongyang, ""}, // 九月初九，随九月初一对齐
	}
	for _, c := range cases {
		d, _ := parseDay(c.date)
		ev, ok := ds.eventsOn(d)
		if !ok {
			t.Fatalf("%s 超出覆盖范围", c.date)
		}
		if ev.festival != c.festival || ev.term != c.term {
			t.Errorf("%s = 节日 %q / 节气 %q，期望 %q / %q",
				c.date, ev.festival, ev.term, c.festival, c.term)
		}
		if ev.term == "清明" && ev.festival != "" {
			t.Errorf("%s 的清明重复报成了节日", c.date)
		}
	}
}

// 越界年份一律当作不知道：不注入、不报错、不 panic。
func TestOutOfRange(t *testing.T) {
	ds, err := calendar()
	if err != nil {
		t.Fatalf("数据加载失败: %v", err)
	}
	for _, s := range []string{"1900-12-31", "2101-01-01"} {
		d, _ := parseDay(s)
		if _, ok := ds.eventsOn(d); ok {
			t.Errorf("%s 不应有数据", s)
		}
	}
	p := newTestPlugin(t, mustTime("2025-10-06", 10), nil, t.TempDir(), "", true)
	p.clock = clock.NewManual(mustTime("1900-12-31", 10))
	if got, _ := p.TurnPrompt(t.Context(), plugin.TurnEvent{}); got != "" {
		t.Errorf("越界年份注入了 %q", got)
	}
	if got := p.DayFacts("1900-12-31"); got != nil {
		t.Errorf("越界年份 DayFacts = %v，期望 nil", got)
	}
}

func TestTurnPromptLines(t *testing.T) {
	dir := t.TempDir()
	p := newTestPlugin(t, mustTime("2025-10-06", 10), nil, dir, "", true)
	got, err := p.TurnPrompt(t.Context(), plugin.TurnEvent{})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{stateHeaderZH, "农历：八月十五", "节日：中秋"} {
		if !strings.Contains(got, want) {
			t.Errorf("注入里缺少 %q：\n%s", want, got)
		}
	}
	if strings.Contains(got, "节气：") {
		t.Errorf("中秋当天不该有节气行：\n%s", got)
	}
	if len(got) > injectBudget {
		t.Errorf("注入 %d 字节，超过 %d", len(got), injectBudget)
	}

	// 闰月标注
	p2 := newTestPlugin(t, mustTime("2025-07-28", 10), nil, t.TempDir(), "", true)
	got2, _ := p2.TurnPrompt(t.Context(), plugin.TurnEvent{})
	if !strings.Contains(got2, "农历：闰六月初四") {
		t.Errorf("闰月没有标出来：\n%s", got2)
	}

	// 关掉农历后整行不出现，节日仍在
	p3 := newTestPlugin(t, mustTime("2025-10-06", 10), map[string]any{"lunar": false}, t.TempDir(), "", true)
	got3, _ := p3.TurnPrompt(t.Context(), plugin.TurnEvent{})
	if strings.Contains(got3, "农历") {
		t.Errorf("lunar 关闭后仍有农历行：\n%s", got3)
	}
	if !strings.Contains(got3, "节日：中秋") {
		t.Errorf("lunar 关闭后节日行应保留：\n%s", got3)
	}

	// 明天的行只在傍晚之后出现
	p4 := newTestPlugin(t, mustTime("2025-10-05", 10), nil, t.TempDir(), "", true)
	got4, _ := p4.TurnPrompt(t.Context(), plugin.TurnEvent{})
	if strings.Contains(got4, "明天：") {
		t.Errorf("上午不该看到明天：\n%s", got4)
	}
	p4.clock = clock.NewManual(mustTime("2025-10-05", 19))
	got5, _ := p4.TurnPrompt(t.Context(), plugin.TurnEvent{})
	if !strings.Contains(got5, "明天：中秋") {
		t.Errorf("傍晚应看到明天中秋：\n%s", got5)
	}
}

func TestDayFacts(t *testing.T) {
	p := newTestPlugin(t, mustTime("2025-10-06", 10), nil, t.TempDir(), "", true)
	if got := p.DayFacts("2025-10-06"); len(got) != 1 || got[0] != "节日：中秋（农历八月十五）" {
		t.Errorf("节日那天 = %v", got)
	}
	if got := p.DayFacts("2025-04-04"); len(got) != 1 || got[0] != "节气：清明" {
		t.Errorf("节气那天 = %v", got)
	}
	if got := p.DayFacts("2025-10-07"); got != nil {
		t.Errorf("普通日子 = %v，期望 nil", got)
	}
	if got := p.DayFacts("不是日期"); got != nil {
		t.Errorf("非法日期 = %v，期望 nil", got)
	}
}

func TestCuePostedOnceAndPersists(t *testing.T) {
	cue.Reset()
	dir := t.TempDir()
	now := mustTime("2025-10-06", 9)
	p := newTestPlugin(t, now, nil, dir, "", true)

	if err := p.RunBackground(t.Context(), now); err != nil {
		t.Fatal(err)
	}
	got := cue.Take(now)
	if len(got) != 1 {
		t.Fatalf("应投递一条理由，实际 %d 条", len(got))
	}
	c := got[0]
	if c.Source != cueSource || c.Domain != "" {
		t.Errorf("Source/Domain = %q/%q", c.Source, c.Domain)
	}
	if c.Key != "festival|2025-10-06|today" {
		t.Errorf("Key = %q", c.Key)
	}
	if want := time.Date(2025, 10, 6, 21, 0, 0, 0, now.Location()); !c.Expire.Equal(want) {
		t.Errorf("Expire = %v，期望 %v", c.Expire, want)
	}
	if !strings.Contains(c.Text, "中秋") {
		t.Errorf("理由文本 = %q", c.Text)
	}

	// 同一天再跑一次不重投
	_ = p.RunBackground(t.Context(), now.Add(time.Hour))
	if got := cue.Take(now.Add(time.Hour)); len(got) != 0 {
		t.Errorf("同一天重复投递了 %v", got)
	}

	// 模拟重启：新实例读同一个目录，也不重投
	p2 := newTestPlugin(t, now, nil, dir, "", true)
	_ = p2.RunBackground(t.Context(), now)
	if got := cue.Take(now); len(got) != 0 {
		t.Errorf("重启后重复投递了 %v", got)
	}
}

func TestLateCueHour(t *testing.T) {
	cue.Reset()
	now := mustTime("2025-10-06", 22)
	p := newTestPlugin(t, now, map[string]any{"cue_hour": 22}, t.TempDir(), "", true)
	at := now.Add(30 * time.Minute)
	_ = p.RunBackground(t.Context(), at)
	got := cue.Take(at)
	if len(got) != 1 {
		t.Fatalf("22 点投递的理由 = %v", got)
	}
	want := time.Date(2025, 10, 7, 0, 0, 0, 0, now.Location())
	if !got[0].Expire.Equal(want) {
		t.Errorf("22 点投的理由应在次日零点失效，实际 %v", got[0].Expire)
	}
}

func TestCueOrdinaryDay(t *testing.T) {
	cue.Reset()
	now := mustTime("2025-10-09", 9)
	p := newTestPlugin(t, now, nil, t.TempDir(), "", true)
	_ = p.RunBackground(t.Context(), now)
	if got := cue.Take(now); len(got) != 0 {
		t.Errorf("普通日子投递了 %v", got)
	}
	if _, ok := p.NextBackgroundAt(now); ok {
		t.Errorf("普通日子不该有后台安排")
	}
}

func TestCueDisabledAndDrop(t *testing.T) {
	cue.Reset()
	now := mustTime("2025-10-06", 9)
	key := todayKey("2025-10-06")
	cue.Post(cue.Cue{Source: cueSource, Key: key, Text: "未送达的一条", Expire: now.Add(time.Hour)})

	p := newTestPlugin(t, now, map[string]any{"cue": false}, t.TempDir(), "", true)
	if cue.Pending(now) {
		t.Errorf("关掉 cue 后未送达的理由应被撤回")
	}
	_ = p.RunBackground(t.Context(), now)
	if got := cue.Take(now); len(got) != 0 {
		t.Errorf("关掉 cue 仍投递了 %v", got)
	}
}

func TestTomorrowCue(t *testing.T) {
	cue.Reset()
	now := mustTime("2025-10-05", 18)
	p := newTestPlugin(t, now, nil, t.TempDir(), "", true)
	_ = p.RunBackground(t.Context(), now)
	got := cue.Take(now)
	if len(got) != 1 || got[0].Key != "festival|2025-10-06|tomorrow" {
		t.Fatalf("明天的理由 = %v", got)
	}
	if want := time.Date(2025, 10, 6, 0, 0, 0, 0, now.Location()); !got[0].Expire.Equal(want) {
		t.Errorf("明天的理由应在次日零点失效，实际 %v", got[0].Expire)
	}
}

func TestManualTimeAndSchedule(t *testing.T) {
	cue.Reset()
	now := mustTime("2025-10-06", 7)
	p := newTestPlugin(t, now, nil, t.TempDir(), "", true)
	if p.cancel != nil {
		t.Errorf("ManualTime 下不该启动循环")
	}
	// 无副作用：连查两次都不投递
	for i := 0; i < 2; i++ {
		at, ok := p.NextBackgroundAt(now)
		if !ok || !at.Equal(mustTime("2025-10-06", 8)) {
			t.Errorf("下一投递时刻 = %v,%v，期望当天 8 点", at, ok)
		}
		if cue.Pending(now) {
			t.Errorf("NextBackgroundAt 不应投递理由")
		}
	}
	// 到点后 RunBackground 才能真正投出去
	_ = p.RunBackground(t.Context(), mustTime("2025-10-06", 8))
	if !cue.Pending(mustTime("2025-10-06", 8)) {
		t.Errorf("到点后应投递理由")
	}
}

func TestLoopStartsWithoutManualTime(t *testing.T) {
	p := New()
	now := mustTime("2025-10-06", 9)
	ictx := plugin.InitContext{StateDir: t.TempDir(), Clock: clock.NewManual(now)}
	if err := p.Init(ictx, nil); err != nil {
		t.Fatal(err)
	}
	defer p.Stop()
	if p.cancel == nil {
		t.Errorf("非 ManualTime 下应启动循环")
	}
}

func TestEnglishHasNoChinese(t *testing.T) {
	p := newTestPlugin(t, mustTime("2025-10-06", 10), nil, t.TempDir(), "en", true)
	texts := []string{
		p.SystemPrompt(),
		func() string { s, _ := p.TurnPrompt(t.Context(), plugin.TurnEvent{}); return s }(),
		strings.Join(p.DayFacts("2025-10-06"), "\n"),
		strings.Join(p.StatusLines("en"), "\n"),
		i18n.T("en", plugin.DescKey("festival"), p.Description()),
	}
	for _, text := range texts {
		if hasHan(text) {
			t.Errorf("英文路径出现汉字：\n%s", text)
		}
	}
}

func TestInterfaceAssertions(t *testing.T) {
	var p plugin.Plugin = New()
	_ = p
	var _ plugin.DayReporter = (*Plugin)(nil)
	var _ plugin.StatusReporter = (*Plugin)(nil)
	var _ plugin.BackgroundWorker = (*Plugin)(nil)
	if got := New().Category(); got != plugin.CategoryPersona {
		t.Errorf("Category = %q", got)
	}
	if len(New().Tools()) != 0 {
		t.Errorf("festival 不应提供工具")
	}
	if got := New().Requires(); len(got) != 1 || got[0] != "roleplay" {
		t.Errorf("Requires = %v", got)
	}
}

// ---------- 测试辅助 ----------

func newTestPlugin(t *testing.T, now time.Time, cfg map[string]any, dir, lang string, manual bool) *Plugin {
	t.Helper()
	p := New()
	ictx := plugin.InitContext{StateDir: dir, Lang: lang}
	if manual {
		ictx.Clock = clock.NewManual(now)
		ictx.ManualTime = true
	}
	if err := p.Init(ictx, cfg); err != nil {
		t.Fatalf("Init: %v", err)
	}
	t.Cleanup(p.Stop)
	return p
}

func mustTime(day string, hour int) time.Time {
	d, err := time.ParseInLocation(dateLayout, day, time.Local)
	if err != nil {
		panic(err)
	}
	return time.Date(d.Year(), d.Month(), d.Day(), hour, 0, 0, 0, time.Local)
}

func hasHan(s string) bool {
	for _, r := range s {
		if unicode.Is(unicode.Han, r) {
			return true
		}
	}
	return false
}
