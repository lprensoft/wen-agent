package mood

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"wen/internal/clock"
	"wen/internal/plugin"
)

func dayTestPluginAt(t *testing.T, stateDir string) *Plugin {
	t.Helper()
	p := New()
	if err := p.Init(plugin.InitContext{StateDir: stateDir, Lang: "zh"}, nil); err != nil {
		t.Fatal(err)
	}
	return p
}

func writeMoodHistory(t *testing.T, dir string, f historyFile) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	raw, err := json.MarshalIndent(f, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "history.json"), raw, 0o600); err != nil {
		t.Fatal(err)
	}
}

// 跨自然日、档内合并与中英分档措辞：只在分档变化时记一条，按事件本地日期归属。
func TestDayEventsCrossesNaturalDayAndMergesSameBand(t *testing.T) {
	now := time.Now()
	loc := now.Location()
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, loc)
	day1 := today.AddDate(0, 0, -1).Add(22 * time.Hour)
	day2 := today.Add(1 * time.Hour)
	dir := t.TempDir()
	p := dayTestPluginAt(t, dir)
	st := p.storeFor("")

	if _, _, err := st.Apply(20, 30, 0, "被夸了", day1); err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.Apply(5, 30, 0, "又一句好话", day1.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	entries, err := st.History()
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 {
		t.Fatalf("同档波动不该新增条目: %+v", entries)
	}
	if _, _, err := st.Apply(-25, 30, 0, "被打断了", day2); err != nil {
		t.Fatal(err)
	}

	dmy := day1.Format(historyDateLayout)
	dmy2 := day2.Format(historyDateLayout)
	d1 := p.DayEvents(plugin.DayQuery{Lang: "zh", Date: dmy})
	if len(d1) != 1 || d1[0].Text != "平静 → 愉快" || d1[0].Detail != "被夸了" {
		t.Fatalf("第一天的事件 = %+v", d1)
	}
	if d1[0].Kind != "mood" || d1[0].At.Format(historyDateLayout) != dmy {
		t.Errorf("第一天事件字段 = %+v", d1[0])
	}
	d2 := p.DayEvents(plugin.DayQuery{Lang: "zh", Date: dmy2})
	if len(d2) != 1 || d2[0].Text != "愉快 → 平静" || d2[0].Detail != "被打断了" {
		t.Fatalf("次日的事件 = %+v", d2)
	}
	en := p.DayEvents(plugin.DayQuery{Lang: "en", Date: dmy})
	if len(en) != 1 || en[0].Text != "Calm → Pleased" {
		t.Errorf("英文分档 = %+v", en)
	}

	// 重启后仍在：同一份目录重新初始化的插件照样读得到。
	p2 := dayTestPluginAt(t, dir)
	if got := p2.DayEvents(plugin.DayQuery{Lang: "zh", Date: dmy}); len(got) != 1 || got[0].Text != "平静 → 愉快" {
		t.Fatalf("重启后第一天事件 = %+v", got)
	}
	if got := p2.DayEvents(plugin.DayQuery{Lang: "zh", Date: dmy2}); len(got) != 1 {
		t.Fatalf("重启后次日事件 = %+v", got)
	}
}

