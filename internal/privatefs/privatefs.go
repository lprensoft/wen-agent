// Package privatefs 收紧应用自管目录树的权限：目录 0700、普通文件 0600。
//
// 写路径各自用 0700 / 0600 只保证新文件；升级前留下的 0755 目录与 0644 文件不会
// 因为一次 MkdirAll 或 WriteFile 自动改变。这里在启动/初始化时把它们扫一遍，
// 让历史正文与附件回到同一档。
//
// 不做的事：不创建目录、不跟随符号链接、不碰特殊文件、不返回错误。收紧是尽力而为，
// 失败不该阻断启动。Windows 上权限位没有意义，直接返回。
package privatefs

import (
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
)

// Harden 把 root 及其下已有的目录收紧到 0700、普通文件收紧到 0600。
// root 不存在或不可读时静默返回。
func Harden(root string) {
	if root == "" || runtime.GOOS == "windows" {
		return
	}
	// Clean 去掉末尾分隔符，也让 Lstat 不会跟随最后的符号链接。但路径里若有
	// link/../ 这种组合，Clean 是字面计算，和内核对 link 的解析可能落到不同目录；
	// 身份不一致时宁可跳过，也不能改到另一套数据。
	orig := root
	root = filepath.Clean(root)
	if root != orig && !SameObject(orig, root) {
		return
	}
	info, err := os.Lstat(root)
	if err != nil {
		return
	}
	if info.Mode()&os.ModeSymlink != 0 {
		// 根路径本身是链接时不处理：它指向的可能是用户共享的目录，改权会影响别的使用者。
		return
	}
	if !info.IsDir() {
		hardenFile(root, info)
		return
	}
	if info.Mode().Perm() != 0o700 {
		_ = os.Chmod(root, 0o700)
	}
	_ = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil // 单个条目读不到就跳过，别让整棵树停在这里
		}
		if d.Type()&os.ModeSymlink != 0 {
			return nil // 链接指向的可能是别处的文件，不能改它的权限
		}
		info, err := d.Info()
		if err != nil {
			return nil
		}
		if d.IsDir() {
			if info.Mode().Perm()&0o077 != 0 {
				_ = os.Chmod(path, 0o700)
			}
			return nil
		}
		if info.Mode().IsRegular() {
			hardenFile(path, info)
		}
		return nil
	})
}

func hardenFile(path string, info fs.FileInfo) {
	if info.Mode().Perm()&0o077 != 0 {
		_ = os.Chmod(path, 0o600)
	}
}

// SameObject 报告 a 与 b 是否解析到同一个已存在的文件系统对象。
// 用于 Clean 之后确认路径身份没有被 link/../ 这类组合换到另一个目录。
func SameObject(a, b string) bool {
	ai, err := os.Stat(a)
	if err != nil {
		return false
	}
	bi, err := os.Stat(b)
	if err != nil {
		return false
	}
	return os.SameFile(ai, bi)
}
