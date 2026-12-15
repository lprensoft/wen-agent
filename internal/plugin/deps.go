package plugin

import (
	"fmt"
	"slices"
	"strings"

	"wen/internal/i18n"
)

// Dependent 是插件的可选能力：声明必须同时启用的其他插件。
// 依赖是硬性的——依赖未满足时插件无法启用，被依赖的插件也无法在依赖方仍启用时关闭。
type Dependent interface {
	Requires() []string
}

// Conflicting 是插件的可选能力：声明与之能力相抵的其他插件。
// 冲突只告警不阻止：声明冲突的一方往往是「隔离」类插件，而被冲突的一方是通用能力，
// 用户可能确实两者都要，代价由用户自己权衡。
type Conflicting interface {
	Conflicts() []string
}

// RequiresOf 返回插件声明的依赖；未实现 Dependent 时返回 nil。
func RequiresOf(p Plugin) []string {
	if d, ok := p.(Dependent); ok {
		return d.Requires()
	}
	return nil
}

// ConflictsOf 返回插件声明的冲突项；未实现 Conflicting 时返回 nil。
func ConflictsOf(p Plugin) []string {
	if c, ok := p.(Conflicting); ok {
		return c.Conflicts()
	}
	return nil
}

// unmetLocked 返回该插件当前未满足的依赖（未注册或未启用的），按声明顺序。
// 只看直接依赖：传递性由 Resolve 的迭代与「禁用需自上而下」的约束共同保证。
func (m *Manager) unmetLocked(name string) []string {
	e, ok := m.entries[name]
	if !ok {
		return nil
	}
	var unmet []string
	for _, dep := range RequiresOf(e.plugin) {
		if d, ok := m.entries[dep]; !ok || !d.enabled {
			unmet = append(unmet, dep)
		}
	}
	if slices.Contains(m.cyclesLocked(), name) {
		unmet = append(unmet, "（依赖成环，无法启用）")
	}
	return unmet
}

// dependentsLocked 返回直接依赖该插件的已启用插件（按注册顺序）。
// 正在重载而被暂停的插件仍按启用意图计入依赖方：停掉它的依赖会让重载恢复后
// 落在依赖未满足的状态，因此必须一并阻止。被级联强制关闭而等待 Stop 的插件
// （forcedOff）不再阻止关闭依赖：它本身正要被停掉。
func (m *Manager) dependentsLocked(name string) []string {
	var out []string
	for _, other := range m.order {
		e := m.entries[other]
		pendingReload := e.suspended && e.reloading && e.wanted && !e.forcedOff
		if (!e.enabled && !pendingReload) || other == name {
			continue
		}
		if slices.Contains(RequiresOf(e.plugin), name) {
			out = append(out, other)
		}
	}
	return out
}

// conflictingLocked 返回与该插件相冲突且已启用的插件。冲突关系视为对称：
// 只要任一方声明了对方，双方的卡片上都应该看到告警。
func (m *Manager) conflictingLocked(name string) []string {
	e, ok := m.entries[name]
	if !ok {
		return nil
	}
	declared := ConflictsOf(e.plugin)
	var out []string
	for _, other := range m.order {
		o := m.entries[other]
		if other == name || !o.enabled {
			continue
		}
		if slices.Contains(declared, other) || slices.Contains(ConflictsOf(o.plugin), name) {
			out = append(out, other)
		}
	}
	return out
}

// cyclesLocked 返回处在依赖环上的插件名。
// 成环是插件作者的错误，但不能让它把校验拖进无限递归，所以显式检出并当作依赖不满足处理。
func (m *Manager) cyclesLocked() []string {
	const (
		white = 0 // 未访问
		gray  = 1 // 在当前递归路径上
		black = 2 // 已完成
	)
	color := make(map[string]int, len(m.entries))
	onCycle := map[string]bool{}

	var visit func(name string, path []string)
	visit = func(name string, path []string) {
		if _, ok := m.entries[name]; !ok {
			return // 未注册的依赖不构成环，由 unmetLocked 报告
		}
		switch color[name] {
		case gray:
			// 从 path 中回溯到 name，路径上的都在环里
			if i := slices.Index(path, name); i >= 0 {
				for _, n := range path[i:] {
					onCycle[n] = true
				}
			}
			return
		case black:
			return
		}
		color[name] = gray
		for _, dep := range RequiresOf(m.entries[name].plugin) {
			visit(dep, append(path, name))
		}
		color[name] = black
	}
	for _, name := range m.order {
		visit(name, nil)
	}

	var out []string
	for _, name := range m.order {
		if onCycle[name] {
			out = append(out, name)
		}
	}
	return out
}

