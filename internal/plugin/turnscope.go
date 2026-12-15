package plugin

import "context"

// turnScopeKey 是轮次插件快照在 ctx 中的键。
type turnScopeKey struct{}

// turnScope 记录一轮对话的插件参与情况：轮次开始时启用的收尾观察者及其生命周期
// 代数，以及收集 TurnPrompts 时实际征询过的插件及其代数。插件开关可以在轮次中途
// 变化，但已经参与这一轮的工作（尤其是已经执行过的工具）需要在轮次收尾时得到
// 结算：中途被禁用但未被 Stop 的同一实例仍会收到收尾；已被 Stop、或在参与之后
// 又被重新初始化的新实例不接收旧轮次回调。
type turnScope struct {
	m            *Manager
	observers    map[string]uint64 // 轮次开始时启用的 TurnObserver -> 当时的代
	aborts       map[string]uint64 // 轮次开始时启用的 TurnAbortObserver -> 当时的代
	participants map[string]uint64 // TurnPrompt 实际征询过的插件 -> 征询时的代
}

// WithTurnScope 在轮次开始时抓下当前启用的收尾观察者、各自的生命周期代数并放进 ctx。
func (m *Manager) WithTurnScope(ctx context.Context) context.Context {
	sc := &turnScope{
		m:            m,
		observers:    map[string]uint64{},
		aborts:       map[string]uint64{},
		participants: map[string]uint64{},
	}
	m.mu.RLock()
	for _, name := range m.order {
		e := m.entries[name]
		if e == nil || !e.enabled {
			continue
		}
		if _, ok := any(e.plugin).(TurnObserver); ok {
			sc.observers[name] = e.gen
		}
		if _, ok := any(e.plugin).(TurnAbortObserver); ok {
			sc.aborts[name] = e.gen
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

// recordTurnParticipant 登记本轮 TurnPrompt 实际征询过的插件及其代数：开关可能恰好
// 在轮次开始时与征询之间变化，实际参与本轮的插件不能因为不在初始快照里就漏掉收尾；
// 记录代数是为了把结算限定在真正参与过的那一个实例上。
func (m *Manager) recordTurnParticipant(ctx context.Context, name string, gen uint64) {
	if sc, ok := turnScopeFrom(ctx, m); ok {
		sc.participants[name] = gen
	}
}

// turnObservers 返回本轮应收到成功收尾的 TurnObserver（按注册顺序、去重）：
// 轮次开始时快照里记录的同代实例（可已被禁用但未 Stop），或 TurnPrompt 实际征询过
// 且仍为同一代的实例；以及没有轮次上下文或中途才启用、未登记代数的当前启用插件。
func (m *Manager) turnObservers(ctx context.Context) []named[TurnObserver] {
	return turnParticipantsAs[TurnObserver](m, ctx, func(sc *turnScope) map[string]uint64 { return sc.observers })
}

// turnAbortObservers 与 turnObservers 相同，面向失败收尾。
func (m *Manager) turnAbortObservers(ctx context.Context) []named[TurnAbortObserver] {
	return turnParticipantsAs[TurnAbortObserver](m, ctx, func(sc *turnScope) map[string]uint64 { return sc.aborts })
}

func turnParticipantsAs[T any](m *Manager, ctx context.Context, snapshot func(*turnScope) map[string]uint64) []named[T] {
	sc, ok := turnScopeFrom(ctx, m)
	m.mu.RLock()
	defer m.mu.RUnlock()
	var out []named[T]
	for _, name := range m.order {
		e := m.entries[name]
		if e == nil {
			continue
		}
		gen, recorded := e.gen, false
		if ok {
			if g, has := sc.participants[name]; has {
				gen, recorded = g, true
			} else if g, has := snapshot(sc)[name]; has {
				gen, recorded = g, true
			}
		}
		eligible := false
		if recorded {
			eligible = e.gen == gen && (e.enabled || e.inited)
		} else if e.enabled {
			eligible = true
		}
		if !eligible {
			continue
		}
		if impl, is := any(e.plugin).(T); is {
			out = append(out, named[T]{name: name, gen: gen, impl: impl})
		}
	}
	return out
}

// turnCandidateAlive 在每个收尾回调执行前重新核验生命周期：插件必须仍处于启用或
// 初始化状态（被 Stop 的 Stoppable 会置 inited=false），且代数与名单里记录的代数
// 一致。前面的回调若停用了后面的插件、停用后又重新初始化，或配置重载使其进入新
// 实例，这里都会跳过它。
func (m *Manager) turnCandidateAlive(name string, gen uint64) bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	e := m.entries[name]
	return e != nil && e.gen == gen && (e.enabled || e.inited)
}
