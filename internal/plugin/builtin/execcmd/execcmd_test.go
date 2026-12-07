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
	if err == nil || !plugin.IsRetryable(err) {
		t.Fatalf("非零退出应返回可重试的错误，实际 err=%v", err)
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

// 命令非零退出时，既有输出和明确的失败状态都要回到模型；标记为可重试，
// 服务恢复后模型才能用原参数再跑一次，而不是被护栏当成「已经做成」。
func TestExecCommandExitIsRetryableWithOutput(t *testing.T) {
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
	if err == nil || !plugin.IsRetryable(err) {
		t.Fatalf("非零退出应返回可重试的错误，实际 err=%v", err)
	}
	if !strings.Contains(result, "hello") {
		t.Errorf("输出应保留：%q", result)
	}
	if !strings.Contains(err.Error(), "7") {
		t.Errorf("错误应带状态码：%v", err)
	}
}

// 超时与入口拦截要能区分：它是一次已经发生过、但没有成功的执行，可以重试。
func TestExecCommandTimeoutIsRetryable(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("cmd 的子进程在超时后不一定随之退出，Unix 用 sh 覆盖这条路径")
	}
	p := New()
	if err := p.Init(plugin.InitContext{Workdir: t.TempDir()}, map[string]any{"timeout_seconds": 1}); err != nil {
		t.Fatal(err)
	}
	args, _ := json.Marshal(map[string]string{"command": "sleep 2"})
	_, err := p.Tools()[0].Execute(context.Background(), args)
	if err == nil || !plugin.IsRetryable(err) || !strings.Contains(err.Error(), "超时") {
		t.Fatalf("超时应返回可重试的错误，实际 err=%v", err)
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
