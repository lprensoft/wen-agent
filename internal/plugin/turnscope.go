package plugin

import "context"

// turnScopeKey 是轮次插件快照在 ctx 中的键。
type turnScopeKey struct{}

// turnScope 记录一轮对话的插件参与情况：轮次开始时启用的收尾观察者，以及收集
// TurnPrompts 时实际征询过的插件。插件开关可以在轮次中途变化，但已经参与这一轮
// 的工作（尤其是已经执行过的工具）需要在轮次收尾时得到结算：中途被禁用但未被
// Stop 的插件仍会收到收尾；已被 Stop 的（Stoppable）不再回调。
type turnScope struct {
	m            *Manager
	observers    map[string]bool // 轮次开始时启用的 TurnObserver
	aborts       map[string]bool // 轮次开始时启用的 TurnAbortObserver
	participants map[string]bool // TurnPrompt 实际征询过的插件
}

// WithTurnScope 在轮次开始时抓下当前启用的收尾观察者并放进 ctx。
func (m *Manager) WithTurnScope(ctx context.Context) context.Context {
	sc := &turnScope{
		m:            m,
		observers:    map[string]bool{},
		aborts:       map[string]bool{},
		participants: map[string]bool{},
	}
	m.mu.RLock()
	for _, name := range m.order {
		e := m.entries[name]
		if e == nil || !e.enabled {
			continue
		}
		if _, ok := any(e.plugin).(TurnObserver); ok {
			sc.observers[name] = true
		}
		if _, ok := any(e.plugin).(TurnAbortObserver); ok {
			sc.aborts[name] = true
		}
	}
	m.mu.RUnlock()
	return context.WithValue(ctx, turnScopeKey{}, sc)
}

// turnScopeFrom 取出属于这个 Manager 的轮次状态。
func turnScopeFrom(ctx context.Context, m *Manager) (*turnScope, bool) {
	sc, ok := ctx.Value(turnScopeKey{}).(*turnScope)
	if !ok || sc == nil || sc.m != m {
		return nil, false
	}
	return sc, true
}

// recordTurnParticipant 登记本轮 TurnPrompt 实际征询过的插件：开关可能恰好在轮次
// 开始时与征询之间变化，实际参与本轮的插件不能因为不在初始快照里就漏掉收尾。
func (m *Manager) recordTurnParticipant(ctx context.Context, name string) {
	if sc, ok := turnScopeFrom(ctx, m); ok {
		sc.participants[name] = true
	}
}

// turnObservers 返回本轮应收到成功收尾的 TurnObserver（按注册顺序、去重）：
// 此刻启用的、轮次开始时快照里仍处于初始化状态的，以及 TurnPrompt 实际征询过且
// 仍处于初始化状态的。
func (m *Manager) turnObservers(ctx context.Context) []named[TurnObserver] {
	return turnParticipantsAs[TurnObserver](m, ctx, func(sc *turnScope) map[string]bool { return sc.observers })
}

// turnAbortObservers 与 turnObservers 相同，面向失败收尾。
func (m *Manager) turnAbortObservers(ctx context.Context) []named[TurnAbortObserver] {
	return turnParticipantsAs[TurnAbortObserver](m, ctx, func(sc *turnScope) map[string]bool { return sc.aborts })
}

func turnParticipantsAs[T any](m *Manager, ctx context.Context, snapshot func(*turnScope) map[string]bool) []named[T] {
	sc, ok := turnScopeFrom(ctx, m)
	m.mu.RLock()
	defer m.mu.RUnlock()
	var out []named[T]
	for _, name := range m.order {
		e := m.entries[name]
		if e == nil {
			continue
		}
		eligible := e.enabled
		if !eligible && e.inited && ok && (snapshot(sc)[name] || sc.participants[name]) {
			eligible = true
		}
		if !eligible {
			continue
		}
		if impl, is := any(e.plugin).(T); is {
			out = append(out, named[T]{name: name, impl: impl})
		}
	}
	return out
}
