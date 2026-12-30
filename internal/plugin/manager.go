package plugin

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"wen/internal/atomicfile"
	"wen/internal/i18n"
	"wen/internal/llm"
)

// 插件来源。
const (
	SourceBuiltin  = "builtin"  // 随程序内置
	SourceExternal = "external" // 来自外部来源
)

// SourceLabel 返回来源的中文显示名。
func SourceLabel(source string) string {
	switch source {
	case SourceBuiltin:
		return "内置"
	case SourceExternal:
		return "外源"
	}
	return source
}

// Status 是插件在 /api/plugins 中展示的状态。
type Status struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Source      string `json:"source"`
	Category    string `json:"category"`     // 功能分组的展示名（会随界面语言变）
	CategoryKey string `json:"category_key"` // 功能分组的稳定标识（界面按它分组）
	Enabled     bool   `json:"enabled"`
	// Wanted 是用户的启用意图。它与 Enabled 不同：初始化失败的插件 Enabled=false，
	// 但 Wanted 仍为 true，表示下次启动还会重试。界面用它决定开关的位置，用户才能
	// 把「待重试」明确关掉。
	Wanted bool `json:"wanted"`
	Inited bool `json:"inited"`
	// InitError 是最近一次初始化的失败原因。
	// Enabled=false 且这里非空：不是用户关的，而是它最近一次初始化失败；
	// Enabled=true 且这里非空：最后一次保存的配置没生效，仍在用旧配置。
	InitError string   `json:"init_error,omitempty"`
	ToolNames []string `json:"tool_names"`
	HasPrompt bool     `json:"has_prompt"`
	// ConfigFields 为空表示该插件没有可配置项（界面不显示配置入口）。
	ConfigFields []ConfigField  `json:"config_fields,omitempty"`
	Config       map[string]any `json:"config,omitempty"` // 当前生效值（含默认值）
	// 依赖与冲突。Unmet / Conflicting 由 Manager 算好，界面直接用，不必自己推。
	Requires    []string `json:"requires,omitempty"`    // 声明的依赖
	Unmet       []string `json:"unmet,omitempty"`       // 其中未满足的（未注册或未启用）
	Conflicts   []string `json:"conflicts,omitempty"`   // 声明的冲突项
	Conflicting []string `json:"conflicting,omitempty"` // 其中当前已启用的
	// Actions 是插件声明的操作入口，仅在启用且初始化成功时暴露。
	Actions []ActionDef `json:"actions,omitempty"`
}

type entry struct {
	plugin  Plugin
	source  string
	baseCfg map[string]any // 配置文件 plugins.<name>.config
	userCfg map[string]any // 界面上保存过的配置（持久化到状态文件，覆盖 baseCfg）
	cfg     map[string]any // 交给 Init 的那份：baseCfg 叠加 userCfg，再补齐缺省项
	// wanted 是用户想不想开；enabled 是此刻实际有没有跑起来。两者必须分开：
	// 初始化失败会把 enabled 置 false，如果拿它回写状态，一次失败就会被持久化成
	// 「用户关的」，下次启动不再重试。落盘只认 wanted（以及依赖造成的 forcedOff）。
	wanted  bool
	enabled bool
	inited  bool
	// initError 是最近一次初始化的失败原因；成功时清空。
	initError string
	// forcedOff 表示「用户想开，但依赖没满足所以被强制关掉」。持久化时按想开来写，
	// 使依赖恢复后插件能自动回来，见 Resolve 的说明。
	forcedOff bool
	// gen 是生命周期代数：每次 Init 成功进入新的运行实例时递增。收尾观察者名单在
	// 广播前按它复核，停止后重新初始化的实例不会再收到旧轮次的回调。
	gen uint64
	// suspended 为真表示插件正在锁外 Stop、准备重载或回滚：实例已移出可调用范围，
	// 期间只允许禁用，不允许同一插件再次启用或改配置。
	suspended bool
	// reloading 为真表示 suspended 来自配置热重载（旧实例还会恢复）：依赖复核时
	// 它只是暂时不可用，不算真正失效；禁用、级联停止与初始化失败清理都不置此位。
	reloading bool
}

// applyCfg 重算交给 Init 的那份配置：配置文件的初值叠上界面存过的值，再按字段
// 声明补齐缺省项。
//
// 补齐那一步不能省，也不能留给插件自己在 Init 里取常量兜底：默认值现在是按语言
// 解析出来的（见 Manager.fieldsFor），而插件代码里的常量永远是中文。少了它，英文用户
// 只要没在设置页存过一次，模型收到的就是中文——而界面上显示的是英文，两份东西。
// 它在加语言维度之前一直看不出来：那时字段默认值与插件里的常量是同一个字符串。
func (e *entry) applyCfg(fields []ConfigField) {
	if len(e.userCfg) == 0 {
		e.cfg = e.baseCfg
	} else {
		merged := make(map[string]any, len(e.baseCfg)+len(e.userCfg))
		maps.Copy(merged, e.baseCfg)
		maps.Copy(merged, e.userCfg)
		e.cfg = merged
	}
	if len(fields) == 0 {
		return
	}
	// 配置非法时（如手改了配置文件）退回全默认值，与 List 的处理一致——拒绝启动
	// 整个插件是更差的选择，那会让一个手滑的字段拖垮一项功能。
	values, err := NormalizeConfig(fields, e.cfg)
	if err != nil {
		values, _ = NormalizeConfig(fields, nil)
	}
	// 补齐而不是换掉：NormalizeConfig 是按声明过滤的，直接拿它的结果会抹掉配置文件里
	// 那些插件自己读、却没在设置页暴露的键。
	merged := make(map[string]any, len(e.cfg)+len(values))
	maps.Copy(merged, e.cfg)
	maps.Copy(merged, values)
	e.cfg = merged
}

// Manager 管理系统插件：注册、开关、状态持久化、工具与提示词聚合。
type Manager struct {
	mu         sync.RWMutex
	ictx       InitContext
	statePath  string // 运行时开关状态文件（覆盖配置的初始值）
	entries    map[string]*entry
	order      []string                   // 注册顺序（提示词按此序拼接）
	toolOwners map[string]string          // 工具名 -> 所属插件（注册与初始化后登记，禁止跨插件同名）
	redactors  map[string]HistoryRedactor // 已登记的工具历史脱敏能力（按工具名）

	// noInit 表示只登记插件、不初始化它们，见 WithoutInit。
	noInit bool
	// stateDir 非空时改写插件持久化目录的根，见 WithStateDir。
	stateDir string
	// suppressed 非 nil 时，命中的插件只登记、不启用，见 WithSuppressed。
	suppressed func(Plugin) bool

	// diagnostics 是最近一次初始化的失败记录，单独落盘（plugins.diagnostics.json）。
	// 不写进 plugins.state.json：那份文件表达用户想开还是想关，而一次启动失败
	// 不该把用户的意图改写成「关」，否则下次启动就不再重试了。
	diag       map[string]pluginDiagnostic
	diagLoaded bool
}

// Option 调整 Manager 的行为。
type Option func(*Manager)

// WithoutInit 让 Manager 只登记插件而绝不调用 Init。
//
// 给离线的配置工具用：读 ConfigFields、改开关与参数、写状态文件全都不需要插件
// 真的跑起来，而照常 Init 会把 QQ 的长连接、心跳与定时任务一并启动——用户只是想
// 改个参数。校验（NormalizeConfig、依赖与环检测）不依赖 Init，照常生效。
//
// 这种 Manager 不可用于服务运行：它的插件从未初始化，工具与提示词都不会正常工作。
func WithoutInit() Option {
	return func(m *Manager) { m.noInit = true }
}

// WithStateDir 把插件的持久化目录根改到 dir（默认是状态文件所在目录下的 plugins/）。
//
// 给临时运行用：回放评测要按真实的开关与配置把插件建起来，但插件的一切读写都该
// 落到临时目录——记忆库、心情、统计文件都不能被一次评测污染。开关状态仍从
// statePath 读，只是 StateDir 换了地方。
func WithStateDir(dir string) Option {
	return func(m *Manager) { m.stateDir = dir }
}

