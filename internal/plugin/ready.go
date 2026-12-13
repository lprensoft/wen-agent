package plugin

import "context"

// WaitReady 等到运行时装配完成（依赖裁决、插件初始化与 Agent 发布）。
//
// 插件在 Init 里就启动后台循环、消费外部输入时，应先调用它：ready 为 nil 表示
// 没有这个信号（测试或独立使用），按已就绪处理；ctx 结束时返回 false，调用方
// 应退出循环而不是继续启动。
func WaitReady(ctx context.Context, ready <-chan struct{}) bool {
	if ready == nil {
		return true
	}
	select {
	case <-ready:
		return true
	case <-ctx.Done():
		return false
	}
}
