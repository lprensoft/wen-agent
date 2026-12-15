package plugin

import "context"

// turnScopeKey 是轮次插件快照在 ctx 中的键。
type turnScopeKey struct{}

// turnScope 是轮次开始时启用的收尾观察者快照。插件开关可以在轮次中途变化，但
// 已经参与这一轮的工作（尤其是已经执行过的工具）需要在轮次收尾时得到结算：
// 中途被禁用但未被 Stop 的插件仍会收到收尾；已被 Stop 的（Stoppable）不再回调。
type turnScope struct {
	m         *Manager
	observers []named[TurnObserver]
	aborts    []named[TurnAbortObserver]
}

// WithTurnScope 在轮次开始时抓下当前启用的收尾观察者并放进 ctx。
// Agent 在轮次真正开始（用户消息落盘之前）调用一次，之后收尾时据此补上中途
// 被禁用但尚未停止的参与插件。
func (m *Manager) WithTurnScope(ctx context.Context) context.Context {
	return context.WithValue(ctx, turnScopeKey{}, &turnScope{
		m:         m,
		observers: enabledAs[TurnObserver](m),
		aborts:    enabledAs[TurnAbortObserver](m),
	})
}

// turnScopeFrom 取出属于这个 Manager 的轮次快照。
func turnScopeFrom(ctx context.Context, m *Manager) (*turnScope, bool) {
	sc, ok := ctx.Value(turnScopeKey{}).(*turnScope)
	if !ok || sc == nil || sc.m != m {
		return nil, false
	}
	return sc, true
}

// inited 报告插件此刻是否仍处于初始化状态：被禁用但未实现 Stoppable 的插件
// inited 仍为真，收尾时据此判断能否送达；已经 Stop 的插件不再回调。
func (m *Manager) inited(name string) bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	e := m.entries[name]
	return e != nil && e.inited
}
