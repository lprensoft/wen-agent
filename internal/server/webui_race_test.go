package server

import (
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
)

// TestWebUIRaceRegression 运行 testdata/webui_race.mjs：
// 脚本从 internal/server/webui/app.js 抽取真实函数，在最小 DOM/fetch 桩里
// 校验迟到轮询、已删会话与插件配置弹窗的竞态。未安装 Node 的环境跳过。
func TestWebUIRaceRegression(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("未找到 node，跳过 Web UI 竞态回归脚本")
	}
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("无法定位测试文件目录")
	}
	script := filepath.Join(filepath.Dir(file), "testdata", "webui_race.mjs")
	out, err := exec.Command(node, script).CombinedOutput()
	if err != nil {
		t.Fatalf("Web UI 竞态回归脚本失败: %v\n%s", err, out)
	}
}
