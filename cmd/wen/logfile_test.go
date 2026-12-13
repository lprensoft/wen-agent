package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"wen/internal/config"
)

func TestDailyLogWriterAndLatest(t *testing.T) {
	dir := t.TempDir()
	w, err := newDailyLogWriter(dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write([]byte("hello\n")); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}

	path := filepath.Join(dir, logFileName(time.Now()))
	raw, err := os.ReadFile(path)
	if err != nil || string(raw) != "hello\n" {
		t.Fatalf("日志内容 = %q, %v", raw, err)
	}
	if got := latestLogFile(dir); got != path {
		t.Errorf("latestLogFile = %q，want %q", got, path)
	}
}

func TestPruneOldLogs(t *testing.T) {
	dir := t.TempDir()
	now := time.Now()
	old := filepath.Join(dir, logFileName(now.AddDate(0, 0, -logKeepDays)))
	keep := filepath.Join(dir, logFileName(now.AddDate(0, 0, -(logKeepDays-1))))
	other := filepath.Join(dir, "notes.txt")
	for _, p := range []string{old, keep, other} {
		if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	pruneOldLogs(dir, now)

	if _, err := os.Stat(old); !os.IsNotExist(err) {
		t.Errorf("超过保留期的日志应被删除: %v", err)
	}
	if _, err := os.Stat(keep); err != nil {
		t.Errorf("保留期内的日志不该被删: %v", err)
	}
	if _, err := os.Stat(other); err != nil {
		t.Errorf("不认识的文件不该被删: %v", err)
	}
}

// 目录名里带 wen- 但不是日期的，不能被当成日志清掉。
func TestPruneIgnoresNonDateNames(t *testing.T) {
	dir := t.TempDir()
	keep := filepath.Join(dir, "wen-notes.log")
	if err := os.WriteFile(keep, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	pruneOldLogs(dir, time.Now())
	if _, err := os.Stat(keep); err != nil {
		t.Errorf("非日期命名的文件不该被删: %v", err)
	}
	if got := latestLogFile(dir); got != "" {
		t.Errorf("latestLogFile = %q，非日期文件不算日志", got)
	}
}

func TestLogDirForConfig(t *testing.T) {
	dir := t.TempDir()
	got := logDirFor(&config.Config{BaseDir: dir})
	if !strings.HasSuffix(got, string(filepath.Separator)+"logs") {
		t.Errorf("logDirFor = %q", got)
	}
}
