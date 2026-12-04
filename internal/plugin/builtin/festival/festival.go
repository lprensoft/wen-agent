// Package festival 提供节气与节日感知的系统插件：每轮把今天的农历日期、节气与
// 公共节日作为环境事实注入上下文，当天有节日或节气时向开口理由公告板投一条理由，
// 并为「某一天」补一句客观事实供按日收束的日记使用。
//
// 它和 weather 是同一类：讲的是舞台之外那个现实世界的事实。角色不该自己从公历
// 推农历与节气——那几乎必然说错，而说错比不说更出戏。注入的只是事实，怎么用
// （提不提、拿不拿来开场）归角色自己。
//
// 插件不联网、不调模型、不提供工具，只做一次查表与日历计算。
package festival

import (
	"context"
	"os"
	"strings"
	"sync"
	"time"

	"wen/internal/clock"
	"wen/internal/i18n"
	"wen/internal/plugin"
	"wen/internal/prompt"
)

const (
	defaultCueHour        = 8
	defaultTomorrowFrom   = 18
	cueTick               = time.Minute
	injectBudget          = 200 // 每轮片段的中文字节上限
	defaultLunarInjection = true
	defaultCueEnabled     = true
)

// Plugin 是 festival 系统插件。
type Plugin struct {
	mu sync.RWMutex

	lang         string // 进程语言，提示词、状态行与理由文本据此取用
	injectLunar  bool
	cueEnabled   bool
	cueHour      int
	tomorrowFrom int
	stateDir     string
	clock        clock.Clock // nil 表示系统时间
	warned       bool        // 「没有持久化目录」只记一次日志

	// 去重状态：投过的键 → 投递那一轮的日期（用于剪枝）。没有 StateDir 时只在内存里。
	stateMu sync.Mutex
	cued    map[string]string
	loaded  bool

	// 后台循环。Init 可重入，每次先停旧的再起新的。
	cancel context.CancelFunc
	wg     sync.WaitGroup
}

// New 造一个未被初始化的插件。
func New() *Plugin {
	return &Plugin{
		injectLunar:  defaultLunarInjection,
		cueEnabled:   defaultCueEnabled,
		cueHour:      defaultCueHour,
		tomorrowFrom: defaultTomorrowFrom,
		cued:         map[string]string{},
	}
}

func (p *Plugin) Name() string { return "festival" }

func (p *Plugin) Category() string { return plugin.CategoryPersona }

func (p *Plugin) Description() string {
	return "节气与节日：每轮告知今天的农历日期、节气与公共节日，当天有节日或节气时向主动开口投递理由"
}

// Requires 硬依赖 roleplay：没有角色，一行节日就只是上下文里的噪声。
func (p *Plugin) Requires() []string { return []string{"roleplay"} }

func (p *Plugin) ConfigFields() []plugin.ConfigField {
	return []plugin.ConfigField{
		{
			Key: "lunar", Label: "注入农历日期", Type: plugin.FieldBool,
			Description: "每轮给出今天的农历月日（闰月会标出来）。关掉后只给节气与节日。",
			Default:     defaultLunarInjection,
		},
		{
			Key: "cue", Label: "节日当天投开口理由", Type: plugin.FieldBool,
			Description: "当天有节日或节气时，向主动开口投一条理由，让角色有机会自然地带到。" +
				"普通日子不投。",
			Default: defaultCueEnabled,
		},
		{
			Key: "cue_hour", Label: "几点投当天的理由", Type: plugin.FieldInt,
			Description: "每天从这个钟点起投当天的理由。理由通常到当天 21 点为止有效；钟点在 21 点之后时到次日零点。",
			Default:     defaultCueHour,
			Min:         plugin.IntPtr(0),
			Max:         plugin.IntPtr(23),
		},
		{
			Key: "tomorrow_from_hour", Label: "几点起看明天", Type: plugin.FieldInt,
			Description: "从这个钟点起，「明天」的节日与节气出现在注入里，也投明天的理由。" +
				"填 0 表示全天都看得到。",
			Default: defaultTomorrowFrom,
			Min:     plugin.IntPtr(0),
			Max:     plugin.IntPtr(23),
		},
	}
}

