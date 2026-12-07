package privatefs

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestHardenExistingTree(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows 不区分权限位")
	}
	root := filepath.Join(t.TempDir(), "private")
	if err := os.MkdirAll(filepath.Join(root, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(root, "a.jsonl")
	sub := filepath.Join(root, "sub", "b.md")
	if err := os.WriteFile(file, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(sub, []byte("x"), 0o640); err != nil {
		t.Fatal(err)
	}
	// 显式设权，避免测试进程的 umask 让上游写出的初始权限不一致。
	for path, mode := range map[string]os.FileMode{
		root: 0o755, filepath.Join(root, "sub"): 0o755, file: 0o644, sub: 0o640,
	} {
		if err := os.Chmod(path, mode); err != nil {
			t.Fatal(err)
		}
	}

	Harden(root)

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
	check(root, 0o700)
	check(filepath.Join(root, "sub"), 0o700)
	check(file, 0o600)
	check(sub, 0o600)
}

// 链接指向的文件不属于这棵树，不能因为扫到链接就改掉外面那个文件的权限。
func TestHardenSkipsSymlinkTarget(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows 的权限位与符号链接行为不适用")
	}
	outsideDir := t.TempDir()
	outside := filepath.Join(outsideDir, "outside.txt")
	if err := os.WriteFile(outside, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(outside, 0o644); err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(t.TempDir(), "private")
	if err := os.MkdirAll(root, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(root, "link")); err != nil {
		t.Fatal(err)
	}

	Harden(root)

	info, err := os.Stat(outside)
	if err != nil {
		t.Fatal(err)
	}
	if got := info.Mode().Perm(); got != 0o644 {
		t.Errorf("链接目标权限被改了：%o", got)
	}
}

// Clean 是字面计算；link/../ 这类路径在内核里解析到的是另一个目录。
// 两边都存在时，身份不一致必须跳过，不能改到清理后那套数据。
func TestHardenSkipsWhenCleanChangesObject(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows 的权限位与符号链接行为不适用")
	}
	base := t.TempDir()
	sep := string(filepath.Separator)
	linkTarget := filepath.Join(base, "b", "sub")
	if err := os.MkdirAll(linkTarget, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(linkTarget, base+sep+"link"); err != nil {
		t.Fatal(err)
	}
	// 内核实际访问：base/link/../sessions -> base/b/sessions
	actualDir := filepath.Join(base, "b", "sessions")
	actualFile := filepath.Join(actualDir, "a.md")
	// Clean 得到的：base/sessions
	cleanDir := filepath.Join(base, "sessions")
	cleanFile := filepath.Join(cleanDir, "b.md")
	for _, d := range []string{actualDir, cleanDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, f := range []string{actualFile, cleanFile} {
		if err := os.WriteFile(f, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for path, mode := range map[string]os.FileMode{
		actualDir: 0o755, cleanDir: 0o755, actualFile: 0o644, cleanFile: 0o644,
	} {
		if err := os.Chmod(path, mode); err != nil {
			t.Fatal(err)
		}
	}

	original := base + sep + "link" + sep + ".." + sep + "sessions"
	Harden(original)

	for _, c := range []struct {
		path string
		want os.FileMode
	}{
		{actualDir, 0o755}, {actualFile, 0o644},
		{cleanDir, 0o755}, {cleanFile, 0o644},
	} {
		info, err := os.Stat(c.path)
		if err != nil {
			t.Fatal(err)
		}
		if got := info.Mode().Perm(); got != c.want {
			t.Errorf("%s 权限 = %o，want %o", c.path, got, c.want)
		}
	}
}

// 根路径本身是链接时整棵树都不碰：它可能指向用户共享的目录。
func TestHardenSkipsSymlinkedRoot(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows 的权限位与符号链接行为不适用")
	}
	target := filepath.Join(t.TempDir(), "shared")
	if err := os.MkdirAll(target, 0o755); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(target, "a.md")
	if err := os.WriteFile(file, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(target, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(file, 0o644); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}

	for _, root := range []string{link, link + string(filepath.Separator)} {
		Harden(root)
	}
	check := func(path string, want os.FileMode) {
		t.Helper()
		info, err := os.Lstat(path)
		if err != nil {
			t.Fatal(err)
		}
		if got := info.Mode().Perm(); got != want {
			t.Errorf("%s 权限 = %o，want %o", path, got, want)
		}
	}
	check(target, 0o755)
	check(file, 0o644)
}
