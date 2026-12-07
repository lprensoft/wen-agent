package sessionsearch

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"wen/internal/plugin"
)

// 升级前留下的归档目录与文件可能还是 0755 / 0644；初始化时按可见域一并收紧。
func TestInitHardensExistingArchives(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows 不区分权限位")
	}
	stateDir := t.TempDir()
	archiveDir := filepath.Join(stateDir, "archives")
	tagged := plugin.DomainDir(archiveDir, "inner")
	if err := os.MkdirAll(tagged, 0o755); err != nil {
		t.Fatal(err)
	}
	files := []string{
		filepath.Join(archiveDir, "a.md"),
		filepath.Join(tagged, "b.md"),
	}
	for _, p := range files {
		if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Chmod(archiveDir, 0o755); err != nil {
		t.Fatal(err)
	}

	p := New()
	if err := p.Init(plugin.InitContext{SessionDir: t.TempDir(), StateDir: stateDir}, nil); err != nil {
		t.Fatal(err)
	}

	check := func(path string, want os.FileMode) {
		t.Helper()
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if got := info.Mode().Perm(); got != want {
			t.Errorf("%s 权限 = %o，want %o", path, got, want)
		}
	}
	check(archiveDir, 0o700)
	check(tagged, 0o700)
	for _, p := range files {
		check(p, 0o600)
	}
}