// forceOffLocked 把一个插件标记为依赖失效：保留 wanted（下次启动仍按用户想开
// 重试）、记 forcedOff，并把已初始化的 Stoppable 实例移出可调用范围。protect 为真
// 表示运行时停止：同时标记 suspended 并递增生命周期代数，直到调用方在锁外停止完成。
// 调用方须持 m.mu。
func (m *Manager) forceOffLocked(name string, e *entry, protect bool) (named[Stoppable], bool) {
	e.enabled = false
	e.forcedOff = true
	if !e.inited {
		return named[Stoppable]{}, false
	}
	s, ok := e.plugin.(Stoppable)
	if !ok {
		return named[Stoppable]{}, false
	}
	e.inited = false
	if protect {
		e.suspended = true
		e.gen++
	}
	return named[Stoppable]{name: name, gen: e.gen, impl: s}, true
}

// forceOffUnmetLocked 反复强制关闭依赖未满足的已启用插件：保留 wanted、记 forcedOff，
// 并沿依赖链传递到间接依赖方；返回需要在锁外 Stop 的实例。调用方须持 m.mu。
func (m *Manager) forceOffUnmetLocked() ([]named[Stoppable], bool) {
	var toStop []named[Stoppable]
	changed := false
	for {
		round := false
		for _, name := range m.order {
			e := m.entries[name]
			if !e.enabled {
				continue
			}
			if unmet := m.unmetLocked(name); len(unmet) > 0 {
				if stop, ok := m.forceOffLocked(name, e, false); ok {
					toStop = append(toStop, stop)
				}
				i18n.Logf(m.lang(), "log.plugin.dep_unmet", "插件 %q 的依赖未满足（%s），保持禁用", name, joinNames(m.lang(), unmet))
				changed = true
				round = true
			}
		}
		if !round {
			break
		}
	}
	return toStop, changed
}

// forceOffDependentsLocked 只沿 root 的直接与间接依赖方强制关闭，不扫描其它依赖
// 暂时未满足的插件：运行时另一个插件可能只是正在重载而被暂停，全局扫描会误关
// 与本次失败无关的插件。依赖链上需要停止的实例已移出可调用范围并标记 suspended，
// 调用方须在锁外受保护停止并清理暂停状态。调用方须持 m.mu。
func (m *Manager) forceOffDependentsLocked(root string) []named[Stoppable] {
	affected := map[string]bool{root: true}
	var toStop []named[Stoppable]
	for {
		round := false
		for _, name := range m.order {
			if affected[name] {
				continue
			}
			e := m.entries[name]
			var broken []string
			for _, dep := range RequiresOf(e.plugin) {
				if affected[dep] {
					broken = append(broken, dep)
				}
			}
			if len(broken) == 0 {
				continue
			}
			affected[name] = true
			round = true
			if !e.enabled {
				continue // 已禁用，或在另一条路径中暂停等待自行复核依赖
			}
			if stop, ok := m.forceOffLocked(name, e, true); ok {
				toStop = append(toStop, stop)
			}
			i18n.Logf(m.lang(), "log.plugin.dep_unmet", "插件 %q 的依赖未满足（%s），保持禁用", name, joinNames(m.lang(), broken))
		}
		if !round {
			break
		}
	}
	return toStop
}

// Resolve 在全部插件注册完成后统一校验依赖，必须在 Register 全部调用完之后调用一次：
// register 是逐个进行的，依赖方完全可能先于被依赖方注册，因此那时既无法校验依赖，
// 也无法安全地 Init 依赖方。
//
// 依赖未满足却处于启用状态的插件会被强制关闭，但记在 forcedOff 而不是直接改 enabled——
// 状态文件是全量重写的，直接改会在下一次任何开关/配置变更时把强制关闭固化成用户意图，
// 之后即使依赖恢复也不会自动回来。
//
// 注册时因为依赖未就绪而没有 Init 的插件在这里补上：先按依赖强制关闭，再按依赖顺序
// 初始化剩下的。被强制关闭且已经初始化过的插件要真的 Stop（长连接与后台循环已经
// 起来了），Stop 与其它回调一样在锁外调用。
func (m *Manager) Resolve() {
	m.mu.Lock()

	if cycles := m.cyclesLocked(); len(cycles) > 0 {
		i18n.Logf(m.lang(), "log.plugin.dep_cycle", "警告: 插件依赖成环，涉及 %s，这些插件将保持禁用", joinNames(m.lang(), cycles))
	}
	var toStop []named[Stoppable]
	for {
		changed := false

		// 强制关闭必须在 Init 之前：依赖不满足的插件不该产生任何副作用。
		if stops, off := m.forceOffUnmetLocked(); off {
			toStop = append(toStop, stops...)
			changed = true
		}
		// 再初始化依赖已就绪的插件。只处理「依赖都已在跑」的那些，注册顺序因此
		// 不再重要：依赖方排在前面时这一轮跳过，等依赖 Init 完再补上。
		// noInit（离线配置、doctor）不初始化，但强制关闭仍要迭代到稳定。
		if !m.noInit {
			for _, name := range m.order {
				e := m.entries[name]
				if !e.enabled || e.inited || !m.depsReadyLocked(name) {
					continue
				}
				if stop, err := m.initLocked(name, e); err != nil {
					i18n.Logf(m.lang(), "log.plugin.init_failed", "插件 %q 初始化失败，保持禁用: %v", name, err)
					if stop != nil {
						toStop = append(toStop, named[Stoppable]{name: name, impl: stop})
					}
					changed = true
					continue
				}
				changed = true
			}
		}

		// 迭代到稳定：关掉一个插件或一次 Init 失败都可能让依赖它的插件变成未满足。
		if !changed {
			break
		}
	}
	// 全部注册完成之后才能清掉「已不再注册」的诊断记录。注册途中清会把还没轮到
	// 的插件当成已卸载；离线只读路径（noInit）不写盘，交给 doctor 安静地读。
	if !m.noInit && m.pruneDiagnosticsLocked() {
		m.saveDiagnosticsLocked()
	}
	m.mu.Unlock()

	// 与其它插件回调一样逐个兜住 panic：一个插件的 Stop 出错不能拦住后面的插件
	// 停下来。名字在这里只用于把那行日志指到出事的插件上。
	for _, s := range toStop {
		safely(m.lang(), s.name, "Stop", s.impl.Stop)
	}
}

