package health

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"wen/internal/clock"
	"wen/internal/plugin"
)

func healthDayPlugin(t *testing.T, stateDir string, clk *clock.Manual) *Plugin {
	t.Helper()
	p := New()
	p.tick = time.Hour
	if err := p.Init(plugin.InitContext{StateDir: stateDir, Lang: "zh", Clock: clk, ManualTime: true}, nil); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(p.Stop)
	return p
}

func writeHealthHistory(t *testing.T, dir string, f historyFile) {
	t.Helper()
	raw, err := json.MarshalIndent(f, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := writeFile(filepath.Join(dir, "history.json"), string(raw)); err != nil {
		t.Fatal(err)
	}
}

// 跨自然日：发作记在登记当天，自然走完病程的痊愈记在实际痊愈那天；
// 查询日落在哪天就返回哪天的事件。
func TestDayEventsCrossesNaturalDayAndNaturalRecovery(t *testing.T) {
	loc := time.Local
	day1 := time.Date(2026, 12, 17, 22, 0, 0, 0, loc)
	day2 := time.Date(2026, 12, 18, 23, 0, 0, 0, loc)
	clk := clock.NewManual(day1)
	p := healthDayPlugin(t, t.TempDir(), clk)
	st := p.storeFor("")
	lim := Limits{MaxConditions: 3, MaxPeak: 100}
	if _, err := st.Add("着凉", "难受", day1, 1, careTough, day1, lim); err != nil {
		t.Fatal(err)
	}

	d1 := p.DayEvents(plugin.DayQuery{Lang: "zh", Date: "2026-12-17"})
	if len(d1) != 1 || d1[0].Text != "着凉了" || d1[0].Detail != "难受，硬扛" {
		t.Fatalf("发作当天的事件 = %+v", d1)
	}
	if d1[0].Kind != "health" || d1[0].At.Format(historyDateLayout) != "2026-12-17" {
		t.Errorf("发作事件字段 = %+v", d1[0])
	}
	if got := p.DayEvents(plugin.DayQuery{Lang: "zh", Date: "2026-12-18"}); len(got) != 0 {
		t.Fatalf("还没痊愈时次日不该有事件: %+v", got)
	}

	clk.Set(day2)
	d2 := p.DayEvents(plugin.DayQuery{Lang: "zh", Date: "2026-12-18"})
	if len(d2) != 1 || d2[0].Text != "着凉好了" || d2[0].Tone != plugin.StateToneMuted {
		t.Fatalf("自然痊愈当天的事件 = %+v", d2)
	}
	if got := p.DayEvents(plugin.DayQuery{Lang: "zh", Date: "2026-12-17"}); len(got) != 1 || got[0].Text != "着凉了" {
		t.Fatalf("痊愈后发作当天事件被改坏: %+v", got)
	}

	// 写入路径折算掉已痊愈的状况时把痊愈记进历史；读取时不能再重复补一条。
	if _, err := st.Add("头疼", "有点不舒服", day2, 1, careTough, day2, lim); err != nil {
		t.Fatal(err)
	}
	d2 = p.DayEvents(plugin.DayQuery{Lang: "zh", Date: "2026-12-18"})
	if len(d2) != 2 {
		t.Fatalf("写入折算后次日事件 = %+v，期望痊愈与头疼各一条且不重复", d2)
	}
	if d2[0].Text != "着凉好了" || d2[1].Text != "头疼了" {
		t.Errorf("次日事件顺序或内容 = %+v", d2)
	}
	if d2[1].Detail != "有点不舒服，硬扛" {
		t.Errorf("头疼事件说明 = %q", d2[1].Detail)
	}
}

// 手动标记痊愈记痊愈时刻；重启后发作与痊愈记录都还在。
func TestDayEventsManualRecoverySurviveRestart(t *testing.T) {
	loc := time.Local
	day1 := time.Date(2026, 12, 17, 10, 0, 0, 0, loc)
	day2 := time.Date(2026, 12, 18, 9, 0, 0, 0, loc)
	dir := t.TempDir()
	clk := clock.NewManual(day1)
	p1 := healthDayPlugin(t, dir, clk)
	st := p1.storeFor("")
	lim := Limits{MaxConditions: 2, MaxPeak: 100}
	if _, err := st.Add("感冒", "难受", day1, 2, careMeds, day1, lim); err != nil {
		t.Fatal(err)
	}
	clk.Set(day2)
	if _, _, err := st.Apply("感冒", Update{Recovered: true}, day2, lim); err != nil {
		t.Fatal(err)
	}

	p2 := healthDayPlugin(t, dir, clock.NewManual(day2))
	got1 := p2.DayEvents(plugin.DayQuery{Lang: "zh", Date: "2026-12-17"})
	if len(got1) != 1 || got1[0].Text != "感冒了" || got1[0].Detail != "难受，吃药" {
		t.Fatalf("重启后发作记录 = %+v", got1)
	}
	got2 := p2.DayEvents(plugin.DayQuery{Lang: "zh", Date: "2026-12-18"})
	if len(got2) != 1 || got2[0].Text != "感冒好了" || got2[0].At.Hour() != 9 {
		t.Fatalf("重启后痊愈记录 = %+v", got2)
	}
	en := p2.DayEvents(plugin.DayQuery{Lang: "en", Date: "2026-12-17"})
	if len(en) != 1 || en[0].Text != "Came down with 感冒" || en[0].Detail != "Feeling bad, Taking medicine" {
		t.Errorf("英文记录 = %+v", en)
	}
}

// 90 天外清理：启动时从盘上删掉过期记录，查询也按保留期过滤。
func TestDayEventsPrunesHistoryOutsideRetention(t *testing.T) {
	now := time.Date(2026, 12, 17, 12, 0, 0, 0, time.Local)
	dir := t.TempDir()
	base := filepath.Join(dir, "health")
	oldAt := now.AddDate(0, 0, -(historyRetentionDays + 2))
	freshAt := now.Add(-time.Hour)
	writeHealthHistory(t, base, historyFile{Entries: []HistoryEntry{
		{At: oldAt, Kind: historyOnset, Name: "旧病", Peak: 55, Care: careMeds},
		{At: freshAt, Kind: historyOnset, Name: "新病", Peak: 30, Care: careTough},
	}})
	p := healthDayPlugin(t, dir, clock.NewManual(now))
	raw, err := os.ReadFile(filepath.Join(base, "history.json"))
	if err != nil {
		t.Fatal(err)
	}
	var f historyFile
	if err := json.Unmarshal(raw, &f); err != nil {
		t.Fatal(err)
	}
	if len(f.Entries) != 1 || f.Entries[0].Name != "新病" {
		t.Fatalf("启动后盘上历史 = %+v，期望只剩新鲜条目", f.Entries)
	}
	if got := p.DayEvents(plugin.DayQuery{Lang: "zh", Date: oldAt.Format(historyDateLayout)}); len(got) != 0 {
		t.Errorf("过期日仍返回事件: %+v", got)
	}
	if got := p.DayEvents(plugin.DayQuery{Lang: "zh", Date: freshAt.Format(historyDateLayout)}); len(got) != 1 {
		t.Errorf("新鲜条目未返回: %+v", got)
	}
}

// 坏文件降级：history.json 坏了一份只跳过它；health.json 坏了也不影响历史记录返回与写入。
func TestDayEventsSkipsCorruptFiles(t *testing.T) {
	now := time.Date(2026, 12, 17, 12, 0, 0, 0, time.Local)
	freshAt := now.Add(-time.Hour)
	dir := t.TempDir()
	base := filepath.Join(dir, "health")
	if err := writeFile(filepath.Join(base, "history.json"), "{坏掉的 JSON"); err != nil {
		t.Fatal(err)
	}
	writeHealthHistory(t, base+"-inner", historyFile{Entries: []HistoryEntry{
		{At: freshAt, Kind: historyOnset, Name: "里人格的头疼", Peak: 30, Care: careTough},
	}})
	p := healthDayPlugin(t, dir, clock.NewManual(now))
	got := p.DayEvents(plugin.DayQuery{Lang: "zh", Date: now.Format(historyDateLayout)})
	if len(got) != 1 || got[0].Domain != "inner" || got[0].Text != "里人格的头疼了" {
		t.Fatalf("坏历史降级结果 = %+v，期望只返回正常域", got)
	}

	// 历史坏了仍能登记新状况，重建历史；随后 health.json 坏掉，历史记录也仍能读出。
	lim := Limits{MaxConditions: 2, MaxPeak: 100}
	if _, err := p.storeFor("").Add("修复", "有点不舒服", now, 1, careTough, now, lim); err != nil {
		t.Fatalf("历史损坏不应影响登记状况: %v", err)
	}
	if err := writeFile(filepath.Join(base, "health.json"), "{坏掉的身体状况"); err != nil {
		t.Fatal(err)
	}
	got = p.DayEvents(plugin.DayQuery{Lang: "zh", Date: now.Format(historyDateLayout)})
	if len(got) != 2 {
		t.Fatalf("健康状况文件损坏后事件 = %+v，期望历史记录与另一域仍在", got)
	}
	found := false
	for _, ev := range got {
		if ev.Domain == "" && ev.Text == "修复了" {
			found = true
		}
	}
	if !found {
		t.Errorf("健康状况文件损坏后丢失历史记录: %+v", got)
	}
}

// 清除全部身体状况也清掉历史；删不掉历史时要如实报错。
func TestClearRemovesConditionsAndHistory(t *testing.T) {
	now := time.Date(2026, 12, 17, 10, 0, 0, 0, time.Local)
	p := healthDayPlugin(t, t.TempDir(), clock.NewManual(now))
	st := p.storeFor("")
	lim := Limits{MaxConditions: 2, MaxPeak: 100}
	if _, err := st.Add("着凉", "难受", now, 2, careTough, now, lim); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(st.historyPath()); err != nil {
		t.Fatalf("登记后应写入历史: %v", err)
	}
	if _, err := st.Clear(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(st.path); !os.IsNotExist(err) {
		t.Fatalf("清除后身体状况文件仍在: %v", err)
	}
	if _, err := os.Stat(st.historyPath()); !os.IsNotExist(err) {
		t.Fatalf("清除后历史文件仍在: %v", err)
	}
	if got := p.DayEvents(plugin.DayQuery{Lang: "zh", Date: now.Format(historyDateLayout)}); len(got) != 0 {
		t.Fatalf("清除后仍返回历史事件: %+v", got)
	}

	if err := os.MkdirAll(filepath.Join(st.historyPath(), "keep"), 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := st.Clear(); err == nil {
		t.Fatal("历史文件删不掉时应报错，不能装作清除成功")
	}
}

// 延迟发作：发作前不提前显示；到点后即使还没写入也由查询补上；写入补记后不重复。
func TestDayEventsDelayedOnsetAndPendingCancel(t *testing.T) {
	loc := time.Local
	start := time.Date(2026, 12, 17, 9, 0, 0, 0, loc)
	onset := time.Date(2026, 12, 17, 15, 0, 0, 0, loc)
	clk := clock.NewManual(start)
	p := healthDayPlugin(t, t.TempDir(), clk)
	st := p.storeFor("")
	lim := Limits{MaxConditions: 2, MaxPeak: 100}
	if _, err := st.Add("头疼", "难受", onset, 1, careTough, start, lim); err != nil {
		t.Fatal(err)
	}
	if got := p.DayEvents(plugin.DayQuery{Lang: "zh", Date: "2026-12-17"}); len(got) != 0 {
		t.Fatalf("发作前不该出现事件: %+v", got)
	}
	clk.Set(onset.Add(time.Hour))
	got := p.DayEvents(plugin.DayQuery{Lang: "zh", Date: "2026-12-17"})
	if len(got) != 1 || got[0].Text != "头疼了" || got[0].Detail != "难受，硬扛" || got[0].At.Hour() != 15 {
		t.Fatalf("到点后的发作事件 = %+v", got)
	}
	if _, err := st.Add("小感冒", "有点不舒服", onset.Add(2*time.Hour), 1, careMeds, onset.Add(2*time.Hour), lim); err != nil {
		t.Fatal(err)
	}
	got = p.DayEvents(plugin.DayQuery{Lang: "zh", Date: "2026-12-17"})
	hits := 0
	for _, ev := range got {
		if ev.Text == "头疼了" {
			hits++
		}
	}
	if hits != 1 || len(got) != 2 {
		t.Fatalf("写入补记后事件 = %+v，期望头疼只出现一次", got)
	}
}

// 发作前取消不留下任何事件也不进入冷却；发作前修改则按修改后的属性记录发作。
func TestDayEventsPendingCancelAndEditBeforeOnset(t *testing.T) {
	loc := time.Local
	start := time.Date(2026, 12, 17, 9, 0, 0, 0, loc)
	onset := time.Date(2026, 12, 17, 15, 0, 0, 0, loc)
	lim := Limits{MaxConditions: 2, MaxPeak: 100}

	clk := clock.NewManual(start)
	p := healthDayPlugin(t, t.TempDir(), clk)
	st := p.storeFor("")
	if _, err := st.Add("头疼", "难受", onset, 1, careTough, start, lim); err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.Apply("头疼", Update{Recovered: true}, start.Add(time.Hour), lim); err != nil {
		t.Fatal(err)
	}
	clk.Set(onset.Add(time.Hour))
	if got := p.DayEvents(plugin.DayQuery{Lang: "zh", Date: "2026-12-17"}); len(got) != 0 {
		t.Fatalf("发作前取消不该留下事件: %+v", got)
	}
	if _, err := st.Add("小感冒", "有点不舒服", onset.Add(2*time.Hour), 1, careMeds, onset.Add(2*time.Hour),
		Limits{Cooldown: 7 * 24 * time.Hour, MaxConditions: 2, MaxPeak: 100}); err != nil {
		t.Fatalf("发作前取消不该进入冷却: %v", err)
	}

	clk2 := clock.NewManual(start)
	p2 := healthDayPlugin(t, t.TempDir(), clk2)
	st2 := p2.storeFor("")
	if _, err := st2.Add("头疼", "难受", onset, 1, careTough, start, lim); err != nil {
		t.Fatal(err)
	}
	mild, doctor := "有点不舒服", careDoctor
	if _, _, err := st2.Apply("头疼", Update{Severity: &mild, Care: &doctor}, start.Add(2*time.Hour), lim); err != nil {
		t.Fatal(err)
	}
	clk2.Set(onset.Add(time.Hour))
	got := p2.DayEvents(plugin.DayQuery{Lang: "zh", Date: "2026-12-17"})
	if len(got) != 1 || got[0].Text != "头疼了" || got[0].Detail != "有点不舒服，就医" || got[0].At.Hour() != 15 {
		t.Fatalf("发作前修改后的事件 = %+v", got)
	}
}

// 保留期按自然日统一口径：边界日早上的记录在启动裁剪后仍在，查询也看得到。
func TestDayEventsRetentionKeepsCutoffDayEntries(t *testing.T) {
	now := time.Date(2026, 12, 17, 12, 0, 0, 0, time.Local)
	dir := t.TempDir()
	base := filepath.Join(dir, "health")
	cutoffDay := now.AddDate(0, 0, -historyRetentionDays).Format(historyDateLayout)
	cutoffDate, err := time.ParseInLocation(historyDateLayout, cutoffDay, time.Local)
	if err != nil {
		t.Fatal(err)
	}
	writeHealthHistory(t, base, historyFile{Entries: []HistoryEntry{
		{At: cutoffDate.AddDate(0, 0, -1).Add(23 * time.Hour), Kind: historyOnset, Name: "再前一天", Peak: 30, Care: careTough},
		{At: cutoffDate.Add(time.Hour), Kind: historyOnset, Name: "边界凌晨", Peak: 30, Care: careTough},
	}})
	p := healthDayPlugin(t, dir, clock.NewManual(now))
	raw, err := os.ReadFile(filepath.Join(base, "history.json"))
	if err != nil {
		t.Fatal(err)
	}
	var f historyFile
	if err := json.Unmarshal(raw, &f); err != nil {
		t.Fatal(err)
	}
	if len(f.Entries) != 1 || f.Entries[0].Name != "边界凌晨" {
		t.Fatalf("启动裁剪后盘上历史 = %+v，期望保留边界日整天的记录", f.Entries)
	}
	if got := p.DayEvents(plugin.DayQuery{Lang: "zh", Date: cutoffDay}); len(got) != 1 || got[0].At.Hour() != 1 {
		t.Fatalf("边界日事件 = %+v", got)
	}
}

// 历史写入失败不能把发作标成已记录：查询仍由未落盘发作补上；恢复写入后补记，
// 痊愈时发作与痊愈各一条，重试不会留下重复记录。
func TestDayEventsHistoryWriteFailureKeepsOnsetRetryable(t *testing.T) {
	loc := time.Local
	start := time.Date(2026, 12, 17, 9, 0, 0, 0, loc)
	onset := time.Date(2026, 12, 17, 15, 0, 0, 0, loc)
	later := time.Date(2026, 12, 17, 16, 0, 0, 0, loc)
	recoverAt := time.Date(2026, 12, 17, 16, 30, 0, 0, loc)
	clk := clock.NewManual(start)
	p := healthDayPlugin(t, t.TempDir(), clk)
	st := p.storeFor("")
	lim := Limits{MaxConditions: 2, MaxPeak: 100}
	if _, err := st.Add("头疼", "难受", onset, 1, careTough, start, lim); err != nil {
		t.Fatal(err)
	}
	clk.Set(later)
	// 让历史写入失败：临时文件路径被目录占住。
	block := st.historyPath() + ".tmp"
	if err := os.MkdirAll(block, 0o700); err != nil {
		t.Fatal(err)
	}
	mild := "有点不舒服"
	if _, _, err := st.Apply("头疼", Update{Severity: &mild}, later, lim); err != nil {
		t.Fatalf("身体状况本身的修改不应被历史写入失败拖垮: %v", err)
	}
	got := p.DayEvents(plugin.DayQuery{Lang: "zh", Date: "2026-12-17"})
	if len(got) != 1 || got[0].Text != "头疼了" || got[0].At.Hour() != 15 {
		t.Fatalf("历史写入失败后的发作事件 = %+v，期望仍由未落盘发作补上", got)
	}
	if err := os.RemoveAll(block); err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.Apply("头疼", Update{Recovered: true}, recoverAt, lim); err != nil {
		t.Fatal(err)
	}
	got = p.DayEvents(plugin.DayQuery{Lang: "zh", Date: "2026-12-17"})
	onsets, recovered := 0, 0
	for _, ev := range got {
		switch ev.Text {
		case "头疼了":
			onsets++
		case "头疼好了":
			recovered++
		}
	}
	if onsets != 1 || recovered != 1 || len(got) != 2 {
		t.Fatalf("恢复写入并痊愈后事件 = %+v，期望发作与痊愈各一条且不重复", got)
	}
}

// 立即发作登记时历史写入失败：记录留在身体状况的待写队列里，查询照常显示，
// 后续写入补记后不会重复。
func TestHistoryWriteFailureOnImmediateAddKeepsOnsetPending(t *testing.T) {
	now := time.Date(2026, 12, 17, 10, 0, 0, 0, time.Local)
	clk := clock.NewManual(now)
	p := healthDayPlugin(t, t.TempDir(), clk)
	st := p.storeFor("")
	lim := Limits{MaxConditions: 2, MaxPeak: 100}
	block := st.historyPath() + ".tmp"
	if err := os.MkdirAll(block, 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := st.Add("头疼", "难受", now, 1, careTough, now, lim); err != nil {
		t.Fatal(err)
	}
	if got := p.DayEvents(plugin.DayQuery{Lang: "zh", Date: "2026-12-17"}); len(got) != 1 || got[0].Text != "头疼了" {
		t.Fatalf("历史写入失败后的发作事件 = %+v", got)
	}
	if err := os.RemoveAll(block); err != nil {
		t.Fatal(err)
	}
	care := careMeds
	if _, _, err := st.Apply("头疼", Update{Care: &care}, now.Add(time.Hour), lim); err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.Apply("头疼", Update{Care: &care}, now.Add(2*time.Hour), lim); err != nil {
		t.Fatal(err)
	}
	got := p.DayEvents(plugin.DayQuery{Lang: "zh", Date: "2026-12-17"})
	if len(got) != 1 || got[0].Text != "头疼了" {
		t.Fatalf("补记后事件 = %+v，期望发作只出现一次", got)
	}
}

// 手动痊愈时状态保存失败：历史不能先留下痊愈，恢复后重试只出现一条痊愈记录。
func TestManualRecoveryStateSaveFailureDoesNotDuplicate(t *testing.T) {
	now := time.Date(2026, 12, 17, 9, 0, 0, 0, time.Local)
	recoverAt := time.Date(2026, 12, 17, 10, 0, 0, 0, time.Local)
	retryAt := time.Date(2026, 12, 17, 10, 1, 0, 0, time.Local)
	clk := clock.NewManual(now)
	p := healthDayPlugin(t, t.TempDir(), clk)
	st := p.storeFor("")
	lim := Limits{MaxConditions: 2, MaxPeak: 100}
	if _, err := st.Add("头疼", "难受", now, 2, careTough, now, lim); err != nil {
		t.Fatal(err)
	}
	block := st.path + ".tmp"
	if err := os.MkdirAll(block, 0o700); err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.Apply("头疼", Update{Recovered: true}, recoverAt, lim); err == nil {
		t.Fatal("状态保存失败时应报错")
	}
	got := p.DayEvents(plugin.DayQuery{Lang: "zh", Date: "2026-12-17"})
	if len(got) != 1 || got[0].Text != "头疼了" {
		t.Fatalf("状态保存失败后事件 = %+v，期望历史里只有发作", got)
	}
	if err := os.RemoveAll(block); err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.Apply("头疼", Update{Recovered: true}, retryAt, lim); err != nil {
		t.Fatal(err)
	}
	got = p.DayEvents(plugin.DayQuery{Lang: "zh", Date: "2026-12-17"})
	onsets, recovered := 0, 0
	for _, ev := range got {
		switch ev.Text {
		case "头疼了":
			onsets++
		case "头疼好了":
			recovered++
		}
	}
	if onsets != 1 || recovered != 1 || len(got) != 2 {
		t.Fatalf("重试痊愈后事件 = %+v，期望发作与痊愈各一条", got)
	}
}

// 自然痊愈结算后历史写入失败，记录仍在待写队列里；恢复写入并重启后补回历史且不重复。
func TestNaturalRecoverySurvivesHistoryWriteFailure(t *testing.T) {
	loc := time.Local
	start := time.Date(2026, 12, 17, 9, 0, 0, 0, loc)
	onset := time.Date(2026, 12, 17, 15, 0, 0, 0, loc)
	day2 := time.Date(2026, 12, 18, 16, 0, 0, 0, loc)
	dir := t.TempDir()
	clk := clock.NewManual(start)
	p := healthDayPlugin(t, dir, clk)
	st := p.storeFor("")
	lim := Limits{MaxConditions: 2, MaxPeak: 100}
	if _, err := st.Add("头疼", "难受", onset, 1, careTough, start, lim); err != nil {
		t.Fatal(err)
	}
	clk.Set(day2)
	block := st.historyPath() + ".tmp"
	if err := os.MkdirAll(block, 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := st.Add("小感冒", "有点不舒服", day2, 1, careMeds, day2, lim); err != nil {
		t.Fatalf("历史写入失败不应拖垮登记: %v", err)
	}
	if got := p.DayEvents(plugin.DayQuery{Lang: "zh", Date: "2026-12-17"}); len(got) != 1 || got[0].Text != "头疼了" {
		t.Fatalf("自然痊愈结算后发作事件 = %+v", got)
	}
	d2 := p.DayEvents(plugin.DayQuery{Lang: "zh", Date: "2026-12-18"})
	if len(d2) != 2 || d2[0].Text != "头疼好了" || d2[1].Text != "小感冒了" {
		t.Fatalf("自然痊愈结算后次日事件 = %+v", d2)
	}
	if err := os.RemoveAll(block); err != nil {
		t.Fatal(err)
	}
	// 重启时启动流程补写待写队列。
	p2 := healthDayPlugin(t, dir, clk)
	st2 := p2.storeFor("")
	hf, err := st2.loadHistory()
	if err != nil {
		t.Fatal(err)
	}
	if len(hf.Entries) != 3 {
		t.Fatalf("补写后历史条目 = %+v，期望头疼发作、痊愈与小感冒发作共 3 条", hf.Entries)
	}
	if got := p2.DayEvents(plugin.DayQuery{Lang: "zh", Date: "2026-12-17"}); len(got) != 1 || got[0].Text != "头疼了" {
		t.Fatalf("补写后 17 日事件 = %+v", got)
	}
	d2 = p2.DayEvents(plugin.DayQuery{Lang: "zh", Date: "2026-12-18"})
	if len(d2) != 2 || d2[0].Text != "头疼好了" || d2[1].Text != "小感冒了" {
		t.Fatalf("补写后 18 日事件 = %+v", d2)
	}
}

// 补记历史沿用发作时记下的事实：发作后改成吃药，补记的发作记录仍是硬扛。
func TestOnsetHistoryKeepsFactsAtOnsetTime(t *testing.T) {
	loc := time.Local
	start := time.Date(2026, 12, 17, 9, 0, 0, 0, loc)
	onset := time.Date(2026, 12, 17, 15, 0, 0, 0, loc)
	later := time.Date(2026, 12, 17, 16, 0, 0, 0, loc)
	recoverAt := time.Date(2026, 12, 17, 16, 30, 0, 0, loc)
	clk := clock.NewManual(start)
	p := healthDayPlugin(t, t.TempDir(), clk)
	st := p.storeFor("")
	lim := Limits{MaxConditions: 2, MaxPeak: 100}
	if _, err := st.Add("头疼", "难受", onset, 1, careTough, start, lim); err != nil {
		t.Fatal(err)
	}
	clk.Set(later)
	block := st.historyPath() + ".tmp"
	if err := os.MkdirAll(block, 0o700); err != nil {
		t.Fatal(err)
	}
	meds := careMeds
	if _, _, err := st.Apply("头疼", Update{Care: &meds}, later, lim); err != nil {
		t.Fatal(err)
	}
	got := p.DayEvents(plugin.DayQuery{Lang: "zh", Date: "2026-12-17"})
	if len(got) != 1 || got[0].Text != "头疼了" || got[0].Detail != "难受，硬扛" {
		t.Fatalf("历史失败期间的发作事件 = %+v，期望仍是发作时的处理方式", got)
	}
	if err := os.RemoveAll(block); err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.Apply("头疼", Update{Recovered: true}, recoverAt, lim); err != nil {
		t.Fatal(err)
	}
	got = p.DayEvents(plugin.DayQuery{Lang: "zh", Date: "2026-12-17"})
	found := false
	for _, ev := range got {
		if ev.Text == "头疼了" {
			found = true
			if ev.Detail != "难受，硬扛" {
				t.Fatalf("补记的发作记录 = %q，期望保留发作时的事实", ev.Detail)
			}
		}
	}
	if !found || len(got) != 2 {
		t.Fatalf("补记后事件 = %+v，期望发作与痊愈各一条", got)
	}
}

// 清除后病程序号会从 1 重新开始：旧历史里同序号同类型的记录不能让新病程被误去重。
func TestHistoryDedupeSurvivesConditionIDReuse(t *testing.T) {
	now := time.Date(2026, 12, 17, 10, 0, 0, 0, time.Local)
	dir := t.TempDir()
	base := filepath.Join(dir, "health")
	writeHealthHistory(t, base, historyFile{Entries: []HistoryEntry{
		{ConditionID: "1", At: now.Add(-time.Hour), Kind: historyOnset, Name: "头疼", Peak: 55, Care: careTough},
	}})
	p := healthDayPlugin(t, dir, clock.NewManual(now))
	st := p.storeFor("")
	lim := Limits{MaxConditions: 2, MaxPeak: 100}
	c, err := st.Add("着凉", "难受", now, 1, careTough, now, lim)
	if err != nil {
		t.Fatal(err)
	}
	if c.ID != "1" {
		t.Fatalf("清除后新病程序号应仍从 1 开始: %+v", c)
	}
	got := p.DayEvents(plugin.DayQuery{Lang: "zh", Date: now.Format(historyDateLayout)})
	found := map[string]bool{}
	for _, ev := range got {
		found[ev.Text] = true
	}
	if !found["头疼了"] || !found["着凉了"] {
		t.Fatalf("复用序号后的时间线 = %+v，期望旧头疼与新着凉都在", got)
	}
}

// 待写队列同样按 90 天与 600 条裁剪，长期写不进历史时不会在磁盘上无限堆积。
func TestPendingHistoryTrimmedByRetentionAndLimit(t *testing.T) {
	start := time.Date(2026, 1, 1, 9, 0, 0, 0, time.Local)
	clk := clock.NewManual(start)
	p := healthDayPlugin(t, t.TempDir(), clk)
	st := p.storeFor("")
	lim := Limits{MaxConditions: 2, MaxPeak: 100}
	block := st.historyPath() + ".tmp"
	if err := os.MkdirAll(block, 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := st.Add("头疼", "难受", start, 1, careTough, start, lim); err != nil {
		t.Fatal(err)
	}
	later := start.AddDate(0, 0, 100)
	clk.Set(later)
	if _, err := st.Add("着凉", "难受", later, 1, careTough, later, lim); err != nil {
		t.Fatal(err)
	}
	f, err := st.load()
	if err != nil {
		t.Fatal(err)
	}
	cutoff := retentionCutoffDay(later)
	for _, e := range f.Pending {
		if e.At.Format(historyDateLayout) < cutoff {
			t.Fatalf("待写队列仍保留过期记录: %+v", e)
		}
	}
	if len(f.Pending) != 1 || f.Pending[0].Name != "着凉" {
		t.Fatalf("待写队列 = %+v，期望只剩 100 天后的新发作", f.Pending)
	}
	many := make([]HistoryEntry, maxHistoryEntries+50)
	for i := range many {
		many[i] = HistoryEntry{At: later, Kind: historyOnset, Name: "x", Peak: 30, Care: careTough}
	}
	if got := trimHistoryEntries(many, later); len(got) != maxHistoryEntries {
		t.Fatalf("待写队列条数 = %d，期望裁到 %d", len(got), maxHistoryEntries)
	}
}

// 旧实例完成历史写入后清理待写队列时，不能拿旧快照覆盖已经发生的新状态。
func TestStalePendingClearDoesNotOverwriteNewerState(t *testing.T) {
	now := time.Date(2026, 12, 17, 9, 0, 0, 0, time.Local)
	dir := t.TempDir()
	clk := clock.NewManual(now)
	p := healthDayPlugin(t, dir, clk)
	st := p.storeFor("")
	lim := Limits{MaxConditions: 2, MaxPeak: 100}
	if _, err := st.Add("头疼", "难受", now, 2, careTough, now, lim); err != nil {
		t.Fatal(err)
	}
	stale, err := st.load()
	if err != nil {
		t.Fatal(err)
	}
	// 旧实例停在清理待写队列之前：手里仍有头疼，还带着一批待写记录。
	stale.Pending = []HistoryEntry{{ConditionID: "other", At: now, Kind: historyOnset, Name: "另一件", Peak: 30, Care: careTough}}
	later := now.Add(time.Hour)
	if _, _, err := st.Apply("头疼", Update{Recovered: true}, later, lim); err != nil {
		t.Fatal(err)
	}
	st.mu.Lock()
	st.flushHistoryLocked(&stale, later)
	st.mu.Unlock()
	snap, err := st.Current(later)
	if err != nil {
		t.Fatal(err)
	}
	if len(snap.Active) != 0 {
		t.Fatalf("旧实例清理待写队列时恢复了已痊愈状况: %+v", snap.Active)
	}
	f, err := st.load()
	if err != nil {
		t.Fatal(err)
	}
	if len(f.Pending) != 0 {
		t.Fatalf("待写队列未清空: %+v", f.Pending)
	}
}

// 历史持续写不进时，启动补写也要先把过期待写记录从状态文件里裁掉并落盘，
// 不能等到下次新增状况才清理。
func TestFlushPendingPrunesExpiredOnStartupWhileHistoryBlocked(t *testing.T) {
	start := time.Date(2026, 1, 1, 9, 0, 0, 0, time.Local)
	later := start.AddDate(0, 0, 100)
	dir := t.TempDir()
	p := healthDayPlugin(t, dir, clock.NewManual(start))
	st := p.storeFor("")
	freshAt := start.Add(-time.Hour)
	f := file{Pending: []HistoryEntry{
		{At: start, Kind: historyOnset, Name: "久远的事", Peak: 30, Care: careTough},
		{At: freshAt, Kind: historyOnset, Name: "近一点的事", Peak: 30, Care: careTough},
	}}
	// 两条都在 100 天后的保留期外；再放一条保留期内但相对启动时刻仍新鲜的记录。
	f.Pending = append(f.Pending, HistoryEntry{At: later.Add(-time.Hour), Kind: historyOnset, Name: "保留的事", Peak: 30, Care: careTough})
	if err := st.save(f); err != nil {
		t.Fatal(err)
	}
	block := st.historyPath() + ".tmp"
	if err := os.MkdirAll(block, 0o700); err != nil {
		t.Fatal(err)
	}
	// 重启：历史仍写不进，但启动补写要独立裁剪待写队列并落盘。
	p2 := healthDayPlugin(t, dir, clock.NewManual(later))
	st2 := p2.storeFor("")
	f2, err := st2.load()
	if err != nil {
		t.Fatal(err)
	}
	if len(f2.Pending) != 1 || f2.Pending[0].Name != "保留的事" {
		t.Fatalf("启动后盘上待写队列 = %+v，期望只保留期内的那条", f2.Pending)
	}
	if err := os.RemoveAll(block); err != nil {
		t.Fatal(err)
	}
	st2.FlushPending(later)
	f3, err := st2.load()
	if err != nil {
		t.Fatal(err)
	}
	if len(f3.Pending) != 0 {
		t.Fatalf("历史可写后待写队列未清空: %+v", f3.Pending)
	}
	entries, err := st2.History()
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name != "保留的事" {
		t.Fatalf("补写后历史 = %+v，期望只有保留的那条", entries)
	}
}
