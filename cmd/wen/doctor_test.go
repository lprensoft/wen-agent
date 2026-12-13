package main

import (
	"fmt"
	"net"
	"os"
	"path/filepath"
	"testing"
)

func TestDirCheckCreatesAndWrites(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "nested", "logs")
	status, detail := dirCheck(dir)
	if status != doctorOK || detail != dir {
		t.Fatalf("dirCheck = %d, %q", status, detail)
	}
	if _, err := os.Stat(dir); err != nil {
		t.Errorf("目录应被建出来: %v", err)
	}
}

func TestDirCheckReportsUnwritable(t *testing.T) {
	// 用一个普通文件占住目录路径：MkdirAll 与 CreateTemp 都会失败。
	file := filepath.Join(t.TempDir(), "not-a-dir")
	if err := os.WriteFile(file, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	status, detail := dirCheck(file)
	if status != doctorFail || detail == "" {
		t.Fatalf("dirCheck = %d, %q，应失败并带上原因", status, detail)
	}
}

func TestPortOf(t *testing.T) {
	cases := map[string]string{
		"127.0.0.1:8080": "8080",
		"0.0.0.0:8080":   "8080",
		"[::1]:8080":     "8080",
		"bad":            "",
		"":               "",
	}
	for addr, want := range cases {
		if got := portOf(addr); got != want {
			t.Errorf("portOf(%q) = %q，want %q", addr, got, want)
		}
	}
}

// 真实跑一遍 doctor：没有模型时必须失败，且全程不碰网络（端口只做本地 bind）。
func TestRunDoctorReportsMissingModel(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Skipf("无法取得空闲端口: %v", err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()

	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	body := fmt.Sprintf("server:\n  host: 127.0.0.1\n  port: %d\n", port)
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}

	old := uiLang
	t.Cleanup(func() { uiLang = old })
	if err := runDoctor([]string{"-c", path}); err == nil {
		t.Fatal("没有模型时 doctor 应失败")
	}
}

func TestJoinNames(t *testing.T) {
	if got := joinNames([]string{"a", "b"}); got != "a"+tr("cli.doctor.name_sep", "、")+"b" {
		t.Errorf("joinNames = %q", got)
	}
}
