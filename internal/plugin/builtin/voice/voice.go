// Package voice 让角色在合适的场合把话用语音说出口（TTS，输出 MP3）。
// 语音服务配置在 models.json 的 speech.tts 段，由用户在设置页显式开启。
package voice

import (
	"context"
	"sync"

	"wen/internal/plugin"
)

const fallbackTurnKey = "\x00default"

type settings struct {
	lang       string
	maxPerTurn int
	maxChars   int
	synth      plugin.SynthesizeSpeechFunc
}

// Plugin 是语音插件。turnSent 按会话记录本轮已占用的语音名额，轮次收尾时清理。
type Plugin struct {
	mu       sync.Mutex
	cfg      settings
	turnSent map[string]int
}

func New() *Plugin { return &Plugin{} }

func (*Plugin) Name() string { return "voice" }

func (*Plugin) Category() string { return plugin.CategoryPersona }

func (*Plugin) Requires() []string { return []string{"roleplay"} }

func (*Plugin) Description() string {
	return "用语音说话：角色在合适的场合把想说的话以语音发出去（支持网页与 Telegram）。"
}

func (*Plugin) ConfigFields() []plugin.ConfigField {
	return []plugin.ConfigField{
		{
			Key: "max_per_turn", Type: plugin.FieldInt, Default: 1,
			Min: plugin.IntPtr(1), Max: plugin.IntPtr(3),
			Label:       "每轮最多发送语音条数",
			Description: "一轮对话里最多发出几条语音，避免连续刷屏。",
		},
		{
			Key: "max_chars", Type: plugin.FieldInt, Default: 500,
			Min: plugin.IntPtr(50), Max: plugin.IntPtr(2000),
			Label:       "单条语音最多字数",
			Description: "单条口播文字的字数上限。超出会拒绝并提示缩短或改用文字，不会截断后只说半句话。",
		},
	}
}

func (p *Plugin) Init(ic plugin.InitContext, cfg map[string]any) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.cfg = settings{
		lang:       ic.Lang,
		maxPerTurn: clampInt(plugin.CfgInt(cfg, "max_per_turn", 1), 1, 3),
		maxChars:   clampInt(plugin.CfgInt(cfg, "max_chars", 500), 50, 2000),
		synth:      ic.SynthesizeSpeech,
	}
	if !ic.Reload || p.turnSent == nil {
		p.turnSent = make(map[string]int)
	}
	return nil
}

func clampInt(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func (p *Plugin) settings() settings {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.cfg
}

func turnKey(id string) string {
	if id == "" {
		return fallbackTurnKey
	}
	return id
}

// reserveTurn 占用一个本轮名额。返回 false 表示已达上限。
func (p *Plugin) reserveTurn(sid string, max int) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	key := turnKey(sid)
	if p.turnSent[key] >= max {
		return false
	}
	p.turnSent[key]++
	return true
}

// releaseTurn 在未送出且未记录时归还名额，让模型改写短句或改用文字重试不受冤枉。
func (p *Plugin) releaseTurn(sid string, count bool) {
	if count {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	key := turnKey(sid)
	if p.turnSent[key] <= 1 {
		delete(p.turnSent, key)
	} else {
		p.turnSent[key]--
	}
}

func (p *Plugin) clearTurn(id string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	delete(p.turnSent, turnKey(id))
}

func (p *Plugin) OnTurnEnd(_ context.Context, ev plugin.TurnEndEvent) {
	p.clearTurn(ev.SessionID)
}

func (p *Plugin) OnTurnAbort(_ context.Context, ev plugin.TurnAbortEvent) {
	p.clearTurn(ev.SessionID)
}

func (p *Plugin) TurnPrompt(ctx context.Context, ev plugin.TurnEvent) (string, error) {
	sid := ev.SessionID
	if sid == "" {
		sid = plugin.SessionIDFrom(ctx)
	}
	p.clearTurn(sid)
	return "", nil
}

func (p *Plugin) Stop() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.cfg = settings{}
	p.turnSent = make(map[string]int)
}

func (p *Plugin) Tools() []plugin.Tool {
	return []plugin.Tool{newSendVoiceTool(p)}
}