// WithSuppressed 让命中谓词的插件只登记、不启用，即便状态文件里是开着的。
//
// 同样给临时运行用：一次回放评测不该把消息通道连到真实平台上去、也不该让心跳在
// 评测会话上插话。记作 forcedOff 而不是直接改 enabled：万一状态文件被重写，
// 写回去的仍是用户「想开」的意图。
func WithSuppressed(pred func(Plugin) bool) Option {
	return func(m *Manager) { m.suppressed = pred }
}

// PluginConfig 来自配置文件 plugins.<name> 段。
type PluginConfig struct {
	Enabled bool           `yaml:"enabled"`
	Config  map[string]any `yaml:"config"`
}

func NewManager(ictx InitContext, statePath string, opts ...Option) *Manager {
	m := &Manager{
		ictx:       ictx,
		statePath:  statePath,
		entries:    map[string]*entry{},
		toolOwners: map[string]string{},
		redactors:  map[string]HistoryRedactor{},
	}
	for _, opt := range opts {
		opt(m)
	}
	return m
}

// validName 限定插件名的取值，因为它会被用来拼持久化目录。
var validName = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)

// fieldsFor 返回该插件的配置项声明，其中文本类的默认值已按**进程语言**解析。
//
// 「没存过值时实际生效的是哪一份」必须在这里定，不能留给 NormalizeConfig 去取
// 插件代码里的中文常量：那样英文用户不点一次保存，界面上显示的与模型收到的就是
// 两份东西。设置页的预填走的是同一个函数（见 LocalizeDefaults），两处因此不可能分叉。
//
// 用进程语言而不是请求语言：生效值只有一份，它属于这个服务而不属于某个浏览器。
func (m *Manager) fieldsFor(p Plugin, source string) []ConfigField {
	fields := ConfigFieldsOf(p)
	kn := p.Name()
	if source == SourceExternal {
		kn = ExternalKeyName
	}
	return LocalizeDefaults(m.ictx.Lang, kn, fields)
}

// initCtxFor 返回该插件专属的运行环境：在公共 InitContext 上补一个按插件名隔离的持久化目录。
// 未配置状态文件时 StateDir 留空，由插件自行决定是否拒绝启用。
// RunTurn、Complete、TranscribeAudio、Compact 与 Notice 被包一层自动注入发起方标记——
// 发起方由 Manager 裁定，插件无法伪装成前台。TranscribeAudio 复用该标记只影响账本
// Origin 归属，不改变轮次门禁与 IsInteractive 交互预算标记；SynthesizeSpeech 在对话
// 工具里调用，保留工具所在轮次已有的发起方，不在此处覆盖。
func (m *Manager) initCtxFor(name string) InitContext {
	ictx := m.ictx
	switch {
	case m.stateDir != "":
		ictx.StateDir = filepath.Join(m.stateDir, name)
	case m.statePath != "":
		ictx.StateDir = filepath.Join(filepath.Dir(m.statePath), "plugins", name)
	}
	if base := m.ictx.RunTurn; base != nil {
		ictx.RunTurn = func(ctx context.Context, sessionID, input string) (string, error) {
			return base(WithTurnOrigin(ctx, name), sessionID, input)
		}
	}
	if base := m.ictx.RunTurnImages; base != nil {
		ictx.RunTurnImages = func(ctx context.Context, sessionID, input string, images []llm.ImagePart) (string, error) {
			return base(WithTurnOrigin(ctx, name), sessionID, input, images)
		}
	}
	if base := m.ictx.RunTurnMedia; base != nil {
		ictx.RunTurnMedia = func(ctx context.Context, sessionID, input string, images []llm.ImagePart, files []llm.FilePart) (string, error) {
			return base(WithTurnOrigin(ctx, name), sessionID, input, images, files)
		}
	}
	if base := m.ictx.Complete; base != nil {
		// 辅助调用不执行工具，复用轮次发起方标记只影响「这次调用是谁花的钱」，
		// 不牵动 growth 那类按轮次来源放行的门禁。
		ictx.Complete = func(ctx context.Context, prompt string) (string, error) {
			return base(WithTurnOrigin(ctx, name), prompt)
		}
	}
	if base := m.ictx.CompleteImages; base != nil {
		ictx.CompleteImages = func(ctx context.Context, prompt string, images []llm.ImagePart) (string, error) {
			return base(WithTurnOrigin(ctx, name), prompt, images)
		}
	}
	if base := m.ictx.TranscribeAudio; base != nil {
		// 与 Complete 一样直接以插件名覆盖发起方键（不叠加旧值）：IM 通道把 ictx.TranscribeAudio
		// 传给骨架做转写，账本里记的是这条通道插件，而不是空串（网页前台）。
		ictx.TranscribeAudio = func(ctx context.Context, data []byte, filename string) (string, error) {
			return base(WithTurnOrigin(ctx, name), data, filename)
		}
	}
	if base := m.ictx.Compact; base != nil {
		// 压缩同样会花掉一次模型调用，来源得能回答「是谁让你压的」。
		// 它不执行工具，因此与 Complete 一样不影响任何按轮次来源放行的门禁。
		ictx.Compact = func(ctx context.Context, sessionID string) error {
			return base(WithTurnOrigin(ctx, name), sessionID)
		}
	}
	if base := m.ictx.Notice; base != nil {
		ictx.Notice = func(ctx context.Context, sessionID, text string) error {
			return base(WithTurnOrigin(ctx, name), sessionID, text)
		}
	}
	// 新建会话时顺手记下是谁建的。NewSession 没有 ctx，发起方只能由 Manager 在
	// 这里补：插件的 RunTurn 已经有 WithTurnOrigin，而会话的「出生」发生在它之前。
	if base := m.ictx.NewSession; base != nil {
		marker, _ := m.ictx.Sessions.(sessionMarker)
		ictx.NewSession = func() (string, error) {
			sid, err := base()
			if err != nil {
				return "", err
			}
			if marker != nil {
				if err := marker.SetCreatedBy(sid, name); err != nil {
					i18n.Logf(m.lang(), "log.plugin.mark_session_failed",
						"插件 %q 新建会话后记录发起方失败: %v", name, err)
				}
			}
			return sid, nil
		}
	}
	return ictx
}

// Register 注册内置插件，其余行为见 register。
func (m *Manager) Register(p Plugin, cfg PluginConfig) error {
	return m.register(p, cfg, SourceBuiltin)
}

// RegisterExternal 注册来自外部来源的插件（界面上标记为「外源」）。
func (m *Manager) RegisterExternal(p Plugin, cfg PluginConfig) error {
	return m.register(p, cfg, SourceExternal)
}

