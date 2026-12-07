package plugin

import "errors"

// Retryable 把一个工具错误标记为「可以用同样的参数安全重试」。
//
// 工具错误默认不可重试：它可能表示「已经送达但平台没有确认」，也可能表示「用户刚刚
// 拒绝」，重试会重复副作用或再打扰一次。只有工具自己判断这次失败确实没有完成、
// 重试的收益大于重复风险时（命令非零退出或超时、临时连接失败）才用这个包一层。
func Retryable(err error) error {
	if err == nil {
		return nil
	}
	return &retryableError{err: err}
}

type retryableError struct{ err error }

func (e *retryableError) Error() string { return e.err.Error() }
func (e *retryableError) Unwrap() error { return e.err }
func (e *retryableError) Retryable() bool {
	return true
}

// IsRetryable 报告这次工具失败是否被标记为可安全重试。
func IsRetryable(err error) bool {
	var r interface{ Retryable() bool }
	return errors.As(err, &r) && r.Retryable()
}
