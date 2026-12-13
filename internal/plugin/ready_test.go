package plugin

import (
	"context"
	"testing"
)

// 取消之后不能再放行：ready 已关闭与 ctx 已取消同时成立时，select 会随机选分支。
func TestWaitReadyRespectsCancellation(t *testing.T) {
	closed := make(chan struct{})
	close(closed)

	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	if WaitReady(canceled, nil) {
		t.Error("已取消且 ready 为 nil 时不该放行")
	}
	if WaitReady(canceled, closed) {
		t.Error("已取消且 ready 已关闭时不该放行")
	}

	if !WaitReady(context.Background(), nil) {
		t.Error("nil ready 在没有取消时应视为已就绪")
	}
	if !WaitReady(context.Background(), closed) {
		t.Error("ready 已关闭时应放行")
	}

	// 等待期间取消：不能因为 ready 稍后关闭就漏掉这次取消。
	open := make(chan struct{})
	ctx, cancelWait := context.WithCancel(context.Background())
	done := make(chan bool, 1)
	go func() { done <- WaitReady(ctx, open) }()
	cancelWait()
	if <-done {
		t.Error("等待期间取消后应返回 false")
	}
}