// register 注册插件并按配置与持久化状态决定是否启用。
// 工具名与已注册插件冲突时拒绝注册。
func (m *Manager) register(p Plugin, cfg PluginConfig, source string) error {
	m.mu.Lock()
	var toStop []named[Stoppable]
	defer func() {
		m.mu.Unlock()
		for _, s := range toStop {
			safely(m.lang(), s.name, "Stop", s.impl.Stop)
		}
	}()

	name := p.Name()
	if !validName.MatchString(name) {
		return fmt.Errorf("插件名 %q 非法（只允许小写字母开头的小写字母、数字与下划线）", name)
	}
	if _, exists := m.entries[name]; exists {
		return fmt.Errorf("插件 %q 重复注册", name)
	}
	var tools []Tool
	if err := safelyErr(m.lang(), name, "Tools", func() error { tools = p.Tools(); return nil }); err != nil {
		return err
	}
	namedTools, err := m.namedTools(name, tools)
	if err != nil {
		return err
	}
	if err := m.validateToolsLocked(name, namedTools); err != nil {
		return err
	}
	m.claimToolsLocked(name, namedTools)

	// 脱敏能力在注册时随工具名一起登记，由 Manager 持有：插件 Stop 后释放工具清单
	// 也不影响已经声明给模型的工具继续脱敏。初始化与配置重载后还会再刷新一次，
	// 覆盖初始化后才提供工具或脱敏依赖配置的情况。工具声明与执行仍按启用状态实时取。
	m.registerRedactorsLocked(name, namedTools)

	e := &entry{plugin: p, source: source, baseCfg: cfg.Config, wanted: cfg.Enabled, enabled: cfg.Enabled}
	// 上一次进程留下的失败原因先挂上，等这次 Init 的结果决定留还是清。
	if d, ok := m.loadDiagnosticsLocked()[name]; ok {
		e.initError = d.Error
	}
	m.entries[name] = e
	m.order = append(m.order, name)
	fields := m.fieldsFor(p, source)

	// 持久化状态覆盖配置文件的初始值（界面上的改动优先）
	if saved, ok := m.loadState()[name]; ok {
		e.wanted, e.enabled = saved.Enabled, saved.Enabled
		e.userCfg = saved.Config
		// JSON 会把整数读成 float64，按字段声明还原类型；非法值退回配置文件
		if len(fields) > 0 && len(e.userCfg) > 0 {
			values, err := NormalizeConfig(fields, e.userCfg)
			if err != nil {
				i18n.Logf(m.lang(), "log.plugin.bad_saved_config", "插件 %q 的持久化配置无效，改用配置文件的值: %v", name, err)
				values = nil
			}
			e.userCfg = values
		}
	}
	e.applyCfg(fields)
	if e.enabled && m.suppressed != nil && m.suppressed(p) {
		e.enabled, e.forcedOff = false, true
	}
	// 依赖未就绪（还没注册、被关掉，或依赖自己还在等 Init）时先不 Init：
	// 初始化会产生副作用（连平台、起后台循环），而 register 是按顺序逐个进行的，
	// 依赖方先于被依赖方注册是常态。这类插件留给 Resolve 在全部注册完成后统一裁决。
	if e.enabled && !m.noInit && m.depsReadyLocked(name) {
		if stop, err := m.initLocked(name, e); err != nil {
			// 只写诊断，不写 plugins.state.json：失败不能让「想开」被持久化成「关」，
			// 否则下次启动就不再重试了。
			i18n.Logf(m.lang(), "log.plugin.init_failed", "插件 %q 初始化失败，保持禁用: %v", name, err)
			if stop != nil {
				toStop = append(toStop, named[Stoppable]{name: name, impl: stop})
			}
		}
	}
	return nil
}

// initLocked 调用插件 Init 并更新启用状态与诊断。调用方须持 m.mu。
//
// 失败时把 enabled 置 false，但保留 wanted：这一次没起来不等于用户关了它，
// 下一次启动还要重试。依赖造成的强制关闭不走这里（见 Resolve）。
//
// 初始化后才发现工具名与别的插件冲突时也按初始化失败处理：插件保持禁用，不登记
// 工具归属与脱敏能力；若它实现了 Stoppable，返回给调用方在锁外 Stop。
func (m *Manager) initLocked(name string, e *entry) (Stoppable, error) {
	if err := e.plugin.Init(m.initCtxFor(name), e.cfg); err != nil {
		e.enabled = false
		e.initError = err.Error()
		m.saveDiagnosticsLocked()
		return nil, err
	}
	// Init 之后插件才可能提供工具，或按刚读到的配置构造脱敏实现；先校验工具名
	// 归属，避免跨插件覆盖已登记的脱敏能力，再登记。
	if err := m.refreshToolsLocked(name, e.plugin); err != nil {
		e.enabled = false
		e.inited = false
		e.initError = err.Error()
		m.saveDiagnosticsLocked()
		var stop Stoppable
		if s, ok := e.plugin.(Stoppable); ok {
			stop = s
		}
		return stop, err
	}
	e.inited = true
	e.gen++
	if e.initError != "" {
		e.initError = ""
		m.saveDiagnosticsLocked()
	}
	return nil, nil
}

// SetEnabled 运行时启用/禁用插件并持久化状态。启用时执行 Init，失败保持禁用。
// 依赖校验在 Init 之前完成：依赖不满足时不该产生任何副作用。
// 禁用有后台活动的插件时调用其 Stop——必须在锁外：插件的后台 goroutine 可能正阻塞在
// Manager 的读锁上（如 SystemPrompts），锁内等待会死锁。
func (m *Manager) SetEnabled(name string, on bool) error {
	m.mu.Lock()

	e, ok := m.entries[name]
	if !ok {
		m.mu.Unlock()
		return fmt.Errorf("插件 %q 不存在", name)
	}
	if on && e.suspended {
		m.mu.Unlock()
		return fmt.Errorf("插件 %q 正在重载配置，请稍后再试", name)
	}
	if on {
		if err := m.checkEnableLocked(name); err != nil {
			m.mu.Unlock()
			return err
		}
		// 用户明确点了开：先记下意图，初始化失败也要留着，下一次启动继续试。
		e.wanted = true
		if !e.inited && !m.noInit {
			if stop, err := m.initLocked(name, e); err != nil {
				if stop != nil {
					// 半初始化的实例要在锁外停止：先暂停同一插件的生命周期操作，
					// 避免这份待停止名单里的 Stop 停掉期间重新启用的新实例。
					e.suspended = true
					e.gen++
					m.saveStateLocked()
					m.mu.Unlock()
					stopErr := m.stopPlugin(name, stop)
					m.mu.Lock()
					e.suspended = false
					e.enabled = false
					e.inited = false
					if stopErr != nil {
						e.initError = fmt.Sprintf("%v; 停止失败: %v", err, stopErr)
						m.saveDiagnosticsLocked()
					}
					m.mu.Unlock()
				} else {
					m.saveStateLocked()
					m.mu.Unlock()
				}
				return fmt.Errorf("插件 %q 初始化失败: %w", name, err)
			}
		}
	} else {
		if err := m.checkDisableLocked(name); err != nil {
			m.mu.Unlock()
			return err
		}
		var stop Stoppable
		if s, ok := e.plugin.(Stoppable); ok && e.inited {
			// 停止后插件的内部状态已拆除，重新启用时必须重新 Init。在下一次锁外
			// Stop 完成前暂停生命周期操作，防止旧的 Stop 停掉期间重新启用的实例。
			stop = s
			e.suspended = true
			e.gen++
			e.inited = false
		}
		if e.initError != "" {
			// 用户显式关掉之后，上一次失败不再是「为什么它是关的」的答案。
			e.initError = ""
			m.saveDiagnosticsLocked()
		}
		e.wanted = false
		e.enabled = false
		e.forcedOff = false // 用户显式操作过，此后以他的意图为准
		m.saveStateLocked()
		m.mu.Unlock()
		if stop != nil {
			stopErr := m.stopPlugin(name, stop)
			m.mu.Lock()
			e.suspended = false
			e.enabled = false
			e.inited = false
			if stopErr != nil {
				e.initError = stopErr.Error()
				m.saveDiagnosticsLocked()
			}
			m.mu.Unlock()
			if stopErr != nil {
				return fmt.Errorf("插件 %q 已禁用，但停止失败: %w", name, stopErr)
			}
		}
		return nil
	}
	e.enabled = on
	e.forcedOff = false // 用户显式操作过，此后以他的意图为准
	m.saveStateLocked()
	m.mu.Unlock()
	return nil
}

// stopPlugin 在锁外调用插件 Stop 并隔离 panic：panic 转成面向操作方的错误并记日志，
// 由调用方清理 suspended 状态、写入诊断。调用方不得持 m.mu。
func (m *Manager) stopPlugin(name string, s Stoppable) error {
	return safelyErr(m.lang(), name, "Stop", func() error {
		s.Stop()
		return nil
	})
}