// 90 天外清理：启动时从盘上删掉过期条目，查询也按保留期过滤。
func TestDayEventsPrunesHistoryOutsideRetention(t *testing.T) {
	now := time.Now()
	stateDir := t.TempDir()
	base := filepath.Join(stateDir, "mood")
	oldAt := now.AddDate(0, 0, -(historyRetentionDays + 2))
	freshAt := now.Add(-time.Hour)
	writeMoodHistory(t, base, historyFile{Entries: []HistoryEntry{
		{At: oldAt, From: 0, To: 20, Reason: "很久以前"},
		{At: freshAt, From: 0, To: 20, Reason: "刚刚"},
	}})
	p := dayTestPluginAt(t, stateDir)
	raw, err := os.ReadFile(filepath.Join(base, "history.json"))
	if err != nil {
		t.Fatal(err)
	}
	var f historyFile
	if err := json.Unmarshal(raw, &f); err != nil {
		t.Fatal(err)
	}
	if len(f.Entries) != 1 || f.Entries[0].Reason != "刚刚" {
		t.Fatalf("启动后盘上历史 = %+v，期望只剩新鲜条目", f.Entries)
	}
	if got := p.DayEvents(plugin.DayQuery{Lang: "zh", Date: oldAt.Format(historyDateLayout)}); len(got) != 0 {
		t.Errorf("过期日仍返回事件: %+v", got)
	}
	if got := p.DayEvents(plugin.DayQuery{Lang: "zh", Date: freshAt.Format(historyDateLayout)}); len(got) != 1 {
		t.Errorf("新鲜条目未返回: %+v", got)
	}

	// 写入路径同样按保留期清理：旧条目在新变化落盘时被丢掉。
	dir := t.TempDir()
	st := NewStore("zh", dir)
	if _, _, err := st.Apply(20, 30, 0, "旧事", now.AddDate(0, 0, -(historyRetentionDays+1))); err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.Apply(-25, 30, 0, "新事", now); err != nil {
		t.Fatal(err)
	}
	entries, err := st.History()
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Reason != "新事" {
		t.Fatalf("写入后历史 = %+v，期望旧条目已清理", entries)
	}
}

// 坏文件降级：一个域的 history.json 损坏只跳过那个域，不影响另一域的记录与写入。
func TestDayEventsSkipsCorruptHistory(t *testing.T) {
	now := time.Now()
	freshAt := now.Add(-time.Hour)
	stateDir := t.TempDir()
	base := filepath.Join(stateDir, "mood")
	if err := os.MkdirAll(base, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(base, "history.json"), []byte("{坏掉的 JSON"), 0o600); err != nil {
		t.Fatal(err)
	}
	writeMoodHistory(t, base+"-inner", historyFile{Entries: []HistoryEntry{
		{At: freshAt, From: 0, To: 20, Reason: "里人格被夸了"},
	}})
	p := dayTestPluginAt(t, stateDir)
	got := p.DayEvents(plugin.DayQuery{Lang: "zh", Date: freshAt.Format(historyDateLayout)})
	if len(got) != 1 || got[0].Domain != "inner" || !strings.Contains(got[0].Detail, "里人格") {
		t.Fatalf("坏文件降级结果 = %+v，期望只返回正常域", got)
	}
	// 写入仍然可用：坏历史被记日志后从空表重建。
	if _, _, err := p.storeFor("").Apply(20, 30, 0, "修复后的第一条", now); err != nil {
		t.Fatalf("历史损坏不应影响心情写入: %v", err)
	}
	entries, err := p.storeFor("").History()
	if err != nil {
		t.Fatalf("重建后的历史仍读不出: %v", err)
	}
	if len(entries) != 1 || entries[0].Reason != "修复后的第一条" {
		t.Errorf("重建后的历史 = %+v", entries)
	}
}

// 心情自然回落到平静后重置，不该凭空多记一条「愉快 → 平静」。
func TestResetAfterDecayDoesNotRecordChange(t *testing.T) {
	base := time.Date(2026, 12, 17, 10, 0, 0, 0, time.Local)
	st := NewStore("zh", t.TempDir())
	if _, _, err := st.Apply(20, 30, 5, "被夸了", base); err != nil {
		t.Fatal(err)
	}
	// 4 小时后 20 - 5*4 = 0，已经落回平静。
	if err := st.Clear(5, base.Add(4*time.Hour)); err != nil {
		t.Fatal(err)
	}
	entries, err := st.History()
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Reason != "被夸了" {
		t.Fatalf("回落至平静后重置的历史 = %+v，期望只有最初那条", entries)
	}
}

