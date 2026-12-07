package execcmd

import (
	"context"
	"encoding/json"
	"runtime"
	"strings"
	"testing"
	"unicode/utf8"

	"wen/internal/plugin"
)

func TestExecCommandOutput(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("测试用例针对 Windows cmd")
	}
	p := New()
	if err := p.Init(plugin.InitContext{}, nil); err != nil {
		t.Fatal(err)
	}
	tool := p.Tools()[0]
	args, _ := json.Marshal(map[string]string{"command": "type not_exist_file_xyz.txt"})
	result, err := tool.Execute(context.Background(), args)
	if err == nil {
		t.Fatal("非零退出应返回错误")
	}
	if plugin.IsRetryable(err) {
		t.Fatal("命令可能已产生副作用，不该标记为可重试")
	}
	if !strings.Contains(err.Error(), "命令以状态码") {
		t.Errorf("missing exit status note: %v", err)
	}
	if !utf8.ValidString(result) {
		t.Errorf("result is not valid UTF-8: %q", result)
	}
	if strings.ContainsRune(result, '�') {
		t.Errorf("result contains mojibake: %q", result)
	}
}

// 命令非零退出时，既有输出和明确的失败状态都要回到模型；不标记为可重试，
// 因为命令可能已经产生副作用。
func TestExecCommandExitReportsFailureWithOutput(t *testing.T) {
	p := New()
	if err := p.Init(plugin.InitContext{Workdir: t.TempDir()}, nil); err != nil {
		t.Fatal(err)
	}
	command := "echo hello; exit 7"
	if runtime.GOOS == "windows" {
		command = "echo hello & exit /b 7"
	}
	args, _ := json.Marshal(map[string]string{"command": command})
	result, err := p.Tools()[0].Execute(context.Background(), args)
	if err == nil {
		t.Fatal("非零退出应返回错误")
	}
	if plugin.IsRetryable(err) {
		t.Fatal("命令可能已经产生副作用，不该标记为可重试")
	}
	if !strings.Contains(result, "hello") {
		t.Errorf("输出应保留：%q", result)
	}
	if !strings.Contains(err.Error(), "7") {
		t.Errorf("错误应带状态码：%v", err)
	}
}

// 超时同样不标记为可重试：命令可能执行了一半，原参数重跑会重复副作用。
func TestExecCommandTimeoutReportsFailure(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("cmd 的子进程在超时后不一定随之退出，Unix 用 sh 覆盖这条路径")
	}
	p := New()
	if err := p.Init(plugin.InitContext{Workdir: t.TempDir()}, map[string]any{"timeout_seconds": 1}); err != nil {
		t.Fatal(err)
	}
	args, _ := json.Marshal(map[string]string{"command": "sleep 2"})
	_, err := p.Tools()[0].Execute(context.Background(), args)
	if err == nil || !strings.Contains(err.Error(), "超时") {
		t.Fatalf("超时应返回错误，实际 err=%v", err)
	}
	if plugin.IsRetryable(err) {
		t.Fatal("命令可能已经产生副作用，不该标记为可重试")
	}
}

func TestConfigTimeout(t *testing.T) {
	p := New()
	if err := p.Init(plugin.InitContext{Workdir: "C:\\"}, map[string]any{"timeout_seconds": 5}); err != nil {
		t.Fatal(err)
	}
	if p.timeout.Seconds() != 5 {
		t.Errorf("timeout = %v", p.timeout)
	}
	if p.workdir != "C:\\" {
		t.Errorf("workdir = %q", p.workdir)
	}
}