// stopSuspended 在锁外逐个停止已经移出可调用范围并标记 suspended 的实例。
// 每个实例停止后重新加锁清理暂停状态；Stop panic 时记录诊断，确保异常路径
// 不会把插件永久留在「正在重载配置」的状态。
func (m *Manager) stopSuspended(stops []named[Stoppable]) {
	for _, s := range stops {
		err := m.stopPlugin(s.name, s.impl)
		m.mu.Lock()
		if e, ok := m.entries[s.name]; ok && e.suspended {
			e.suspended = false
			e.reloading = false
			e.enabled = false
			e.inited = false
			if err != nil {
				e.initError = err.Error()
				m.saveDiagnosticsLocked()
			}
		}
		m.mu.Unlock()
	}
}

// disableAfterConfigFailureLocked 在配置回滚失败时把插件标记为禁用且未初始化、
// 保留诊断，并沿依赖链强制关闭依赖方。调用方须持 m.mu；返回的实例须在解锁后
// 交给 stopSuspended 在锁外停止并清理暂停状态。
func (m *Manager) disableAfterConfigFailureLocked(name string, e *entry, diag string) []named[Stoppable] {
	e.enabled = false
	e.inited = false
	e.suspended = false
	e.reloading = false
	e.initError = diag
	m.saveDiagnosticsLocked()
	return m.forceOffDependentsLocked(name)
}

// SetConfig 保存插件配置并持久化。已初始化的插件会以新配置重新 Init，
// 失败时回滚到旧配置。配置中未声明的键被忽略，缺失的键取默认值。
//
// 重新 Init 后工具名冲突时同样按失败处理。需要锁外 Stop 的插件在停前先把实例移出
// 可调用范围、暂停同一插件的启用与改配置操作，并保持旧配置为当前生效值；暂停中的
// 插件仍计入依赖方的禁用检查，重新初始化前也会复核依赖。回滚前恢复旧配置，停掉
// 冲突实例后重新校验。恢复失败或校验仍失败时把插件标记为禁用且未初始化，保留诊断，
// 并只沿本次失败插件的依赖链强制关闭依赖方、在锁外停掉受影响的实例（依赖方在停止
// 完成前同样暂停生命周期操作）；并发禁用过的插件不会被恢复重新启动。所有锁外 Stop
// 都经受保护流程隔离 panic 并清理暂停状态。锁外 Stop 可能与其它操作穿插（锁内调用
// 会与插件 goroutine 持有的读锁死锁），不变量是窗口内写下的状态仍指向旧配置与真实
// 可调用的实例。
func (m *Manager) SetConfig(name string, cfg map[string]any) error {
	m.mu.Lock()

	e, ok := m.entries[name]
	if !ok {
		m.mu.Unlock()
		return fmt.Errorf("插件 %q 不存在", name)
	}
	if e.suspended {
		m.mu.Unlock()
		return fmt.Errorf("插件 %q 正在重载配置，请稍后再试", name)
	}
	fields := m.fieldsFor(e.plugin, e.source)
	if len(fields) == 0 {
		m.mu.Unlock()
		return fmt.Errorf("插件 %q 没有可配置项", name)
	}
	next, err := NormalizeConfig(fields, cfg)
	if err != nil {
		m.mu.Unlock()
		return err
	}

	// 未运行的插件只保存配置，不调用 Init（保持原语义）。
	if !e.inited {
		e.userCfg = next
		e.applyCfg(fields)
		m.saveStateLocked()
		m.mu.Unlock()
		return nil
	}

	oldUser, oldCfg := e.userCfg, e.cfg
	// 未实现 Stoppable 的插件停用后仍保留 inited，保存配置时只更新其配置，
	// 不做运行时依赖复核：已停用插件的配置保存不应受当前依赖状态阻塞。
	wasEnabled := e.enabled
	stopped := false
	if s, ok := e.plugin.(Stoppable); ok {
		// 锁外 Stop 前先把实例移出可调用范围、暂停同一插件的生命周期操作，
		// 并让生效配置保持旧值：期间其它操作全量保存状态时写下的仍是旧配置。
		// reloading 标明这是配置热重载：依赖方同时保存配置时可把它视为暂时暂停，
		// 不能当作依赖真正失效而强制关闭。
		e.suspended = true
		e.reloading = true
		e.enabled = false
		e.inited = false
		e.gen++
		stopped = true
		m.mu.Unlock()
		stopErr := m.stopPlugin(name, s)
		m.mu.Lock()
		if !e.wanted {
			// Stop 期间被用户显式禁用：不要重新启动，新配置也不应用。
			e.suspended = false
			e.reloading = false
			e.enabled = false
			e.inited = false
			if stopErr != nil {
				e.initError = stopErr.Error()
				m.saveDiagnosticsLocked()
			}
			m.mu.Unlock()
			return fmt.Errorf("插件 %q 已禁用，配置未应用", name)
		}
		if stopErr != nil {
			// Stop 异常：没有可信任的运行实例，禁用并连带关闭依赖方。
			depStops := m.disableAfterConfigFailureLocked(name, e, stopErr.Error())
			m.mu.Unlock()
			m.stopSuspended(depStops)
			return fmt.Errorf("插件 %q 应用配置失败: 停止插件失败: %w", name, stopErr)
		}
		// Stop 窗口里依赖可能已失效，重新初始化前复核依赖（其它依赖的配置
		// 重载只是暂时暂停，不算失效）。只在插件仍处于启用状态时做运行时复核。
		if wasEnabled {
			if depErr := m.checkReloadEnableLocked(name); depErr != nil {
				e.enabled = false
				e.inited = false
				e.suspended = false
				e.reloading = false
				e.forcedOff = true
				e.initError = depErr.Error()
				m.saveDiagnosticsLocked()
				depStops := m.forceOffDependentsLocked(name)
				m.mu.Unlock()
				m.stopSuspended(depStops)
				return fmt.Errorf("插件 %q 应用配置失败: %w", name, depErr)
			}
		}
	} else if wasEnabled {
		// 未停止过的启用插件旧实例仍在运行：依赖真正失效时不应用新配置。
		if depErr := m.checkReloadEnableLocked(name); depErr != nil {
			m.mu.Unlock()
			return fmt.Errorf("插件 %q 应用配置失败: %w", name, depErr)
		}
	}

	e.userCfg = next
	e.applyCfg(fields)
	ictx := m.initCtxFor(name)
	ictx.Reload = true // 运行中的配置热重载，插件没有真正被停用
	initErr := e.plugin.Init(ictx, e.cfg)
	reloadErr := initErr
	if reloadErr == nil {
		reloadErr = m.refreshToolsLocked(name, e.plugin)
	}
	if reloadErr == nil {
		if stopped {
			e.enabled = true
			e.inited = true
			e.suspended = false
			e.reloading = false
		}
		if e.initError != "" {
			e.initError = ""
			m.saveDiagnosticsLocked()
		}
		m.saveStateLocked()
		m.mu.Unlock()
		return nil
	}

	// 回滚：先恢复旧配置的生效值，后续锁外 Stop 窗口里其它操作写状态文件时
	// 不会把被拒绝的新配置持久化。
	e.userCfg, e.cfg = oldUser, oldCfg
	var conflictStopErr error
	if initErr == nil {
		// 新配置已经启动过实例但校验失败：先停掉它（锁外）再恢复旧配置。
		if s, ok := e.plugin.(Stoppable); ok {
			m.mu.Unlock()
			conflictStopErr = m.stopPlugin(name, s)
			m.mu.Lock()
			if !e.wanted {
				// 停止期间被用户显式禁用：不恢复旧配置重新启动。
				e.suspended = false
				e.reloading = false
				e.enabled = false
				e.inited = false
				if conflictStopErr != nil {
					e.initError = conflictStopErr.Error()
					m.saveDiagnosticsLocked()
				}
				m.mu.Unlock()
				return fmt.Errorf("插件 %q 应用配置失败: %w", name, reloadErr)
			}
		}
	}
	if conflictStopErr != nil {
		diag := fmt.Sprintf("%s; 停止新配置实例失败: %v", reloadErr, conflictStopErr)
		depStops := m.disableAfterConfigFailureLocked(name, e, diag)
		m.mu.Unlock()
		m.stopSuspended(depStops)
		return fmt.Errorf("插件 %q 应用配置失败: %w", name, reloadErr)
	}
	if stopped && wasEnabled {
		// 冲突实例的 Stop 窗口里依赖也可能失效：恢复旧配置前复核（其它依赖的
		// 配置重载只是暂时暂停，不算失效）。
		if depErr := m.checkReloadEnableLocked(name); depErr != nil {
			diag := fmt.Sprintf("%s; 恢复旧配置前依赖未满足: %v", reloadErr, depErr)
			depStops := m.disableAfterConfigFailureLocked(name, e, diag)
			m.mu.Unlock()
			m.stopSuspended(depStops)
			return fmt.Errorf("插件 %q 应用配置失败: %w", name, reloadErr)
		}
	}

	restoreInitErr := e.plugin.Init(ictx, oldCfg)
	restoreErr := restoreInitErr
	if restoreErr == nil {
		restoreErr = m.refreshToolsLocked(name, e.plugin)
	}
	if restoreErr == nil {
		if stopped {
			e.enabled = true
			e.inited = true
			e.suspended = false
			e.reloading = false
		}
		// 旧配置还在跑，但用户刚保存的那份没生效——Status 里要看得见。
		e.initError = reloadErr.Error()
		m.saveDiagnosticsLocked()
		m.mu.Unlock()
		return fmt.Errorf("插件 %q 应用配置失败: %w", name, reloadErr)
	}

	// 恢复失败或恢复后校验仍失败：若恢复实例已经启动，先停掉（锁外）。
	var restoreStopErr error
	if restoreInitErr == nil {
		if s, ok := e.plugin.(Stoppable); ok {
			m.mu.Unlock()
			restoreStopErr = m.stopPlugin(name, s)
			m.mu.Lock()
		}
	}
	// 新配置已启动过、或插件确实被 Stop 过/恢复实例已启动时，回滚失败
	// 意味着没有一个可用的运行实例：标记为禁用且未初始化并保留诊断。
	// 普通 Init 报错（未停止过、也未启动过新实例）沿用旧语义：旧配置仍在跑。
	mustDisable := initErr == nil || stopped || restoreInitErr == nil
	if mustDisable {
		var diag string
		if restoreInitErr != nil {
			diag = fmt.Sprintf("%s; 恢复旧配置失败: %v", reloadErr, restoreInitErr)
		} else {
			diag = fmt.Sprintf("%s; 恢复旧配置后校验失败: %v", reloadErr, restoreErr)
		}
		if restoreStopErr != nil {
			diag = fmt.Sprintf("%s; 停止恢复实例失败: %v", diag, restoreStopErr)
		}
		// 依赖它的插件同样失去依赖：只沿本插件的依赖链强制关闭，保留用户启用
		// 意图并在锁外停止受影响的实例。
		depStops := m.disableAfterConfigFailureLocked(name, e, diag)
		m.mu.Unlock()
		m.stopSuspended(depStops)
	} else {
		e.initError = reloadErr.Error()
		m.saveDiagnosticsLocked()
		m.mu.Unlock()
	}
	return fmt.Errorf("插件 %q 应用配置失败: %w", name, reloadErr)
}

