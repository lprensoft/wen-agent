package agenda

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"wen/internal/plugin"
)

func archiveTestPlugin(t *testing.T, root string, now time.Time) *Plugin {
	t.Helper()
	p := New(nil)
	p.lang = "zh"
	p.dayStartHour = defDayStartHour
	p.base = filepath.Join(root, "agenda")
	p.now = func() time.Time { return now }
	return p
}

// 跨自然日：逻辑日期前一天表里写 01:00 的项，归到实际开始的次日；取消项不显示；
// 状态、地点、同行人与结果都在补充说明里。
func TestDayEventsArchivesPlanAcrossNaturalDays(t *testing.T) {
	now := time.Date(2026, 12, 17, 12, 0, 0, 0, time.Local)
	root := t.TempDir()
	p := archiveTestPlugin(t, root, now)
	day := time.Date(2026, 12, 17, 0, 0, 0, 0, time.Local)
	plan := Plan{Date: day.Format(dateLayout), PlannedAt: now, Items: []Item{
		{ID: "a1", Title: "上午写报告", Start: "09:00", End: "10:00", Place: "书房",
			With: []string{"林舟"}, Status: statusDone, Outcome: "写完了", Flex: flexTry, Busy: defaultBusy},
		{ID: "a2", Title: "深夜散步", Start: "23:00", End: "23:30", Status: statusPlanned, Flex: flexMovable, Busy: defaultBusy},
		{ID: "a3", Title: "凌晨看星星", Start: "01:00", End: "02:00", Status: statusPlanned, Flex: flexMovable, Busy: defaultBusy, WithUser: true},
		{ID: "a4", Title: "取消了的事", Start: "12:00", End: "12:30", Status: statusCancelled, Flex: flexMovable, Busy: defaultBusy},
	}}
	if err := p.storeFor("").SavePlan(plan); err != nil {
		t.Fatal(err)
	}

	got := p.DayEvents(plugin.DayQuery{Lang: "zh", Date: "2026-12-17"})
	if len(got) != 2 {
		t.Fatalf("17 日事件 = %+v，期望 2 条（取消项与次日凌晨项都不算）", got)
	}
	if got[0].Text != "上午写报告" || got[0].Detail != "已完成 · 书房 · 和 林舟 · 写完了" || got[0].Tone != plugin.StateToneMuted {
		t.Errorf("已完成项 = %+v", got[0])
	}
	if got[0].Kind != "agenda" || got[0].At.Format(dateLayout) != "2026-12-17" {
		t.Errorf("已完成项时间/种类 = %+v", got[0])
	}
	if got[1].Text != "深夜散步" || got[1].Detail != "待开始" {
		t.Errorf("待开始项 = %+v", got[1])
	}
	// 今天的未结束项仍可在角色状态页修改，带 Ref；已完成的项没有修改入口。
	if got[1].Ref == nil || got[1].Ref.Section != stateSection || got[1].Ref.Row != planToken(plan, "a2") {
		t.Errorf("待开始项 Ref = %+v，期望指向今天表里的 a2", got[1].Ref)
	}
	if got[0].Ref != nil {
		t.Errorf("已完成项不该带 Ref: %+v", got[0].Ref)
	}

	next := p.DayEvents(plugin.DayQuery{Lang: "zh", Date: "2026-12-18"})
	if len(next) != 1 || next[0].Text != "凌晨看星星" {
		t.Fatalf("18 日事件 = %+v，期望只有跨零点的 01:00 项", next)
	}
	if !strings.Contains(next[0].Detail, "和 对方") {
		t.Errorf("与对方一起的项说明 = %q", next[0].Detail)
	}
	if next[0].At.Hour() != 1 {
		t.Errorf("跨零点项时刻 = %v", next[0].At)
	}
}

