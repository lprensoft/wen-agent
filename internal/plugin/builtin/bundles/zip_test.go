package bundles

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"wen/internal/agentplugin"
	"wen/internal/plugin"
)

// Windows 杀软在 zip 解压后扫描 bundles 目录时可能短暂占用 .op.lock，跨进程锁重试本身没有
// 超时上限，因此安装与卸载的等待窗口放宽到 45 秒，避免高负载全量测试误报超时。
func waitLongAction(t *testing.T, p *Plugin, key string) plugin.ActionState {
	t.Helper()
	deadline := time.Now().Add(45 * time.Second)
	for time.Now().Before(deadline) {
		st, err := p.ActionState(key)
		if err != nil {
			t.Fatal(err)
		}
		if st.Status != plugin.ActionPending {
			return st
		}
		time.Sleep(20 * time.Millisecond)
	}
	st, _ := p.ActionState(key)
	t.Fatalf("操作 45 秒还没结束: %+v", st)
	return st
}

func zipBundleBytes(t *testing.T, name, version string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	put := func(path, body string) {
		w, err := zw.Create(path)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := io.WriteString(w, body); err != nil {
			t.Fatal(err)
		}
	}
	put("plugin.json", fmt.Sprintf(`{
  "$schema": "https://agent-plugins.org/schemas/1.0.0/plugin.schema.json",
  "name": %q,
  "version": %q,
  "description": "for zip upload tests"
}`, name, version))
	put("skills/thing/SKILL.md", "---\nname: thing\ndescription: 做那件事\n---\n正文")
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func countUploadTempDirs(t *testing.T) int {
	t.Helper()
	matches, err := filepath.Glob(filepath.Join(os.TempDir(), "wen-bundle-upload-*"))
	if err != nil {
		t.Fatal(err)
	}
	return len(matches)
}

func TestUploadZipInstallEndToEnd(t *testing.T) {
	base := t.TempDir()
	p := newAt(t, filepath.Join(base, "cfg"))

	zipBytes := zipBundleBytes(t, "uploaded-pack", "1.2.0")
	tempBefore := countUploadTempDirs(t)

	if err := p.StartFileAction(context.Background(), actionInstallZip, bytes.NewReader(zipBytes), "uploaded-pack.zip"); err != nil {
		t.Fatalf("StartFileAction: %v", err)
	}
	// StartFileAction 返回前必须已把流落盘：这里立刻把原字节抹掉，后台安装也不能受影响。
	for i := range zipBytes {
		zipBytes[i] = 0
	}

	st := waitLongAction(t, p, actionInstallZip)
	if st.Status != plugin.ActionDone || !strings.Contains(st.Message, "uploaded-pack") || !strings.Contains(st.Message, "重启") {
		t.Fatalf("install state = %+v", st)
	}
	if _, err := os.Stat(p.store.Path("uploaded-pack")); err != nil {
		t.Fatalf("installed dir missing: %v", err)
	}
	if got := p.names(); len(got) != 1 || got[0] != "uploaded-pack" {
		t.Fatalf("names = %v", got)
	}
	// 临时上传目录随安装结束被清掉（defer 在 finish 之后执行，轮询一小会儿等它收尾）。
	for i := 0; i < 100 && countUploadTempDirs(t) > tempBefore; i++ {
		time.Sleep(10 * time.Millisecond)
	}
	if got := countUploadTempDirs(t); got != tempBefore {
		t.Fatalf("upload temp dirs leaked: before=%d after=%d", tempBefore, got)
	}

	// 卸装后在配置下拉里的候选消失。
	foundOpt := false
	for _, f := range p.ConfigFields() {
		if f.Key != "uninstall_name" {
			continue
		}
		for _, o := range f.Options {
			if o.Value == "uploaded-pack" {
				foundOpt = true
			}
		}
	}
	if !foundOpt {
		t.Fatal("installed package missing from uninstall options")
	}
}

func TestUploadZipBoundariesAndTempCleanup(t *testing.T) {
	p := newAt(t, t.TempDir())

	if err := p.StartFileAction(context.Background(), "unknown_key", bytes.NewReader([]byte("x")), "a.zip"); err == nil {
		t.Fatal("unknown file action key should fail")
	}
	if err := p.StartFileAction(context.Background(), actionInstallZip, bytes.NewReader([]byte("x")), "a.txt"); err == nil || !strings.Contains(err.Error(), ".zip") {
		t.Fatalf("non zip filename should fail: %v", err)
	}
	if st, _ := p.ActionState(actionInstallZip); st.Status != plugin.ActionError {
		t.Fatalf("failed action state = %+v", st)
	}
	if err := p.StartFileAction(context.Background(), actionInstallZip, bytes.NewReader(nil), "empty.zip"); err == nil {
		t.Fatal("empty upload should fail")
	}

	// 大小阈值可调小测试边界：写进去的字节不能超过上限，临时目录也要清掉。
	oldLimit := maxUploadZipBytes
	maxUploadZipBytes = 1024
	defer func() { maxUploadZipBytes = oldLimit }()
	tempBefore := countUploadTempDirs(t)
	if err := p.StartFileAction(context.Background(), actionInstallZip, bytes.NewReader(make([]byte, 2048)), "big.zip"); err == nil || !strings.Contains(err.Error(), "大小上限") {
		t.Fatalf("oversize upload should fail, got %v", err)
	}
	if got := countUploadTempDirs(t); got != tempBefore {
		t.Fatalf("temp dir leaked after reject: before=%d after=%d", tempBefore, got)
	}
	maxUploadZipBytes = oldLimit

	// 之前几次同步失败没有卡住 actRunning，坏 zip 仍能进入后台并干净报错。
	bad := bytes.NewReader([]byte("not a zip at all"))
	if err := p.StartFileAction(context.Background(), actionInstallZip, bad, "broken.zip"); err != nil {
		t.Fatalf("staging valid stream failed: %v", err)
	}
	st := waitLongAction(t, p, actionInstallZip)
	if st.Status != plugin.ActionError || len(p.names()) != 0 {
		t.Fatalf("corrupt zip result = %+v names=%v", st, p.names())
	}
	for i := 0; i < 200 && countUploadTempDirs(t) > tempBefore; i++ {
		time.Sleep(10 * time.Millisecond)
	}
	if got := countUploadTempDirs(t); got != tempBefore {
		t.Fatalf("temp dir leaked after corrupt zip: before=%d after=%d", tempBefore, got)
	}
}

func TestUninstallAction(t *testing.T) {
	base := t.TempDir()
	p := newAt(t, filepath.Join(base, "cfg"))
	zipBytes := zipBundleBytes(t, "pack-one", "1.0.0")
	if err := p.StartFileAction(context.Background(), actionInstallZip, bytes.NewReader(zipBytes), "pack-one.zip"); err != nil {
		t.Fatal(err)
	}
	if st := waitLongAction(t, p, actionInstallZip); st.Status != plugin.ActionDone {
		t.Fatalf("install state: %+v", st)
	}
	name := "pack-one"

	// 造一份 PLUGIN_DATA 与绑定更新源，验证卸载清掉来源但保留数据目录。
	dataDir := agentplugin.DataDir(p.baseDir, name)
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(dataDir, "keep-me.txt")
	if err := os.WriteFile(marker, []byte("data"), 0o644); err != nil {
		t.Fatal(err)
	}
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	if err := p.store.Track(name, "https://example.com/update.json", base64.StdEncoding.EncodeToString(pub)); err != nil {
		t.Fatalf("Track: %v", err)
	}

	// 空草稿不回落到已保存的 uninstall_name：防止误删上次选过的包。
	p.mu.Lock()
	p.saved["uninstall_name"] = name
	p.mu.Unlock()
	emptyCtx := plugin.WithActionValues(context.Background(), map[string]any{"uninstall_name": ""})
	if err := p.StartAction(emptyCtx, actionUninstall); err == nil {
		t.Fatal("empty uninstall_name draft must not fall back to saved value")
	}
	if _, err := os.Stat(p.store.Path(name)); err != nil {
		t.Fatal("package removed by rejected action")
	}

	// 选好包名后真正卸载：包目录与更新来源清掉，数据目录保留。
	ctx := plugin.WithActionValues(context.Background(), map[string]any{"uninstall_name": name})
	if err := p.StartAction(ctx, actionUninstall); err != nil {
		t.Fatalf("StartAction uninstall: %v", err)
	}
	st := waitLongAction(t, p, actionUninstall)
	if st.Status != plugin.ActionDone || !strings.Contains(st.Message, "已卸载") {
		t.Fatalf("uninstall state = %+v", st)
	}
	if _, err := os.Stat(p.store.Path(name)); !os.IsNotExist(err) {
		t.Fatalf("package dir still present: %v", err)
	}
	if src, err := p.store.Source(name); err != nil || src != nil {
		t.Fatalf("update source not cleared: %+v %v", src, err)
	}
	if _, err := os.Stat(marker); err != nil {
		t.Fatalf("PLUGIN_DATA marker lost: %v", err)
	}

	// uninstall_name 是只作操作入参的临时下拉（ActionOnly）：不在候选里的包不保留，
	// 但也不参与 NormalizeConfig 输出与持久化校验。
	fields := p.ConfigFields()
	for _, f := range fields {
		if f.Key == "uninstall_name" {
			if !f.ActionOnly {
				t.Fatal("uninstall_name must be ActionOnly so it is never persisted")
			}
			for _, o := range f.Options {
				if o.Value == name {
					t.Fatal("uninstalled package still listed in current options")
				}
			}
		}
	}
	cfgOut, err := plugin.NormalizeConfig(fields, map[string]any{"uninstall_name": name})
	if err != nil {
		t.Fatalf("NormalizeConfig rejected ActionOnly field value: %v", err)
	}
	if _, ok := cfgOut["uninstall_name"]; ok {
		t.Fatalf("ActionOnly uninstall_name leaked into normalized config: %+v", cfgOut)
	}

	// 对不存在的包再次卸载：后台 Remove 报错并进入 ActionError。
	if err := p.StartAction(ctx, actionUninstall); err != nil {
		t.Fatal(err)
	}
	if st := waitLongAction(t, p, actionUninstall); st.Status != plugin.ActionError {
		t.Fatalf("second uninstall should error: %+v", st)
	}

	// 英文本地化后的确认文案与按钮文案是英文。
	lst := plugin.Localize("en", []plugin.Status{{
		Name: "bundles", Description: p.Description(), Actions: p.Actions(), ConfigFields: fields,
	}})
	for _, a := range lst[0].Actions {
		if a.Key == actionUninstall && (strings.Contains(a.Label, "卸载") || strings.Contains(a.Confirm, "确定")) {
			t.Fatalf("uninstall metadata not localized to English: %+v", a)
		}
	}
}