// actionableFor 解析出可执行操作的插件：必须存在、启用、已初始化且实现 Actionable。
// 返回后在锁外调用其方法——操作可能有网络请求，不能占着 Manager 的锁。
func (m *Manager) actionableFor(name string) (Actionable, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	e, ok := m.entries[name]
	if !ok {
		return nil, fmt.Errorf("插件 %q 不存在", name)
	}
	if !e.enabled || !e.inited {
		return nil, fmt.Errorf("插件 %q 未启用", name)
	}
	a, ok := e.plugin.(Actionable)
	if !ok {
		return nil, fmt.Errorf("插件 %q 没有操作入口", name)
	}
	return a, nil
}

// StartAction 触发插件的一个操作。
func (m *Manager) StartAction(ctx context.Context, name, key string) error {
	a, err := m.actionableFor(name)
	if err != nil {
		return err
	}
	return a.StartAction(ctx, key)
}

// StartFileAction 把上传的文件流交给启用且支持文件操作的插件；在 Manager 锁外执行回调。
// 流只在调用期间有效，实现方负责在 StartFileAction 内读完或落盘。
func (m *Manager) StartFileAction(ctx context.Context, name, key string, r io.Reader, filename string) error {
	m.mu.RLock()
	e, ok := m.entries[name]
	if !ok {
		m.mu.RUnlock()
		return fmt.Errorf("插件 %q 不存在", name)
	}
	if !e.enabled || !e.inited {
		m.mu.RUnlock()
		return fmt.Errorf("插件 %q 未启用", name)
	}
	fa, ok := e.plugin.(FileActionable)
	m.mu.RUnlock()
	if !ok {
		return fmt.Errorf("插件 %q 不支持上传文件的操作", name)
	}
	return fa.StartFileAction(ctx, key, r, filename)
}

// ActionState 查询插件操作的当前状态。
func (m *Manager) ActionState(name, key string) (ActionState, error) {
	a, err := m.actionableFor(name)
	if err != nil {
		return ActionState{}, err
	}
	return a.ActionState(key)
}

// StopAll 停止所有有后台活动的已初始化插件，供进程退出时调用。
// 与 SetEnabled 相同的理由，Stop 在锁外进行。
func (m *Manager) StopAll() {
	m.mu.RLock()
	var stops []named[Stoppable]
	for _, name := range m.order {
		e := m.entries[name]
		if !e.inited {
			continue
		}
		if s, ok := e.plugin.(Stoppable); ok {
			stops = append(stops, named[Stoppable]{name: name, impl: s})
		}
	}
	m.mu.RUnlock()
	for _, s := range stops {
		_ = m.stopPlugin(s.name, s.impl)
	}
}

// ---------- 对插件的回调（一律在锁外进行） ----------

// named 是一次快照里的一个插件：名字、快照时的生命周期代数，加它实现的某个可选能力。
type named[T any] struct {
	name string
	gen  uint64
	impl T
}

// enabledAs 在锁内快照实现了 T 的启用插件（按注册顺序），供锁外逐个调用。
//
// 所有对插件的回调都要经这条路进出。读锁一旦跨进插件代码，插件里任何一次反向
// 调用（哪怕只是问一句状态）都可能撞上排队中的写锁而死锁——Go 的 RWMutex 在有
// 写者等待时会挡住后续所有 RLock。而 OnCompact 里还藏着一次真实的模型往返，锁
// 会一直握到它返回为止：那期间在设置页拨一下开关，整个服务就停到提炼结束。
//
// 代价是快照与调用之间有个窗口，期间被禁用的插件仍会被回调一次。这与 StopAll、
// actionableFor 早就采用的做法一致，可接受：插件本就要求自行加锁、Init 可重入。
func enabledAs[T any](m *Manager) []named[T] {
	m.mu.RLock()
	defer m.mu.RUnlock()

	var out []named[T]
	for _, name := range m.order {
		e := m.entries[name]
		if !e.enabled {
			continue
		}
		if impl, ok := any(e.plugin).(T); ok {
			out = append(out, named[T]{name: name, gen: e.gen, impl: impl})
		}
	}
	return out
}

// reversed 返回切片的逆序副本，供按逆注册序征询的回调使用（见 TranslateFailure）。
func reversed[T any](s []T) []T {
	out := make([]T, len(s))
	for i, v := range s {
		out[len(s)-1-i] = v
	}
	return out
}

// safely 执行一次插件回调，panic 只记日志：单个插件不该连累整轮对话。
// 从前只有轮次结束的广播做了这层保护，其余回调点各自裸调——同样是插件代码，
// 没有理由区别对待。
//
// what 是那个回调的名字（SystemPrompt、OnCompact……）而不是一句中文短语：它是
// 标识符，因此不必翻译，而且比「在生成系统提示词时」更好查——照着它 grep 就能
// 落到出事的那个接口上。
func safely(lang, name, what string, fn func()) {
	defer func() {
		if r := recover(); r != nil {
			i18n.Logf(lang, "log.plugin.callback_panic", "插件 %q 的 %s 回调 panic: %v", name, what, r)
		}
	}()
	fn()
}