// Init 应用配置并（重）启动后台投递循环。可重入：先停上一轮循环。
//
// 没有持久化目录时不拒绝启用：去重退回内存，只影响「重启后可能重复提醒一次」，
// 不影响正确性。本插件零配置、不联网，不该因此起不来。
func (p *Plugin) Init(ictx plugin.InitContext, cfg map[string]any) error {
	p.Stop()

	// 数据在 Init 里解析一次，TurnPrompt 的同步路径上就只剩查表与日历计算。
	_, _ = calendar()

	lang := ictx.Lang
	p.mu.Lock()
	p.lang = lang
	p.injectLunar = plugin.CfgBool(cfg, "lunar", defaultLunarInjection)
	p.cueEnabled = plugin.CfgBool(cfg, "cue", defaultCueEnabled)
	p.cueHour = plugin.CfgInt(cfg, "cue_hour", defaultCueHour)
	p.tomorrowFrom = plugin.CfgInt(cfg, "tomorrow_from_hour", defaultTomorrowFrom)
	p.stateDir = ictx.StateDir
	p.clock = ictx.Clock
	p.warned = false
	p.mu.Unlock()

	p.loadState()
	if s := p.snapshot(); !s.cueEnabled {
		p.dropPending(p.nowTime())
	}
	if ictx.StateDir == "" {
		p.mu.Lock()
		p.warned = true
		p.mu.Unlock()
		i18n.Logf(lang, "log.festival.no_state_dir",
			"festival: 没有可用的持久化目录，投递去重只在内存里，重启后可能重复提醒一次")
	}
	if ictx.ManualTime {
		return nil // 手动时间线：不启循环，RunBackground 显式驱动
	}
	if !p.snapshot().cueEnabled {
		return nil // 不投理由就没有后台工作
	}

	ctx, cancel := context.WithCancel(context.Background())
	p.mu.Lock()
	p.cancel = cancel
	p.wg.Add(1)
	p.mu.Unlock()
	go p.loop(ctx)
	return nil
}

// Stop 停止投递循环。只做取消与有界等待，符合 Stoppable 契约。
func (p *Plugin) Stop() {
	p.mu.Lock()
	cancel := p.cancel
	p.cancel = nil
	p.mu.Unlock()
	if cancel != nil {
		cancel()
		p.wg.Wait()
	}
}

func (p *Plugin) Tools() []plugin.Tool { return nil }

// settings 是一次调用期间使用的配置快照。
type settings struct {
	lang         string
	injectLunar  bool
	cueEnabled   bool
	cueHour      int
	tomorrowFrom int
}

func (p *Plugin) snapshot() settings {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return settings{
		lang:         p.lang,
		injectLunar:  p.injectLunar,
		cueEnabled:   p.cueEnabled,
		cueHour:      p.cueHour,
		tomorrowFrom: p.tomorrowFrom,
	}
}

func (p *Plugin) langOf() string {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.lang
}

// nowTime 返回插件视角的「现在」：注入钟优先，否则系统时间。
func (p *Plugin) nowTime() time.Time {
	p.mu.RLock()
	c := p.clock
	p.mu.RUnlock()
	if c != nil {
		return c.Now()
	}
	return time.Now()
}

// SystemPrompt 注入静态判据，不随日期变化。
func (p *Plugin) SystemPrompt() string { return guideFor(p.langOf()) }