// 重启后仍在：换一个插件实例读同一份目录，归档里的事件照样取得到。
func TestDayEventsSurviveRestart(t *testing.T) {
	now := time.Date(2026, 12, 17, 12, 0, 0, 0, time.Local)
	root := t.TempDir()
	p1 := archiveTestPlugin(t, root, now)
	day := now.Format(dateLayout)
	if err := p1.storeFor("").SavePlan(Plan{Date: day, PlannedAt: now, Items: []Item{
		{ID: "a1", Title: "重启前的事", Start: "09:00", End: "10:00", Status: statusDone, Flex: flexTry, Busy: defaultBusy},
	}}); err != nil {
		t.Fatal(err)
	}

	p2 := archiveTestPlugin(t, root, now)
	got := p2.DayEvents(plugin.DayQuery{Lang: "zh", Date: day})
	if len(got) != 1 || got[0].Text != "重启前的事" {
		t.Fatalf("重启后 DayEvents = %+v", got)
	}
}

// 90 天外清理：过期归档不返回，保存或启动同步时从盘上删掉；边界日保留。
func TestDayEventsDropsArchiveOutsideRetention(t *testing.T) {
	now := time.Date(2026, 12, 17, 12, 0, 0, 0, time.Local)
	root := t.TempDir()
	p := archiveTestPlugin(t, root, now)
	st := p.storeFor("")
	oldDate := now.AddDate(0, 0, -(historyRetentionDays + 5)).Format(dateLayout)
	edgeDate := now.AddDate(0, 0, -historyRetentionDays).Format(dateLayout)
	for _, d := range []string{oldDate, edgeDate} {
		if err := st.SavePlan(Plan{Date: d, Items: []Item{
			{ID: "a1", Title: "归档 " + d, Start: "09:00", End: "10:00", Status: statusPlanned, Flex: flexTry, Busy: defaultBusy},
		}}); err != nil {
			t.Fatal(err)
		}
	}
	// SavePlan 写归档时就会清掉过期的那天，边界日仍留在盘上。
	if _, err := os.Stat(st.historyPath(oldDate)); !os.IsNotExist(err) {
		t.Fatalf("超过保留期的归档文件仍在: %v", err)
	}
	if _, err := os.Stat(st.historyPath(edgeDate)); err != nil {
		t.Fatalf("边界日的归档被误删: %v", err)
	}
	if got := p.DayEvents(plugin.DayQuery{Lang: "zh", Date: oldDate}); len(got) != 0 {
		t.Errorf("过期日仍返回事件: %+v", got)
	}
	if got := p.DayEvents(plugin.DayQuery{Lang: "zh", Date: edgeDate}); len(got) != 1 {
		t.Errorf("边界日事件 = %+v", got)
	}

	// 逻辑日 D 的凌晨项属于 D+1：保留期边界日前一天的归档不能因 D 过期被删掉。
	prevEdge := now.AddDate(0, 0, -(historyRetentionDays + 1)).Format(dateLayout)
	if err := st.SavePlan(Plan{Date: prevEdge, Items: []Item{
		{ID: "a1", Title: "边界日凌晨的事", Start: "01:00", End: "02:00", Status: statusPlanned, Flex: flexTry, Busy: defaultBusy},
	}}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(st.historyPath(prevEdge)); err != nil {
		t.Fatalf("边界日前一天的归档被误删: %v", err)
	}
	if got := p.DayEvents(plugin.DayQuery{Lang: "zh", Date: edgeDate}); len(got) != 2 {
		t.Errorf("边界日事件 = %+v，期望含前一日凌晨项", got)
	}
	if got := p.DayEvents(plugin.DayQuery{Lang: "zh", Date: prevEdge}); len(got) != 0 {
		t.Errorf("边界日前一天不应有事件: %+v", got)
	}

	// 即使旧文件被手动放回，查询也会按保留期滤掉；启动同步会把它清掉。
	raw := []byte(`{"date":"` + oldDate + `","items":[{"id":"a1","title":"手动放回的旧事","start":"09:00","end":"10:00","status":"planned","flex":"尽量守","busy":"轻忙"}]}`)
	if err := os.MkdirAll(st.historyDir(), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(st.historyPath(oldDate), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	if got := p.DayEvents(plugin.DayQuery{Lang: "zh", Date: oldDate}); len(got) != 0 {
		t.Errorf("旧文件中的事件仍被返回: %+v", got)
	}
	st.SyncArchive(now)
	if _, err := os.Stat(st.historyPath(oldDate)); !os.IsNotExist(err) {
		t.Fatalf("启动同步未清理过期归档: %v", err)
	}
}

// 坏文件降级：一份归档读坏只跳过那天，同一插件其它日子的记录照常返回。
func TestDayEventsSkipsCorruptArchive(t *testing.T) {
	now := time.Date(2026, 12, 17, 12, 0, 0, 0, time.Local)
	root := t.TempDir()
	p := archiveTestPlugin(t, root, now)
	day := now.Format(dateLayout)
	if err := p.storeFor("").SavePlan(Plan{Date: day, PlannedAt: now, Items: []Item{
		{ID: "a1", Title: "好日子的事", Start: "09:00", End: "10:00", Status: statusPlanned, Flex: flexTry, Busy: defaultBusy},
	}}); err != nil {
		t.Fatal(err)
	}
	st := p.storeFor("")
	badDate := now.AddDate(0, 0, -1).Format(dateLayout)
	if err := os.WriteFile(st.historyPath(badDate), []byte("{坏掉的 JSON"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := p.DayEvents(plugin.DayQuery{Lang: "zh", Date: badDate}); len(got) != 0 {
		t.Fatalf("坏归档返回了事件: %+v", got)
	}
	if got := p.DayEvents(plugin.DayQuery{Lang: "zh", Date: day}); len(got) != 1 || got[0].Text != "好日子的事" {
		t.Fatalf("坏归档影响了正常归档: %+v", got)
	}
}

// 历史日程记住保存时的绝对开始时刻：day_start_hour 从 4 改成 0 后日期不跟着漂。
func TestDayEventsArchiveKeepsAbsoluteStartAcrossConfigChange(t *testing.T) {
	now := time.Date(2026, 12, 17, 12, 0, 0, 0, time.Local)
	root := t.TempDir()
	p1 := archiveTestPlugin(t, root, now)
	p1.dayStartHour = 4
	plan := Plan{Date: "2026-12-17", PlannedAt: now, Items: []Item{
		{ID: "a1", Title: "凌晨看星星", Start: "01:00", End: "02:00", Status: statusDone, Flex: flexMovable, Busy: defaultBusy},
	}}
	if err := p1.storeFor("").SavePlan(plan); err != nil {
		t.Fatal(err)
	}
	before := p1.DayEvents(plugin.DayQuery{Lang: "zh", Date: "2026-12-18"})
	if len(before) != 1 || before[0].At.Day() != 18 || before[0].At.Hour() != 1 {
		t.Fatalf("改配置前的 18 日事件 = %+v", before)
	}
	if got := p1.DayEvents(plugin.DayQuery{Lang: "zh", Date: "2026-12-17"}); len(got) != 0 {
		t.Fatalf("改配置前的 17 日不该有事件: %+v", got)
	}

	// 配置从 4 改成 0，重新建库并做启动归档同步，历史仍归 18 日 01:00。
	p2 := archiveTestPlugin(t, root, now)
	p2.dayStartHour = 0
	if got := p2.DayEvents(plugin.DayQuery{Lang: "zh", Date: "2026-12-18"}); len(got) != 1 || got[0].At.Day() != 18 || got[0].At.Hour() != 1 {
		t.Fatalf("改配置后的 18 日事件 = %+v", got)
	}
	p2.storeFor("").SyncArchive(now)
	if got := p2.DayEvents(plugin.DayQuery{Lang: "zh", Date: "2026-12-18"}); len(got) != 1 || got[0].At.Day() != 18 || got[0].At.Hour() != 1 {
		t.Fatalf("启动同步后的 18 日事件 = %+v", got)
	}
	if got := p2.DayEvents(plugin.DayQuery{Lang: "zh", Date: "2026-12-17"}); len(got) != 0 {
		t.Fatalf("改配置后 17 日不该有事件: %+v", got)
	}
}

// 归档写入失败后旧归档与现行表不是同一份：时间线仍显示旧内容，但不给编辑入口，
// 否则修改按钮会带着现行表另一件事的操作凭据。
func TestDayEventsRefRequiresMatchingPlanIdentity(t *testing.T) {
	now := time.Date(2026, 12, 17, 12, 0, 0, 0, time.Local)
	root := t.TempDir()
	p := archiveTestPlugin(t, root, now)
	st := p.storeFor("")
	date := "2026-12-17"
	if err := st.SavePlan(Plan{Date: date, PlannedAt: now, Items: []Item{
		{ID: "a1", Title: "买菜", Start: "10:00", End: "11:00", Status: statusPlanned, Flex: flexMovable, Busy: defaultBusy},
	}}); err != nil {
		t.Fatal(err)
	}
	archivePath := st.historyPath(date)
	saved, err := os.ReadFile(archivePath)
	if err != nil {
		t.Fatal(err)
	}
	if got := p.DayEvents(plugin.DayQuery{Lang: "zh", Date: date}); len(got) != 1 || got[0].Ref == nil {
		t.Fatalf("改前事件或 Ref = %+v，期望带 Ref", got)
	}
	// 同日重排成另一件事，再把归档写回旧版本模拟归档写入失败。
	if _, err := st.UpdatePlan(func(pl *Plan) (bool, error) {
		pl.Date, pl.PlannedAt = date, now.Add(time.Minute)
		pl.Items = []Item{{ID: "a1", Title: "看书", Start: "10:00", End: "11:00", Status: statusPlanned, Flex: flexMovable, Busy: defaultBusy}}
		return true, nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(archivePath, saved, 0o600); err != nil {
		t.Fatal(err)
	}
	got := p.DayEvents(plugin.DayQuery{Lang: "zh", Date: date})
	if len(got) != 1 || got[0].Text != "买菜" {
		t.Fatalf("归档写失败后事件 = %+v，期望仍是旧归档里的内容", got)
	}
	if got[0].Ref != nil {
		t.Fatalf("归档与现行表不一致时不该带编辑入口: %+v", got[0].Ref)
	}
}

// 重排后的新表即使复用相同序号与开始时间，也不继承上一张表的绝对时刻：
// 改过日界线后重新排表，新事项按新配置归日。
func TestDayEventsReplanDoesNotInheritOldAbsoluteStart(t *testing.T) {
	now := time.Date(2026, 12, 17, 12, 0, 0, 0, time.Local)
	root := t.TempDir()
	p1 := archiveTestPlugin(t, root, now)
	p1.dayStartHour = 4
	if err := p1.storeFor("").SavePlan(Plan{Date: "2026-12-17", PlannedAt: now, Items: []Item{
		{ID: "a1", Title: "凌晨看星星", Start: "01:00", End: "02:00", Status: statusPlanned, Flex: flexMovable, Busy: defaultBusy},
	}}); err != nil {
		t.Fatal(err)
	}
	if got := p1.DayEvents(plugin.DayQuery{Lang: "zh", Date: "2026-12-18"}); len(got) != 1 {
		t.Fatalf("改前 18 日事件 = %+v", got)
	}
	// 改日界线并重排：新表复用了相同序号与开始时间，但属于另一张表。
	p2 := archiveTestPlugin(t, root, now)
	p2.dayStartHour = 0
	if err := p2.storeFor("").SavePlan(Plan{Date: "2026-12-17", PlannedAt: now.Add(time.Minute), Items: []Item{
		{ID: "a1", Title: "新安排", Start: "01:00", End: "02:00", Status: statusPlanned, Flex: flexMovable, Busy: defaultBusy},
	}}); err != nil {
		t.Fatal(err)
	}
	if got := p2.DayEvents(plugin.DayQuery{Lang: "zh", Date: "2026-12-17"}); len(got) != 1 || got[0].Text != "新安排" || got[0].At.Day() != 17 {
		t.Fatalf("重排后的 17 日事件 = %+v，期望按新日界线归 17 日", got)
	}
	if got := p2.DayEvents(plugin.DayQuery{Lang: "zh", Date: "2026-12-18"}); len(got) != 0 {
		t.Fatalf("重排后 18 日不该再有事件: %+v", got)
	}
}

// 归档读取失败不能与文件不存在混为一谈：损坏视为可重建，临时 I/O 错误必须报回来，
// 否则会按当前日界线重写历史。
func TestExistingArchiveDistinguishesMissingAndCorruptFromReadError(t *testing.T) {
	now := time.Date(2026, 12, 17, 12, 0, 0, 0, time.Local)
	p := archiveTestPlugin(t, t.TempDir(), now)
	st := p.storeFor("")
	date := now.Format(dateLayout)

	if _, ok, err := st.existingArchive(date); ok || err != nil {
		t.Fatalf("不存在的归档应返回 ok=false err=nil: ok=%v err=%v", ok, err)
	}
	if err := os.MkdirAll(st.historyDir(), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(st.historyPath(date), []byte("{坏掉的 JSON"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := st.existingArchive(date); ok || err != nil {
		t.Fatalf("损坏的归档应视为可重建: ok=%v err=%v", ok, err)
	}
	if err := os.Remove(st.historyPath(date)); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(st.historyPath(date), 0o700); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := st.existingArchive(date); ok || err == nil {
		t.Fatalf("读取失败应返回错误而不是当作没有归档: ok=%v err=%v", ok, err)
	}
}

// 日界线之前的凌晨仍属于前一个逻辑日，但自然日已经翻篇：昨天时间线里的未结束项
// 不许修改，当天自然日的事件仍可修改。
func TestDayEventsNoRefForPreviousNaturalDayBeforeDayStart(t *testing.T) {
	now := time.Date(2026, 12, 18, 1, 0, 0, 0, time.Local)
	p := archiveTestPlugin(t, t.TempDir(), now)
	p.dayStartHour = 5
	day := time.Date(2026, 12, 17, 0, 0, 0, 0, time.Local)
	if err := p.storeFor("").SavePlan(Plan{Date: day.Format(dateLayout), PlannedAt: now, Items: []Item{
		{ID: "a1", Title: "昨晚散步", Start: "20:00", End: "21:00", Status: statusPlanned, Flex: flexMovable, Busy: defaultBusy},
		{ID: "a2", Title: "凌晨看星星", Start: "01:30", End: "02:00", Status: statusPlanned, Flex: flexMovable, Busy: defaultBusy},
	}}); err != nil {
		t.Fatal(err)
	}
	prev := p.DayEvents(plugin.DayQuery{Lang: "zh", Date: "2026-12-17"})
	if len(prev) != 1 || prev[0].Text != "昨晚散步" {
		t.Fatalf("17 日事件 = %+v", prev)
	}
	if prev[0].Ref != nil {
		t.Fatalf("自然日已翻篇的 17 日事件不该带修改入口: %+v", prev[0].Ref)
	}
	today := p.DayEvents(plugin.DayQuery{Lang: "zh", Date: "2026-12-18"})
	if len(today) != 1 || today[0].Text != "凌晨看星星" {
		t.Fatalf("18 日事件 = %+v", today)
	}
	if today[0].Ref == nil {
		t.Fatal("自然日当天的未结束项应仍可修改")
	}
}

// 当前归档读不到时仍要清理过期归档，不能把清理绑在归档写入成功上。
func TestSyncArchivePrunesWhenCurrentArchiveUnreadable(t *testing.T) {
	now := time.Date(2026, 12, 17, 12, 0, 0, 0, time.Local)
	p := archiveTestPlugin(t, t.TempDir(), now)
	st := p.storeFor("")
	today := now.Format(dateLayout)
	if err := st.SavePlan(Plan{Date: today, PlannedAt: now, Items: []Item{
		{ID: "a1", Title: "今天的事", Start: "09:00", End: "10:00", Status: statusPlanned, Flex: flexTry, Busy: defaultBusy},
	}}); err != nil {
		t.Fatal(err)
	}
	// 当前归档路径变成读不出的目录，模拟被占用；再放一份过期的旧归档。
	if err := os.Remove(st.historyPath(today)); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(st.historyPath(today), 0o700); err != nil {
		t.Fatal(err)
	}
	oldDate := now.AddDate(0, 0, -(historyRetentionDays + 5)).Format(dateLayout)
	if err := os.WriteFile(st.historyPath(oldDate), []byte(`{"date":"`+oldDate+`","items":[]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	st.SyncArchive(now)
	if _, err := os.Stat(st.historyPath(oldDate)); !os.IsNotExist(err) {
		t.Fatalf("当前归档读不到时过期归档仍留在盘上: %v", err)
	}
}
