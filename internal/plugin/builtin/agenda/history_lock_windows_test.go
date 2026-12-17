//go:build windows

package agenda

import (
	"syscall"
	"testing"
	"time"

	"wen/internal/plugin"
)

// lockAgendaFile 以不共享的方式独占打开文件，模拟 Windows 上归档被短暂占用。
func lockAgendaFile(t *testing.T, path string) func() {
	t.Helper()
	ptr, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		t.Fatal(err)
	}
	h, err := syscall.CreateFile(ptr, syscall.GENERIC_READ, 0 /* 不共享 */, nil,
		syscall.OPEN_EXISTING, syscall.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		t.Fatalf("独占打开 %s: %v", path, err)
	}
	return func() { _ = syscall.CloseHandle(h) }
}

// 已有归档被短暂占用时，改日界线后保存计划不能把历史日程的日期按新配置重写：
// 读取失败应当跳过本次归档写入（而不是当作没有归档，在重命名重试期间覆盖）。
func TestArchiveDoesNotRewriteHistoryWhenArchiveLocked(t *testing.T) {
	now := time.Date(2026, 12, 17, 12, 0, 0, 0, time.Local)
	root := t.TempDir()
	p1 := archiveTestPlugin(t, root, now)
	p1.dayStartHour = 4
	plan := Plan{Date: "2026-12-17", PlannedAt: now, Items: []Item{
		{ID: "a1", Title: "凌晨看星星", Start: "01:00", End: "02:00", Status: statusPlanned, Flex: flexMovable, Busy: defaultBusy},
	}}
	if err := p1.storeFor("").SavePlan(plan); err != nil {
		t.Fatal(err)
	}
	if got := p1.DayEvents(plugin.DayQuery{Lang: "zh", Date: "2026-12-18"}); len(got) != 1 {
		t.Fatalf("改前 18 日事件 = %+v", got)
	}
	st1 := p1.storeFor("")
	unlock := lockAgendaFile(t, st1.historyPath("2026-12-17"))
	// 占用 30 毫秒后释放：足够让 rename 重试等到解锁，旧实现因此会覆盖原始归档。
	done := make(chan struct{})
	go func() {
		time.Sleep(30 * time.Millisecond)
		unlock()
		close(done)
	}()
	p2 := archiveTestPlugin(t, root, now)
	p2.dayStartHour = 0
	if err := p2.storeFor("").SavePlan(plan); err != nil {
		<-done
		t.Fatal(err)
	}
	<-done
	if got := p2.DayEvents(plugin.DayQuery{Lang: "zh", Date: "2026-12-18"}); len(got) != 1 || got[0].Text != "凌晨看星星" || got[0].At.Day() != 18 {
		t.Fatalf("归档被占用后保存计划，18 日事件 = %+v，期望历史日期不变", got)
	}
	if got := p2.DayEvents(plugin.DayQuery{Lang: "zh", Date: "2026-12-17"}); len(got) != 0 {
		t.Fatalf("归档被占用后 17 日不该有事件: %+v", got)
	}
}