// safelyErr 与 safely 相同，但把 panic 转成一条面向界面的错误。
// 用于需要知道「这次回调成没成」的地方（如状态修正）：吞掉 panic 再返回成功会让
// 界面以为改动已经落地。
func safelyErr(lang, name, what string, fn func() error) (err error) {
	defer func() {
		if r := recover(); r != nil {
			i18n.Logf(lang, "log.plugin.callback_panic", "插件 %q 的 %s 回调 panic: %v", name, what, r)
			err = fmt.Errorf(i18n.T(lang, "server.err.plugin_panic", "插件 %q 的 %s 回调失败: %v"), name, what, r)
		}
	}()
	return fn()
}

// lang 是这个 Manager 的进程语言，供各处日志取用。
func (m *Manager) lang() string { return m.ictx.Lang }

// entrySnapshot 是列表接口在锁内取到的插件状态，插件自己的方法留到锁外调用。
// 依赖与冲突的推算留在锁内：它们要看整张注册表，必须在一致的快照上进行，
// 而 Requires / Conflicts 按契约就是静态声明，不会反向调用 Manager。
type entrySnapshot struct {
	name        string
	plugin      Plugin
	source      string
	enabled     bool
	wanted      bool
	inited      bool
	initError   string
	cfg         map[string]any
	requires    []string
	unmet       []string
	conflicts   []string
	conflicting []string
}

// List 返回全部插件状态（按注册顺序）。
func (m *Manager) List() []Status {
	m.mu.RLock()
	snaps := make([]entrySnapshot, 0, len(m.order))
	for _, name := range m.order {
		e := m.entries[name]
		snaps = append(snaps, entrySnapshot{
			name: name, plugin: e.plugin, source: e.source,
			enabled: e.enabled, wanted: e.wanted, inited: e.inited, initError: e.initError, cfg: e.cfg,
			requires:    RequiresOf(e.plugin),
			unmet:       m.unmetLocked(name),
			conflicts:   ConflictsOf(e.plugin),
			conflicting: m.conflictingLocked(name),
		})
	}
	m.mu.RUnlock()

	out := make([]Status, 0, len(snaps))
	for _, sn := range snaps {
		st := Status{
			Name:      sn.name,
			Source:    sn.source,
			Enabled:   sn.enabled,
			Wanted:    sn.wanted,
			Inited:    sn.inited,
			InitError: sn.initError,
			ToolNames: []string{},
			Requires:  sn.requires,
			Unmet:     sn.unmet,
			Conflicts: sn.conflicts, Conflicting: sn.conflicting,
		}
		safely(m.lang(), sn.name, "List", func() {
			st.Description = sn.plugin.Description()
			st.Category = CategoryOf(sn.plugin)
			st.CategoryKey = CategoryKeyOf(st.Category)
			for _, t := range sn.plugin.Tools() {
				st.ToolNames = append(st.ToolNames, t.Name())
			}
			st.HasPrompt = sn.plugin.SystemPrompt() != ""
			if a, ok := sn.plugin.(Actionable); ok && sn.enabled && sn.inited {
				st.Actions = a.Actions()
			}
			if fields := m.fieldsFor(sn.plugin, sn.source); len(fields) > 0 {
				st.ConfigFields = fields
				// 配置非法时（如手改配置文件）退回默认值展示，不影响列表可用
				values, err := NormalizeConfig(fields, sn.cfg)
				if err != nil {
					values, _ = NormalizeConfig(fields, nil)
				}
				st.Config = values
			}
		})
		out = append(out, st)
	}
	return out
}

// namedTool 是读取过一次名字的工具快照：名称校验、归属登记与脱敏登记都复用
// 这份名称，不再重复回调 Tool.Name()。
type namedTool struct {
	name string
	tool Tool
}

// namedTools 读取工具名并把 Name() 的 panic 统一转成错误：调用方通常正持有
// Manager 的写锁，panic 若直接向外传播会让锁无法释放。
func (m *Manager) namedTools(pluginName string, tools []Tool) ([]namedTool, error) {
	out := make([]namedTool, 0, len(tools))
	lang := m.lang()
	for _, t := range tools {
		var tn string
		if err := safelyErr(lang, pluginName, "ToolName", func() error {
			tn = t.Name()
			return nil
		}); err != nil {
			return nil, err
		}
		out = append(out, namedTool{name: tn, tool: t})
	}
	return out, nil
}

// registerRedactorsLocked 把插件当前提供的工具中实现 ToolHistoryRedactor 的能力
// 按工具名登记到 Manager。只增改不删除：插件停止后释放工具清单时，先前登记的脱敏
// 能力仍须保留。调用方须持 m.mu。
func (m *Manager) registerRedactorsLocked(name string, tools []namedTool) {
	lang := m.lang()
	for _, t := range tools {
		r, ok := t.tool.(ToolHistoryRedactor)
		if !ok {
			continue
		}
		tn := t.name
		// 双保险：工具归属校验已经挡住跨插件重名，这里也不允许覆盖别的插件
		// 已登记的脱敏能力。
		if prev, exists := m.redactors[tn]; exists && prev.plugin != name {
			continue
		}
		m.redactors[tn] = HistoryRedactor{plugin: name, lang: lang, impl: r}
	}
}

// validateToolsLocked 校验工具名在插件之间唯一：同一插件可更新自己的工具，但
// 不能占用别的插件已登记的工具名（否则 FindTool 与脱敏能力会指向不同插件）。
func (m *Manager) validateToolsLocked(name string, tools []namedTool) error {
	seen := make(map[string]bool, len(tools))
	for _, t := range tools {
		tn := t.name
		if seen[tn] {
			return fmt.Errorf("插件 %q 重复提供工具 %q", name, tn)
		}
		seen[tn] = true
		if owner, ok := m.toolOwners[tn]; ok && owner != name {
			return fmt.Errorf("插件 %q 的工具 %q 与插件 %q 冲突", name, tn, owner)
		}
	}
	return nil
}

// claimToolsLocked 记录工具名归属。调用方须先通过 validateToolsLocked。
func (m *Manager) claimToolsLocked(name string, tools []namedTool) {
	for _, t := range tools {
		m.toolOwners[t.name] = name
	}
}

// refreshToolsLocked 在 Init 成功后重新读取工具清单：先校验工具名唯一性，再登记
// 归属与脱敏能力。冲突或工具名读取 panic 时不做任何改动，既有登记保留。
// 调用方须持 m.mu。
func (m *Manager) refreshToolsLocked(name string, p Plugin) error {
	var tools []Tool
	if err := safelyErr(m.lang(), name, "Tools", func() error {
		tools = p.Tools()
		return nil
	}); err != nil {
		return err
	}
	namedTools, err := m.namedTools(name, tools)
	if err != nil {
		return err
	}
	if err := m.validateToolsLocked(name, namedTools); err != nil {
		return err
	}
	m.claimToolsLocked(name, namedTools)
	m.registerRedactorsLocked(name, namedTools)
	return nil
}

// ToolRedactors 返回由 Manager 登记的全部工具历史脱敏能力（注册时登记，初始化与
// 配置重载后更新，独立于插件此刻是否启用，也不依赖运行时 Tools() 的返回），工具名
// 在注册、初始化与配置重载时都校验唯一。能力包成 HistoryRedactor：绑定插件名与
// 语言并统一隔离 panic。
//
// 工具声明与执行仍受启用开关控制，但模型可能按已注入的提示调用一个刚被关掉的工具，
// 或请求发出前插件已被关闭：落盘脱敏按已注册工具维护，不随开关时序变化。
func (m *Manager) ToolRedactors() map[string]HistoryRedactor {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make(map[string]HistoryRedactor, len(m.redactors))
	maps.Copy(out, m.redactors)
	return out
}

// EnabledTools 返回所有启用插件的工具（按注册顺序）。
func (m *Manager) EnabledTools() []Tool {
	var out []Tool
	for _, e := range enabledAs[Plugin](m) {
		var tools []Tool
		safely(m.lang(), e.name, "Tools", func() { tools = e.impl.Tools() })
		out = append(out, tools...)
	}
	return out
}