// TurnPrompt 注入今天的农历日期、节气与节日，短且只读内存与数据表。
//
// 越界年份不注入：数据答不上来的那天宁可不说，也不猜。
func (p *Plugin) TurnPrompt(_ context.Context, _ plugin.TurnEvent) (string, error) {
	s := p.snapshot()
	ds, err := calendar()
	if err != nil {
		return "", nil
	}
	now := p.nowTime()
	ev, ok := ds.eventsOn(now)
	if !ok {
		return "", nil
	}

	var lines []string
	if s.injectLunar && ev.hasLunar {
		lines = append(lines, prompt.Tf(s.lang, "prompt.festival.line.lunar", "农历：%s", lunarText(s.lang, ev.lunar)))
	}
	if ev.term != "" {
		lines = append(lines, prompt.Tf(s.lang, "prompt.festival.line.term", "节气：%s", termName(s.lang, ev.term)))
	}
	if ev.festival != "" {
		lines = append(lines, prompt.Tf(s.lang, "prompt.festival.line.festival", "节日：%s", festivalName(s.lang, ev.festival)))
	}

	var tomorrow string
	if s.tomorrowFrom <= 0 || now.Hour() >= s.tomorrowFrom {
		if tev, ok := ds.eventsOn(dateOnly(now).AddDate(0, 0, 1)); ok && tev.hasEvent() {
			tomorrow = prompt.Tf(s.lang, "prompt.festival.line.tomorrow", "明天：%s",
				strings.Join(eventNames(s.lang, tev), prompt.T(s.lang, "prompt.festival.join", "、")))
		}
	}

	block := stateHeaderFor(s.lang)
	if len(lines) > 0 {
		block += "\n" + strings.Join(lines, "\n")
	}
	if tomorrow != "" {
		withTomorrow := block + "\n" + tomorrow
		if len(withTomorrow) <= injectBudget {
			block = withTomorrow
		}
	}
	if len(lines) == 0 && tomorrow == "" {
		return "", nil
	}
	return block, nil
}

// eventNames 把一天的事件译成当前语言，节日在前。
func eventNames(lang string, ev dayEvent) []string {
	var out []string
	if ev.festival != "" {
		out = append(out, festivalName(lang, ev.festival))
	}
	if ev.term != "" {
		out = append(out, termName(lang, ev.term))
	}
	return out
}

// DayFacts 报一句那天的节日或节气。没有就返回 nil——补不上的那天宁可少一句。
func (p *Plugin) DayFacts(date string) []string {
	s := p.snapshot()
	ds, err := calendar()
	if err != nil {
		return nil
	}
	d, ok := parseDay(date)
	if !ok {
		return nil
	}
	ev, ok := ds.eventsOn(d)
	if !ok || !ev.hasEvent() {
		return nil
	}
	lunar := ""
	if ev.hasLunar {
		lunar = lunarText(s.lang, ev.lunar)
	}
	switch {
	case ev.festival != "" && ev.term != "":
		if lunar != "" {
			return []string{prompt.Tf(s.lang, "prompt.festival.dayfact.both", "节气：%s；节日：%s（农历%s）",
				termName(s.lang, ev.term), festivalName(s.lang, ev.festival), lunar)}
		}
		return []string{prompt.Tf(s.lang, "prompt.festival.dayfact.both_plain", "节气：%s；节日：%s",
			termName(s.lang, ev.term), festivalName(s.lang, ev.festival))}
	case ev.festival != "":
		if lunar != "" {
			return []string{prompt.Tf(s.lang, "prompt.festival.dayfact.festival", "节日：%s（农历%s）",
				festivalName(s.lang, ev.festival), lunar)}
		}
		return []string{prompt.Tf(s.lang, "prompt.festival.dayfact.festival_plain", "节日：%s",
			festivalName(s.lang, ev.festival))}
	default:
		return []string{prompt.Tf(s.lang, "prompt.festival.dayfact.term", "节气：%s", termName(s.lang, ev.term))}
	}
}

var _ plugin.DayReporter = (*Plugin)(nil)

// ensureStateDir 确保持久化目录存在，返回是否可用。
func (p *Plugin) stateAvailable() (string, bool) {
	p.mu.RLock()
	dir := p.stateDir
	p.mu.RUnlock()
	if dir == "" {
		return "", false
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		p.noteStateError(err)
		return "", false
	}
	return dir, true
}

// noteStateError 只在第一次失败时记日志：磁盘问题会在每次 Init 后重复出现。
func (p *Plugin) noteStateError(err error) {
	p.mu.Lock()
	warned := p.warned
	p.warned = true
	p.mu.Unlock()
	if !warned {
		i18n.Logf(p.langOf(), "log.festival.state_dir",
			"festival: 持久化目录不可用（%v），投递去重只在内存里", err)
	}
}
