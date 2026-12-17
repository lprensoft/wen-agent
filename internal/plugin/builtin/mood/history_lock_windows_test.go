//go:build windows

package mood

import (
	"os"
	"syscall"
	"testing"
	"time"
)

// lockMoodFile 以不共享的方式独占打开文件，模拟 Windows 上文件被短暂占用：
// 占用期间的读取会失败。返回的函数释放占用。
func lockMoodFile(t *testing.T, path string) func() {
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

// 历史文件被短暂占用时这次变化不丢：先记进待写文件，解锁后读取看得到，
// 重启时补写进历史并清空待写；恢复写入后继续变化不会重复。
func TestMoodHistoryChangeSurvivesLockedHistory(t *testing.T) {
	now := time.Now()
	stateDir := t.TempDir()
	p := dayTestPluginAt(t, stateDir)
	st := p.storeFor("")
	if _, _, err := st.Apply(20, 30, 0, "第一次开心", now.Add(-3*time.Minute)); err != nil {
		t.Fatal(err)
	}
	unlock := lockMoodFile(t, st.historyPath())
	if _, _, err := st.Apply(-20, 30, 0, "中间难过", now.Add(-2*time.Minute)); err != nil {
		unlock()
		t.Fatal(err)
	}
	unlock()
	entries, err := st.History()
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 2 || entries[0].Reason != "第一次开心" || entries[1].Reason != "中间难过" {
		t.Fatalf("占用期间的历史 = %+v，期望旧记录保留且新变化在待写里", entries)
	}
	p2 := dayTestPluginAt(t, stateDir)
	st2 := p2.storeFor("")
	entries, err = st2.History()
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 2 || entries[0].Reason != "第一次开心" || entries[1].Reason != "中间难过" {
		t.Fatalf("重启补写后的历史 = %+v，期望两条", entries)
	}
	pf, err := st2.loadPendingHistory()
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
		t.Fatalf("恢复写入后的历史 = %+v，期望三条", entries)
	}
}

// 固定时钟下同一时刻的记录在历史与待写交替受阻后补写：仍按实际发生顺序排列，
// 不能出现第 1、3、2 次。
func TestMoodHistorySameTimestampPreservesOccurrenceOrder(t *testing.T) {
	t0 := time.Now()
	stateDir := t.TempDir()
	p := dayTestPluginAt(t, stateDir)
	st := p.storeFor("")
	// 第 1 次直接写入历史：0→20。
	if _, _, err := st.Apply(20, 30, 0, "第一次", t0); err != nil {
		t.Fatal(err)
	}
	// 第 2 次历史写不进，进入待写：20→0。
	block := st.historyPath() + ".tmp"
	if err := os.MkdirAll(block, 0o700); err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.Apply(-20, 30, 0, "第二次", t0); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(block); err != nil {
		t.Fatal(err)
	}
	// 第 3 次待写文件被占用读不到（历史可写）：0→20 直接进历史，待写里的第 2 次还在。
	unlock := lockMoodFile(t, st.historyPendingPath())
	if _, _, err := st.Apply(20, 30, 0, "第三次", t0); err != nil {
		unlock()
		t.Fatal(err)
	}
	unlock()
	p2 := dayTestPluginAt(t, stateDir)
	entries, err := p2.storeFor("").History()
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"第一次", "第二次", "第三次"}
	if len(entries) != len(want) {
		t.Fatalf("补写后的历史 = %+v，期望三次变化", entries)
	}
	for i, w := range want {
		if entries[i].Reason != w {
			t.Fatalf("第 %d 条 = %q，期望 %q；完整顺序 %+v", i+1, entries[i].Reason, w, entries)
		}
	}
	if entries[0].From != 0 || entries[0].To != 20 ||
		entries[1].From != 20 || entries[1].To != 0 ||
		entries[2].From != 0 || entries[2].To != 20 {
		t.Fatalf("历史数值顺序 = %+v，期望 0→20→0→20", entries)
	}
}
