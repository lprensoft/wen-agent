package server

import (
	"os/exec"
	"testing"
)

// TestPluginActionWebUI 运行 action_webui.test.cjs，在最小 DOM/fetch 桩里
// 校验确认弹窗拦截、文件上传端点与普通 JSON 操作分支。未安装 Node 的环境跳过。
func TestPluginActionWebUI(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("未找到 node，跳过插件操作 Web UI 测试脚本")
	}
	out, err := exec.Command(node, "--test", "action_webui.test.cjs").CombinedOutput()
	if err != nil {
		t.Fatalf("插件操作 Web UI 测试失败: %v\n%s", err, out)
	}
}