// FindTool 在启用插件中按名查找工具。
func (m *Manager) FindTool(name string) (Tool, bool) {
	for _, e := range enabledAs[Plugin](m) {
		var tools []Tool
		safely(m.lang(), e.name, "Tools", func() { tools = e.impl.Tools() })
		for _, t := range tools {
			if t.Name() == name {
				return t, true
			}
		}
	}
	return nil, false
}

// SystemPrompts 返回所有启用插件的非空提示词片段（按注册顺序）。
func (m *Manager) SystemPrompts() []string {
	var out []string
	for _, e := range enabledAs[Plugin](m) {
		var frag string
		safely(m.lang(), e.name, "SystemPrompt", func() { frag = e.impl.SystemPrompt() })
		if frag != "" {
			out = append(out, frag)
		}
	}
	return out
}

// StatusLines 返回所有启用插件贡献的状态行（按注册顺序）。
// 只问启用的插件：被禁用的插件没有运行状况可言，报一行「已停」只是噪声。
func (m *Manager) StatusLines(lang string) []string {
	var out []string
	for _, e := range enabledAs[StatusReporter](m) {
		var lines []string
		safely(m.lang(), e.name, "StatusLines", func() { lines = e.impl.StatusLines(lang) })
		for _, line := range lines {
			if line != "" {
				out = append(out, line)
			}
		}
	}
	return out
}

// DecideScope 裁决本轮对话的可见域。
//
// 单所有者：按注册顺序第一个返回非零 Scope 的插件胜出，其余被忽略并记日志。
// Write 会被插件用来拼持久化目录，因此按插件名的字符集校验，非法则整条裁决作废
// 降级为零值——降级成「不限制」比让一个 "../x" 之类的标签流进文件路径安全得多。
func (m *Manager) DecideScope(ctx context.Context, ev TurnEvent) Scope {
	var out Scope
	owner := ""
	for _, e := range enabledAs[ScopeDecider](m) {
		var (
			sc  Scope
			err error
		)
		safely(m.lang(), e.name, "DecideScope", func() { sc, err = e.impl.DecideScope(ctx, ev) })
		if err != nil {
			i18n.Logf(m.lang(), "log.plugin.scope_failed", "插件 %q 裁决可见域失败，按不限制处理: %v", e.name, err)
			continue
		}
		if sc.IsZero() {
			continue
		}
		if !ValidDomainTag(sc.Write) {
			i18n.Logf(m.lang(), "log.plugin.scope_bad_tag", "插件 %q 返回了非法的可见域标签 %q，已忽略", e.name, sc.Write)
			continue
		}
		if owner != "" {
			i18n.Logf(m.lang(), "log.plugin.scope_taken", "插件 %q 的可见域裁决被忽略：本轮已由插件 %q 决定", e.name, owner)
			continue
		}
		out, owner = sc, e.name
	}
	return out
}

// failureTextMaxRunes 是转译文本的长度上限。它会以助手消息落盘并直接展示，
// 一句台词用不到更多；超限截断而不是作废——插件已经接手，缺一截好过整条丢弃。
const failureTextMaxRunes = 500

// TranslateFailure 在一轮对话失败后，给插件一个把失败转成一句面向用户回复的机会。
//
// 单所有者：第一个返回非空文本的插件胜出，其余被忽略并记日志——两个插件各给
// 一句「台词」是无法合并的组合，与 DecideScope 同理。但征询按**逆注册序**进行，
// 与 DecideScope 相反：提示词注入的约定是靠后注册的片段覆盖靠前的（里人格设定
// 「优先于上文的角色设定」正是这个语义），一句台词该由最上层的那个声音说出，
// 所以最后注册的转译者最先拿到机会。
func (m *Manager) TranslateFailure(ctx context.Context, ev TurnFailure) (string, bool) {
	var out string
	owner := ""
	for _, e := range reversed(enabledAs[FailureTranslator](m)) {
		var (
			text string
			ok   bool
		)
		safely(m.lang(), e.name, "TranslateFailure", func() { text, ok = e.impl.TranslateFailure(ctx, ev) })
		text = strings.TrimSpace(text)
		if !ok || text == "" {
			continue
		}
		if owner != "" {
			i18n.Logf(m.lang(), "log.plugin.failure_taken", "插件 %q 的失败转译被忽略：本轮已由插件 %q 接手", e.name, owner)
			continue
		}
		if r := []rune(text); len(r) > failureTextMaxRunes {
			text = string(r[:failureTextMaxRunes])
		}
		out, owner = text, e.name
	}
	return out, owner != ""
}

// TurnPrompts 在可见域裁决完成后收集各插件的一次性提示词片段（按注册顺序，已滤空）。
// 插件返回的错误只记日志：少一段提示词应当降级，不该让整轮对话失败。
func (m *Manager) TurnPrompts(ctx context.Context, ev TurnEvent) []string {
	var out []string
	for _, e := range enabledAs[TurnPrompter](m) {
		// 实际征询过的插件登记为参与者及其生命周期代数：即便它在收尾前被禁用，
		// 也要按参与本轮的那个实例结算；停止后重新初始化的新实例不接收旧轮次。
		m.recordTurnParticipant(ctx, e.name, e.gen)
		var (
			frag string
			err  error
		)
		safely(m.lang(), e.name, "TurnPrompt", func() { frag, err = e.impl.TurnPrompt(ctx, ev) })
		if err != nil {
			i18n.Logf(m.lang(), "log.plugin.turnprompt_failed", "插件 %q 生成本轮提示词失败: %v", e.name, err)
			continue
		}
		if frag != "" {
			out = append(out, frag)
		}
	}
	return out
}

// CompactPrompts 收集启用插件为压缩摘要提示词追加的要求（按注册顺序，已滤掉空串）。
// 与 SystemPrompts 同一族的收集：在锁外逐个调用，单个插件的 panic 不影响其余。
func (m *Manager) CompactPrompts(ctx context.Context) []string {
	var out []string
	for _, e := range enabledAs[CompactPrompter](m) {
		var frag string
		safely(m.lang(), e.name, "CompactPrompt", func() { frag = e.impl.CompactPrompt(ctx) })
		if frag = strings.TrimSpace(frag); frag != "" {
			out = append(out, frag)
		}
	}
	return out
}

// NotifyCompact 在会话历史被替换前广播压缩事件，返回各插件的注记（按注册顺序，已滤掉空串）。
// 插件返回的错误只记录日志，不阻断压缩——压缩是上下文溢出时的保底手段，不能被插件卡住。
//
// 这里是回调必须走出锁外最硬的理由：memory 的 OnCompact 内含一次真实的模型往返。
func (m *Manager) NotifyCompact(ctx context.Context, ev CompactEvent) []string {
	var notes []string
	for _, e := range enabledAs[CompactObserver](m) {
		var (
			note string
			err  error
		)
		safely(m.lang(), e.name, "OnCompact", func() { note, err = e.impl.OnCompact(ctx, ev) })
		if err != nil {
			i18n.Logf(m.lang(), "log.plugin.compact_failed", "插件 %q 处理压缩事件失败: %v", e.name, err)
			continue
		}
		if note != "" {
			notes = append(notes, note)
		}
	}
	return notes
}

// NotifyTurnEnd 在一轮对话成功结束后广播给实现了 TurnObserver 的插件。
// 除了此刻启用的插件，轮次开始时抓下的观察者快照里、中途被禁用但仍处于初始化状态
// 的插件也会收到：它们已经参与过这一轮，禁用在收尾前发生不能让已执行的工作丢失结算。
// 广播发生在轮次收尾的同步路径上，实现须快速返回。
func (m *Manager) NotifyTurnEnd(ctx context.Context, ev TurnEndEvent) {
	for _, e := range m.turnObservers(ctx) {
		// 前面的回调可能停用了后面的插件；每个回调前重新核验生命周期，已 Stop 的
		// 实例不再回调，停止后重新初始化的实例也因代数不同被跳过。
		if !m.turnCandidateAlive(e.name, e.gen) {
			continue
		}
		safely(m.lang(), e.name, "OnTurnEnd", func() { e.impl.OnTurnEnd(ctx, ev) })
	}
}

