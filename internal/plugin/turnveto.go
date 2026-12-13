package plugin

import (
	"context"
	"errors"
)

// ErrTurnVetoed 表示这一轮被发起方叫停：没有调用模型，没有留下消息，轮次结束的通知
// 也没有发。发起方据此回滚为执行而做的状态变更，待办保持待处理。
//
// 与 ErrTurnNotStarted 分工不同：那一个说的是「外部把这一轮拦下了」（预算、限额），
// 处置由发起方决定；这一个说的是「这一轮本来就不该发生」，发起方自己知道原因。
var ErrTurnVetoed = errors.New("轮次被发起方叫停")

// TurnVetoFunc 是发起方为本轮装的否决回调：核心在裁决完可见域、还没落任何东西之前
// 问一次，返回 true 表示这一轮不必发生。
//
// 判据由发起方自己定：它比谁都清楚这一轮该不该跑（要送的东西是不是还对得上这一轮
// 的可见域、这一轮是不是该被让开）。
type TurnVetoFunc func(scope Scope) bool

type turnVetoKey struct{}

// WithTurnVeto 装上本轮的否决回调。
//
// 按请求注入而不是放进 InitContext：否决只对这一轮成立，而插件是进程级单实例，
// 放进 InitContext 就成了「所有轮次都归它管」。
func WithTurnVeto(ctx context.Context, fn TurnVetoFunc) context.Context {
	return context.WithValue(ctx, turnVetoKey{}, fn)
}

// TurnVetoFrom 取出本轮的否决回调；没装返回 nil。
func TurnVetoFrom(ctx context.Context) TurnVetoFunc {
	if fn, ok := ctx.Value(turnVetoKey{}).(TurnVetoFunc); ok {
		return fn
	}
	return nil
}

// Check 在发起方回调异常时也叫停轮次，避免绕过它声明的投递条件。
// panic 经 safelyErr 转成一条普通错误，调用方不能用 errors.Is 把它当成
// 主动让开（ErrTurnVetoed）。
func (fn TurnVetoFunc) Check(lang, origin string, scope Scope) error {
	return safelyErr(lang, origin, "TurnVeto", func() error {
		if fn(scope) {
			return ErrTurnVetoed
		}
		return nil
	})
}
