package plugin

import "context"

// WaitReady 等到运行时装配完成（依赖裁决、插件初始化与 Agent 发布）。
//
// 插件在 Init 里就启动后台循环、消费外部输入时，应先调用它：ready 为 nil 表示
// 没有这个信号（测试或独立使用），按已就绪处理；ctx 已结束（或等待期间结束）时
// 总是返回 false，即使 ready 已经关闭——调用方应退出循环而不是继续启动。
func WaitReady(ctx context.Context, ready <-chan struct{}) bool {
	// 先看是不是已经停了：ready 已关闭与 ctx 已取消同时成立时，select 会随机
	// 选一个分支，放行一个已经停止的插件。nil 的 ready 同样不能绕过取消。
	if ctx.Err() != nil {
		return false
	}
	if ready == nil {
		return true
	}
	select {
	case <-ready:
		return ctx.Err() == nil
	case <-ctx.Done():
		return false
	}
}