// 手动时间线下，心情历史按注入时钟写入、查询与清理；重新初始化不会删掉刚写入的记录。
func TestMoodHistoryUsesInjectedClock(t *testing.T) {
	manual := time.Date(2026, 3, 2, 10, 0, 0, 0, time.Local)
	dir := t.TempDir()
	clk := clock.NewManual(manual)
	initPlugin := func() *Plugin {
		p := New()
		if err := p.Init(plugin.InitContext{StateDir: dir, Lang: "zh", Clock: clk}, nil); err != nil {
			t.Fatal(err)
		}
		return p
	}
	p := initPlugin()
	if _, _, err := p.storeFor("").Apply(20, 30, 0, "被夸了", manual); err != nil {
		t.Fatal(err)
	}
	if got := p.DayEvents(plugin.DayQuery{Lang: "zh", Date: manual.Format(historyDateLayout)}); len(got) != 1 || got[0].Detail != "被夸了" {
		t.Fatalf("手动时间线查询不到刚写入的历史: %+v", got)
	}
	p2 := initPlugin()
	if got := p2.DayEvents(plugin.DayQuery{Lang: "zh", Date: manual.Format(historyDateLayout)}); len(got) != 1 || got[0].Detail != "被夸了" {
		t.Fatalf("重新初始化后历史丢失: %+v", got)
	}
}

// 历史写不进时本次变化进入待写文件：读取路径照样看得到，重启时补进历史并清空待写，
// 之后的变化不会重复记录。
func TestMoodHistoryPendingFlushedOnRestart(t *testing.T) {
	now := time.Now()
	stateDir := t.TempDir()
	p := dayTestPluginAt(t, stateDir)
	st := p.storeFor("")
	t1 := now.Add(-2 * time.Minute)
	t2 := now.Add(-time.Minute)
	if _, _, err := st.Apply(20, 30, 0, "第一次开心", t1); err != nil {
		t.Fatal(err)
	}
	block := st.historyPath() + ".tmp"
	if err := os.MkdirAll(block, 0o700); err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.Apply(-20, 30, 0, "中间难过", t2); err != nil {
		t.Fatal(err)
	}
	// 历史文件保持原样，读取路径合并待写条目，两条变化都看得到。
	entries, err := st.History()
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 2 || entries[0].Reason != "第一次开心" || entries[1].Reason != "中间难过" {
		t.Fatalf("含待写条目的历史 = %+v，期望两条", entries)
	}
	pf, err := st.loadPendingHistory()
	if err != nil {
		t.Fatal(err)
	}
	if len(pf.Entries) != 1 || pf.Entries[0].Reason != "中间难过" {
		t.Fatalf("待写文件 = %+v，期望只有还没写进历史的那条", pf.Entries)
	}
	if err := os.RemoveAll(block); err != nil {
		t.Fatal(err)
	}
	// 重启时补写进历史并清空待写文件。
	p2 := dayTestPluginAt(t, stateDir)
	st2 := p2.storeFor("")
	entries, err = st2.History()
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 2 || entries[0].Reason != "第一次开心" || entries[1].Reason != "中间难过" {
		t.Fatalf("重启补写后的历史 = %+v，期望两条", entries)
	}
	pf, err = st2.loadPendingHistory()
	if err != nil {
		t.Fatal(err)
	}
	if len(pf.Entries) != 0 {
		t.Fatalf("补写后待写文件未清空: %+v", pf.Entries)
	}
	if _, _, err := st2.Apply(20, 30, 0, "又开心了", now); err != nil {
		t.Fatal(err)
	}
	entries, err = st2.History()
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 3 || entries[2].Reason != "又开心了" {
		t.Fatalf("补写后再写入的历史 = %+v，期望三条且不重复", entries)
	}
}