// checkReloadEnableLocked 复核配置重载时当前插件的依赖是否仍然可用。
// 与 checkEnableLocked 的区别只在处于配置热重载中的依赖：它已被移出可调用范围，
// 但旧实例随后会恢复，属于暂时不可用而不是依赖失效，不能因此把正在保存配置的
// 依赖方强制关闭。真正被禁用、被级联关闭或正在注册初始化的依赖仍按未就绪处理。
func (m *Manager) checkReloadEnableLocked(name string) error {
	e, ok := m.entries[name]
	if !ok {
		return fmt.Errorf("插件 %q 不存在", name)
	}
	var unavailable []string
	for _, dep := range RequiresOf(e.plugin) {
		d, ok := m.entries[dep]
		if !ok {
			unavailable = append(unavailable, dep)
			continue
		}
		if d.enabled {
			if !m.noInit && !d.inited {
				unavailable = append(unavailable, dep)
			}
			continue
		}
		if d.suspended && d.reloading && d.wanted && !d.forcedOff {
			continue
		}
		unavailable = append(unavailable, dep)
	}
	if len(unavailable) > 0 {
		return fmt.Errorf("插件 %q 需要先启用: %s", name, strings.Join(unavailable, "、"))
	}
	return nil
}

// depsReadyLocked 报告依赖是否都已注册、启用，并在会真正初始化的模式下完成初始化。
//
// 「未满足」对界面仍只看 enabled（见 unmetLocked）：注册途中依赖只是还没轮到 Init，
// 不该被报成未满足。这里多要求 inited，是为了让 Init 的先后顺序真正跟着依赖走。
func (m *Manager) depsReadyLocked(name string) bool {
	e, ok := m.entries[name]
	if !ok {
		return false
	}
	for _, dep := range RequiresOf(e.plugin) {
		d, ok := m.entries[dep]
		if !ok || !d.enabled {
			return false
		}
		if !m.noInit && !d.inited {
			return false
		}
	}
	return true
}

// checkEnableLocked 校验能否启用该插件。
func (m *Manager) checkEnableLocked(name string) error {
	if unmet := m.unmetLocked(name); len(unmet) > 0 {
		return fmt.Errorf("插件 %q 需要先启用: %s", name, strings.Join(unmet, "、"))
	}
	// 依赖只是「开着」还不够：它可能还在等 Init（依赖方先注册或者它自己刚失败）。
	// 此时启用依赖方会让 Init 抢在依赖前面跑，等 Resolve 补上就好。
	if !m.noInit && !m.depsReadyLocked(name) {
		return fmt.Errorf("插件 %q 的依赖尚未就绪，请稍后再试", name)
	}
	return nil
}

// checkDisableLocked 校验能否禁用该插件。
// 拒绝而不是级联关闭：界面没有确认或提示通道，级联只会表现为「另一个开关自己变灰了」，
// 用户无从得知发生了什么；而开关的失败分支本来就会把错误文案显示出来。
func (m *Manager) checkDisableLocked(name string) error {
	if deps := m.dependentsLocked(name); len(deps) > 0 {
		return fmt.Errorf("插件 %q 被 %s 依赖，请先禁用 %s",
			name, quoteJoin(deps), quoteJoin(deps))
	}
	return nil
}

func quoteJoin(names []string) string {
	parts := make([]string, 0, len(names))
	for _, n := range names {
		parts = append(parts, fmt.Sprintf("%q", n))
	}
	return strings.Join(parts, "、")
}

// joinNames 按语言的习惯连接一串插件名：中文用顿号，西文用逗号加空格。
// 这种标点差异逐处硬写会漏。
func joinNames(lang string, names []string) string {
	return strings.Join(names, i18n.T(lang, "log.plugin.name_sep", "、"))
}
