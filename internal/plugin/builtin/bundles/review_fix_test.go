package bundles

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"wen/internal/agentplugin"
	"wen/internal/plugin"
)

// 回归问题 1：上传完成、后台 runInstall 尚未结束时更新进度不能释放 actRunning。
func TestUploadProgressDoesNotReleaseActionLock(t *testing.T) {
	base := t.TempDir()
	cfgBase := filepath.Join(base, "cfg")
	p := newAt(t, cfgBase)

	// 先由本测试持有跨进程更新锁 .op.lock：Install 内的 acquireUpdateLock 会按 50ms
	// 重试阻塞住，从而精确造出「后台安装已经开始但未完成」的窗口。
	updatesDir := filepath.Join(p.store.Dir(), ".updates")
	if err := os.MkdirAll(updatesDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(updatesDir, ".op.lock"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	release, locked, err := agentplugin.LockUpdates(context.Background(), "zh", cfgBase)
	if err != nil || !locked {
		t.Fatalf("LockUpdates: locked=%v err=%v", locked, err)
	}

	zipBytes := zipBundleBytes(t, "blocked-pack", "1.0.0")
	if err := p.StartFileAction(context.Background(), actionInstallZip, bytes.NewReader(zipBytes), "blocked-pack.zip"); err != nil {
		release()
		t.Fatalf("StartFileAction: %v", err)
	}

	// 等进度从「接收上传」推进到「正在安装 …」，确认 progress 已经执行过。
	deadline := time.Now().Add(5 * time.Second)
	for {
		st, err := p.ActionState(actionInstallZip)
		if err != nil {
			release()
			t.Fatal(err)
		}
		if st.Status == plugin.ActionPending && strings.Contains(st.Message, "正在安装") {
			break
		}
		if time.Now().After(deadline) {
			release()
			t.Fatalf("progress never reached install step: %+v", st)
		}
		time.Sleep(10 * time.Millisecond)
	}

	// 此时后台 runInstall 仍被 .op.lock 挡住：刷新互斥必须仍生效，不能抢占序号。
	p.mu.Lock()
	runningDuringInstall := p.actRunning
	p.mu.Unlock()
	if !runningDuringInstall {
		release()
		t.Fatal("actRunning was cleared while background install still running")
	}
	err = p.StartAction(context.Background(), actionRefresh)
	if err == nil || !strings.Contains(err.Error(), "在进行") {
		release()
		t.Fatalf("refresh during pending install must be rejected as busy, got %v", err)
	}
	stAfter, _ := p.ActionState(actionInstallZip)
	if stAfter.Status != plugin.ActionPending || !strings.Contains(stAfter.Message, "正在安装") {
		release()
		t.Fatalf("blocked progress state was clobbered: %+v", stAfter)
	}

	release()
	st := waitLongAction(t, p, actionInstallZip)
	if st.Status != plugin.ActionDone || !strings.Contains(st.Message, "blocked-pack") {
		t.Fatalf("final install result lost: %+v", st)
	}
	if _, err := os.Stat(p.store.Path("blocked-pack")); err != nil {
		t.Fatalf("installed dir missing after lock release: %v", err)
	}
}

func TestProgressHelperOnlyMovesMatchingRunningSeq(t *testing.T) {
	p := newAt(t, t.TempDir())
	seq, err := p.begin(plugin.ActionState{Status: plugin.ActionPending, Message: "first"})
	if err != nil {
		t.Fatal(err)
	}
	p.progress(seq, "uploaded, installing")
	st, _ := p.ActionState(actionInstall)
	if st.Message != "uploaded, installing" || st.Status != plugin.ActionPending {
		t.Fatalf("progress state = %+v", st)
	}
	p.finish(seq, plugin.ActionState{Status: plugin.ActionDone, Message: "done"})
	// 旧序号过期后 progress 不应覆盖新任务状态
	p.progress(seq, "stale")
	p.mu.Lock()
	cur := p.actState.Message
	p.mu.Unlock()
	if cur != "done" {
		t.Fatalf("stale progress overwrote finished state: %q", cur)
	}
}

// 回归问题 2：卸载目标不持久化；即便旧状态文件已被写入过期的 uninstall_name，
// 冷启动在 Init 之前跑 NormalizeConfig 也不能把整份配置退回默认（auto_check / check_hours 不丢）。
func TestUninstallTargetColdStartConfigPreserved(t *testing.T) {
	base := t.TempDir()
	statePath := filepath.Join(base, "plugins.state.json")

	m := plugin.NewManager(plugin.InitContext{}, statePath)
	p1 := New("", base)
	if err := m.Register(p1, plugin.PluginConfig{Enabled: true}); err != nil {
		t.Fatal(err)
	}
	m.Resolve()
	if err := m.SetConfig("bundles", map[string]any{
		"auto_check": false, "check_hours": 33, "uninstall_name": "some-pack",
	}); err != nil {
		t.Fatalf("SetConfig with ActionOnly value should succeed: %v", err)
	}
	m.StopAll()

	// 模拟用户点了保存后状态文件里留有 uninstall_name（包括未来被卸载的包名）。
	raw, err := os.ReadFile(statePath)
	if err != nil {
		t.Fatal(err)
	}
	var state map[string]map[string]any
	if err := json.Unmarshal(raw, &state); err != nil {
		t.Fatal(err)
	}
	cfg := state["bundles"]["config"].(map[string]any)
	if _, present := cfg["uninstall_name"]; present {
		t.Fatalf("ActionOnly uninstall_name was persisted: %v", cfg)
	}
	cfg["uninstall_name"] = "already-uninstalled-pack"
	polluted, _ := json.MarshalIndent(state, "", "  ")
	if err := os.WriteFile(statePath, polluted, 0600); err != nil {
		t.Fatal(err)
	}

	// 全新进程冷启动：Init 前 Manager 用持久化 JSON 校验配置。
	m2 := plugin.NewManager(plugin.InitContext{}, statePath)
	p2 := New("", base)
	if err := m2.Register(p2, plugin.PluginConfig{Enabled: true}); err != nil {
		t.Fatal(err)
	}
	m2.Resolve()
	defer m2.StopAll()

	p2.mu.Lock()
	autoCheck, hours := p2.autoCheck, p2.interval
	p2.mu.Unlock()
	if autoCheck != false || hours != 33*time.Hour {
		t.Fatalf("cold start lost persisted config: auto_check=%v interval=%v (want false, 33h)", autoCheck, hours)
	}
}
