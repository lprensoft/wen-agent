package server

import (
	"os/exec"
	"testing"
)

// TestVoiceWebUI 运行 voice_webui.test.cjs，验证语音气泡渲染、签名、流式复用与重绘。
func TestVoiceWebUI(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("未找到 node，跳过语音 Web UI 测试脚本")
	}
	out, err := exec.Command(node, "--test", "voice_webui.test.cjs").CombinedOutput()
	if err != nil {
		t.Fatalf("语音 Web UI 测试失败: %v\n%s", err, out)
	}
}