// 历史仍写不进时，启动清理也要独立裁剪并持久化待写文件里的过期条目。
func TestPruneHistoryTrimsPendingWhenHistoryUnwritable(t *testing.T) {
	now := time.Now()
	stateDir := t.TempDir()
	p := dayTestPluginAt(t, stateDir)
	st := p.storeFor("")
	oldAt := now.AddDate(0, 0, -(historyRetentionDays + 2))
	freshAt := now.Add(-time.Hour)
	if err := st.saveHistoryFile(st.historyPendingPath(), historyFile{Entries: []HistoryEntry{
		{At: oldAt, From: 0, To: 20, Reason: "过期"},
		{At: freshAt, From: 0, To: 20, Reason: "新鲜"},
	}}); err != nil {
		t.Fatal(err)
	}
	block := st.historyPath() + ".tmp"
	if err := os.MkdirAll(block, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := st.PruneHistory(now); err == nil {
		t.Fatal("历史写不进时 PruneHistory 应返回错误")
	}
	pf, err := st.loadPendingHistory()
	if err != nil {
		t.Fatal(err)
	}
	if len(pf.Entries) != 1 || pf.Entries[0].Reason != "新鲜" {
		t.Fatalf("待写文件裁剪结果 = %+v，期望只剩保留期内的条目", pf.Entries)
	}
	if err := os.RemoveAll(block); err != nil {
		t.Fatal(err)
	}
	p2 := dayTestPluginAt(t, stateDir)
	entries, err := p2.storeFor("").History()
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Reason != "新鲜" {
		t.Fatalf("阻塞解除后重启补写的历史 = %+v，期望只剩新鲜条目", entries)
	}
}

// 手动时钟下同一时刻连续发生相同分档变化：待写补写按事件 ID 去重，
// 不会把第三次真实变化当成第一次的重复丢掉。
func TestMoodHistoryPendingKeepsRepeatedSameTransitionAtSameMoment(t *testing.T) {
	t0 := time.Now()
	stateDir := t.TempDir()
	p := dayTestPluginAt(t, stateDir)
	st := p.storeFor("")
	if _, _, err := st.Apply(20, 30, 0, "开心", t0); err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.Apply(-20, 30, 0, "难过", t0); err != nil {
		t.Fatal(err)
	}
	block := st.historyPath() + ".tmp"
	if err := os.MkdirAll(block, 0o700); err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.Apply(20, 30, 0, "开心", t0); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(block); err != nil {
		t.Fatal(err)
	}
	p2 := dayTestPluginAt(t, stateDir)
	entries, err := p2.storeFor("").History()
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 3 {
		t.Fatalf("补写后的历史 = %+v，期望三次变化都在", entries)
	}
	if entries[0].From != 0 || entries[0].To != 20 || entries[1].From != 20 || entries[1].To != 0 || entries[2].From != 0 || entries[2].To != 20 {
		t.Fatalf("历史顺序 = %+v，期望 0→20→0→20", entries)
	}
	if entries[0].ID == "" || entries[2].ID == "" || entries[0].ID == entries[2].ID {
		t.Fatalf("每次变化应有独立 ID: %+v", entries)
	}
}

// 待写记录合并后先按事件时间排序再截断：清理待写文件失败后重启，不能复活更早的
// 记录、淘汰稍晚的记录；只读查询合并待写后也不超过 600 条且有序。
func TestMoodHistoryPendingMergeSortsBeforeTrimming(t *testing.T) {
	now := time.Now()
	stateDir := t.TempDir()
	p := dayTestPluginAt(t, stateDir)
	st := p.storeFor("")
	// 历史已有 600 条（t2..t601），待写文件里多出一条更早的 t1。
	hist := make([]HistoryEntry, 0, maxHistoryEntries)
	for i := 0; i < maxHistoryEntries; i++ {
		at := now.Add(-time.Duration(maxHistoryEntries-i) * time.Minute)
		hist = append(hist, HistoryEntry{ID: fmt.Sprintf("h%d", i+2), At: at, From: 0, To: 20, Reason: "历史"})
	}
	oldest := HistoryEntry{ID: "p1", At: now.Add(-time.Duration(maxHistoryEntries+1) * time.Minute), From: 20, To: 0, Reason: "待写"}
	if err := st.saveHistoryFile(st.historyPath(), historyFile{Entries: hist}); err != nil {
		t.Fatal(err)
	}
	if err := st.saveHistoryFile(st.historyPendingPath(), historyFile{Entries: []HistoryEntry{oldest}}); err != nil {
		t.Fatal(err)
	}
	// 历史写入成功，但清理待写文件失败（临时文件路径被目录占住）。
	block := st.historyPendingPath() + ".tmp"
	if err := os.MkdirAll(block, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := st.PruneHistory(now); err != nil {
		t.Fatal(err)
	}
	persisted, err := st.loadHistory()
	if err != nil {
		t.Fatal(err)
	}
	if len(persisted.Entries) != maxHistoryEntries {
		t.Fatalf("合并后历史条数 = %d，期望 %d", len(persisted.Entries), maxHistoryEntries)
	}
	if persisted.Entries[0].ID != "h2" || persisted.Entries[len(persisted.Entries)-1].ID != "h601" {
		t.Fatalf("合并后历史首尾 = %q / %q，期望 h2 / h601（最早待写应被淘汰）",
			persisted.Entries[0].ID, persisted.Entries[len(persisted.Entries)-1].ID)
	}
	// 待写文件还在时，只读查询合并结果同样排序且不超过上限。
	entries, err := st.History()
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != maxHistoryEntries || entries[0].ID != "h2" || entries[len(entries)-1].ID != "h601" {
		t.Fatalf("只读合并结果 = %d 条，首尾 %q / %q", len(entries), entries[0].ID, entries[len(entries)-1].ID)
	}
	if err := os.RemoveAll(block); err != nil {
		t.Fatal(err)
	}
	// 重启把遗留待写文件清掉，结果不因再次合并而改变。
	p2 := dayTestPluginAt(t, stateDir)
	entries, err = p2.storeFor("").History()
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != maxHistoryEntries || entries[0].ID != "h2" || entries[len(entries)-1].ID != "h601" {
		t.Fatalf("重启后历史 = %d 条，首尾 %q / %q", len(entries), entries[0].ID, entries[len(entries)-1].ID)
	}
	pf, err := p2.storeFor("").loadPendingHistory()
	if err != nil {
		t.Fatal(err)
	}
	if len(pf.Entries) != 0 {
		t.Fatalf("重启后待写文件未清空: %+v", pf.Entries)
	}
}

// 没有 ID 的旧历史与新待写记录混合时，不能只按字段把新变化当成旧记录合并掉。
func TestMoodHistoryPendingNotMergedIntoLegacyEntryWithoutID(t *testing.T) {
	t0 := time.Now()
	stateDir := t.TempDir()
	p := dayTestPluginAt(t, stateDir)
	st := p.storeFor("")
	writeMoodHistory(t, st.dir, historyFile{Entries: []HistoryEntry{
		{At: t0, From: 0, To: 20, Reason: "开心"},
		{At: t0, From: 20, To: 0, Reason: "难过"},
	}})
	block := st.historyPath() + ".tmp"
	if err := os.MkdirAll(block, 0o700); err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.Apply(20, 30, 0, "开心", t0); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(block); err != nil {
		t.Fatal(err)
	}
	p2 := dayTestPluginAt(t, stateDir)
	entries, err := p2.storeFor("").History()
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 3 {
		t.Fatalf("旧历史与新待写混合后的历史 = %+v，期望三次变化都在", entries)
	}
	last := entries[len(entries)-1]
	if last.From != 0 || last.To != 20 || last.ID == "" {
		t.Fatalf("补写的第三条记录 = %+v，期望 0→20 且带新 ID", last)
	}
}