// NotifyTurnAbort 在一轮对话失败结束后广播给实现了 TurnAbortObserver 的插件。
// 与 NotifyTurnEnd 相同，轮次开始时抓下的观察者快照里中途被禁用但尚未停止的插件
// 也会收到失败的收尾。广播发生在轮次失败的同步路径上，实现须快速返回。
func (m *Manager) NotifyTurnAbort(ctx context.Context, ev TurnAbortEvent) {
	for _, e := range m.turnAbortObservers(ctx) {
		if !m.turnCandidateAlive(e.name, e.gen) {
			continue
		}
		safely(m.lang(), e.name, "OnTurnAbort", func() { e.impl.OnTurnAbort(ctx, ev) })
	}
}

// NotifySessionIdle 在会话轮次锁真正释放之后广播给所有实现 SessionIdleObserver
// 的启用插件。调用点必须在 Unlock 之后；OnTurnEnd 仍在锁内。
func (m *Manager) NotifySessionIdle(ctx context.Context, sessionID string) {
	for _, e := range enabledAs[SessionIdleObserver](m) {
		safely(m.lang(), e.name, "OnSessionIdle", func() { e.impl.OnSessionIdle(ctx, sessionID) })
	}
}

// NotifyNotice 在一条会话注记落盘后广播给所有实现 NoticeObserver 的启用插件。
// 在注记写入方的路径上调用，实现须快速返回。
func (m *Manager) NotifyNotice(ctx context.Context, ev NoticeEvent) {
	for _, e := range enabledAs[NoticeObserver](m) {
		safely(m.lang(), e.name, "OnNotice", func() { e.impl.OnNotice(ctx, ev) })
	}
}

// ---------- 状态持久化（plugins.state.json） ----------

// persistedEntry 是单个插件的持久化状态（开关 + 界面上改过的配置）。
type persistedEntry struct {
	Enabled bool           `json:"enabled"`
	Config  map[string]any `json:"config,omitempty"`
}

// loadState 读取状态文件，兼容旧格式（name -> bool）。
func (m *Manager) loadState() map[string]persistedEntry {
	state := map[string]persistedEntry{}
	if m.statePath == "" {
		return state
	}
	raw, err := os.ReadFile(m.statePath)
	if err != nil {
		return state
	}
	var items map[string]json.RawMessage
	if err := json.Unmarshal(raw, &items); err != nil {
		return state
	}
	for name, item := range items {
		var enabled bool
		if err := json.Unmarshal(item, &enabled); err == nil {
			state[name] = persistedEntry{Enabled: enabled}
			continue
		}
		var pe persistedEntry
		if err := json.Unmarshal(item, &pe); err == nil {
			state[name] = pe
		}
	}
	return state
}

func (m *Manager) saveStateLocked() {
	if m.statePath == "" {
		return
	}
	state := map[string]persistedEntry{}
	for name, e := range m.entries {
		// 只持久化界面上改过的配置，未改动的插件仍跟随配置文件；
		// 落盘写的是「用户想开」而不是「此刻跑着」：初始化失败只是这一次没起来，
		// 不该把用户的意图改写成关闭。被依赖强制关掉的同理。
		state[name] = persistedEntry{Enabled: e.wanted || e.forcedOff, Config: e.userCfg}
	}
	raw, _ := json.MarshalIndent(state, "", "  ")
	_ = os.MkdirAll(filepath.Dir(m.statePath), 0o755)
	// 0600：插件配置里可能有用户不愿外泄的内容（提示词设定、触发词等），与 models.json 一致
	if err := atomicfile.WriteFile(m.statePath, raw, 0o600); err != nil {
		i18n.Logf(m.lang(), "log.plugin.save_state_failed", "保存插件状态失败: %v", err)
	}
}

// pluginDiagnostic 是一个插件最近一次初始化的失败记录。
// At 只在错误原文不变时沿用旧值，免得每次重写都把同一件事的时间刷新成「刚刚」。
type pluginDiagnostic struct {
	Error string    `json:"error"`
	At    time.Time `json:"at"`
}

// diagnosticsPath 与插件数据落在同一个根上。
//
// 评测（wen eval）用 WithStateDir 把插件数据搬进临时目录，但 statePath 仍指向正式
// 配置目录；诊断若按 statePath 推导，评测里的初始化成败就会改写正式记录。有
// stateDir 时跟随它，没有时才回落到 statePath 的同级目录。
func (m *Manager) diagnosticsPath() string {
	if m.stateDir != "" {
		return filepath.Join(m.stateDir, "plugins.diagnostics.json")
	}
	if m.statePath == "" {
		return ""
	}
	return filepath.Join(filepath.Dir(m.statePath), "plugins.diagnostics.json")
}

// loadDiagnosticsLocked 读一次诊断记录并缓存。调用方须持 m.mu。
func (m *Manager) loadDiagnosticsLocked() map[string]pluginDiagnostic {
	if m.diagLoaded {
		return m.diag
	}
	m.diagLoaded = true
	m.diag = map[string]pluginDiagnostic{}
	path := m.diagnosticsPath()
	if path == "" {
		return m.diag
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return m.diag
	}
	if err := json.Unmarshal(raw, &m.diag); err != nil {
		i18n.Logf(m.lang(), "log.plugin.bad_diagnostics", "插件诊断文件无效，已忽略: %v", err)
		m.diag = map[string]pluginDiagnostic{}
	} else if m.diag == nil {
		m.diag = map[string]pluginDiagnostic{}
	}
	return m.diag
}

// saveDiagnosticsLocked 把当前失败记录落盘。调用方须持 m.mu。
//
// 从已加载的诊断表增量更新，而不是按当前 m.entries 重建：注册是逐个进行的，
// A 恢复成功时 B 可能还没注册，重建会把 B 的历史错误一起删掉。未注册条目要等
// Resolve 确认全部注册完成后再清（见 pruneDiagnosticsLocked）。
//
// 只写失败项：插件成功初始化后它的旧记录就删掉，下一次启动不会再把已经好了的
// 错误翻出来。文件可能为空对象，保留它比删掉更省事——删掉与「没失败过」是同一种
// 状态，下次失败会重新创建。
func (m *Manager) saveDiagnosticsLocked() {
	path := m.diagnosticsPath()
	if path == "" {
		return
	}
	out := make(map[string]pluginDiagnostic, len(m.diag))
	for name, d := range m.diag {
		out[name] = d
	}
	for name, e := range m.entries {
		if e.initError == "" {
			delete(out, name)
			continue
		}
		at := time.Now()
		if prev, ok := out[name]; ok && prev.Error == e.initError && !prev.At.IsZero() {
			at = prev.At
		}
		out[name] = pluginDiagnostic{Error: e.initError, At: at}
	}
	m.diag = out
	m.diagLoaded = true
	raw, _ := json.MarshalIndent(out, "", "  ")
	_ = os.MkdirAll(filepath.Dir(path), 0o755)
	if err := atomicfile.WriteFile(path, raw, 0o600); err != nil {
		i18n.Logf(m.lang(), "log.plugin.save_diagnostics_failed", "保存插件诊断信息失败: %v", err)
	}
}

// pruneDiagnosticsLocked 清掉已经不再注册的插件的诊断记录，返回是否有变化。
// 调用方须持 m.mu，并且只在全部插件注册完成之后调用：注册途中清会把还没轮到
// 的插件当成「已卸载」。离线/评测的只读路径不调用。
func (m *Manager) pruneDiagnosticsLocked() bool {
	if m.diagnosticsPath() == "" {
		return false
	}
	m.loadDiagnosticsLocked()
	changed := false
	for name := range m.diag {
		if _, ok := m.entries[name]; !ok {
			delete(m.diag, name)
			changed = true
		}
	}
	return changed
}
