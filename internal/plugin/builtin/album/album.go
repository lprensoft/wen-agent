// Package album 让角色从本地相册挑选照片。照片和说明共用，发送记录按可见域隔离。
package album

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"

	"wen/internal/clock"
	"wen/internal/i18n"
	"wen/internal/imbot"
	"wen/internal/plugin"
	"wen/internal/session"
)

type settings struct {
	lang, root, base, captions string
	collect, captionState      string
	days, perTurn, list, bytes int
	now                        func() time.Time
	started                    time.Time
	autoCaption                bool
	completeImages             plugin.CompleteImagesFunc
	sessions                   *session.Store
	generation                 uint64
	active                     bool
}

type Plugin struct {
	mu       sync.Mutex
	cfg      settings
	turnSent map[string]int
	sending  map[sendKey]bool

	storeMu  sync.Mutex // 串行化各 JSON 状态文件的读改写，不跨网络调用
	memSent  map[string]map[string]sentRecord
	scanMu   sync.Mutex
	badCache map[string]fileStamp

	actMu          sync.Mutex
	actions        map[string]plugin.ActionState
	inspectSeq     uint64
	inspectRunning int
	inspectDone    chan struct{}
	cancelInspect  context.CancelFunc

	capLoopCancel   context.CancelFunc
	cancelCapAct    context.CancelFunc
	capSeq          uint64
	capBusy         bool
	capBackoffUntil time.Time // 内存退避截止时刻：进度文件损坏或批次级失败期间压住模型调用
	capWG           sync.WaitGroup
}

func New() *Plugin { return &Plugin{} }

func (*Plugin) Name() string { return "album" }

func (*Plugin) Category() string { return plugin.CategoryPersona }

func (*Plugin) Requires() []string { return []string{"roleplay"} }

func (*Plugin) Description() string {
	return "本地相册：角色在合适的时候分享你放进相册的照片。"
}

func (*Plugin) ConfigFields() []plugin.ConfigField {
	return []plugin.ConfigField{
		{Key: "cooldown_days", Type: plugin.FieldInt, Default: 30, Min: plugin.IntPtr(0), Max: plugin.IntPtr(365),
			Label: "重发间隔（天）", Description: "同一张照片发出后隔多少天才能再发。设为 0 时每张只发一次。"},
		{Key: "max_per_turn", Type: plugin.FieldInt, Default: 1, Min: plugin.IntPtr(1), Max: plugin.IntPtr(2),
			Label: "每轮最多发送", Description: "一轮对话里最多发几张相册照片。"},
		{Key: "max_list", Type: plugin.FieldInt, Default: 12, Min: plugin.IntPtr(4), Max: plugin.IntPtr(30),
			Label: "每轮最多列出", Description: "每轮让角色看到几张照片的信息，优先列出未发过的。"},
		{Key: "max_inject_bytes", Type: plugin.FieldInt, Default: 2048, Min: plugin.IntPtr(512), Max: plugin.IntPtr(8192),
			Label: "清单字节上限", Description: "每轮相册清单占用的字节数上限。超出时先省略说明，再减少条数。"},
		{Key: "auto_caption", Type: plugin.FieldBool, Default: false,
			Label: "自动生成照片说明", Description: "后台用模型为还没写说明的照片（含收藏的照片）生成画面说明。优先使用辅助模型，未配辅助模型时用主模型；会产生模型费用并把照片发给模型服务。"},
	}
}

func (p *Plugin) Init(ic plugin.InitContext, cfg map[string]any) error {
	if ic.StateDir == "" {
		return errors.New(i18n.T(ic.Lang, "plugin.album.no_dir", "没有可用的持久化目录，无法创建相册。"))
	}
	root := filepath.Join(ic.StateDir, "photos")
	if err := os.MkdirAll(root, 0700); err != nil {
		return fmt.Errorf(i18n.T(ic.Lang, "plugin.album.mkdir", "创建相册目录失败：%w"), err)
	}
	now := time.Now
	if ic.Clock != nil {
		now = ic.Clock.Now
	}
	var sessions *session.Store
	if ic.SessionDir != "" {
		store, err := session.NewStore(ic.SessionDir)
		if err != nil {
			i18n.Logf(ic.Lang, "log.album.sessions", "相册打开会话目录失败，收藏照片功能不可用：%v", err)
		} else {
			sessions = store
		}
	}
	autoCaption := plugin.CfgBool(cfg, "auto_caption", false) && ic.CompleteImages != nil

	p.mu.Lock()
	if p.capLoopCancel != nil {
		p.capLoopCancel()
		p.capLoopCancel = nil
	}
	p.capBackoffUntil = time.Time{}
	p.cfg = settings{
		generation: p.cfg.generation, active: true,
		lang: ic.Lang, root: root, now: now, started: now(),
		base:           filepath.Join(ic.StateDir, "state"),
		captions:       filepath.Join(ic.StateDir, "captions.json"),
		collect:        filepath.Join(ic.StateDir, "collected"),
		captionState:   filepath.Join(ic.StateDir, "caption_auto.json"),
		autoCaption:    autoCaption,
		completeImages: ic.CompleteImages,
		sessions:       sessions,
		days:           plugin.CfgInt(cfg, "cooldown_days", 30),
		perTurn:        plugin.CfgInt(cfg, "max_per_turn", 1),
		list:           plugin.CfgInt(cfg, "max_list", 12),
		bytes:          plugin.CfgInt(cfg, "max_inject_bytes", 2048),
	}
	if !ic.Reload || p.turnSent == nil {
		p.turnSent = make(map[string]int)
	}
	if p.sending == nil {
		p.sending = make(map[sendKey]bool)
	}
	s := p.cfg
	manual := ic.ManualTime
	if s.autoCaption && !manual {
		var ctx context.Context
		ctx, p.capLoopCancel = context.WithCancel(context.Background())
		p.capWG.Add(1)
		go p.captionLoop(ctx, s)
	}
	p.mu.Unlock()
	return nil
}

func (p *Plugin) settings() settings {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.cfg
}

func (s settings) at(ctx context.Context) time.Time { return clock.NowOr(ctx, s.now) }

func (p *Plugin) Tools() []plugin.Tool {
	return []plugin.Tool{&listTool{p}, &sendTool{p, imbot.SendTurnImage}, &collectTool{p}}
}

func (p *Plugin) clearTurn(id string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	delete(p.turnSent, id)
}

func (p *Plugin) OnTurnEnd(_ context.Context, ev plugin.TurnEndEvent) { p.clearTurn(ev.SessionID) }

func (p *Plugin) OnTurnAbort(_ context.Context, ev plugin.TurnAbortEvent) { p.clearTurn(ev.SessionID) }

var _ plugin.Stoppable = (*Plugin)(nil)

// Stop 不等待对话或 IM 回执。已被后一次检查取代的任务也计入有界等待。
func (p *Plugin) Stop() {
	p.actMu.Lock()
	p.mu.Lock()
	p.cfg.active = false
	p.cfg.generation++
	clear(p.turnSent)
	if p.capLoopCancel != nil {
		p.capLoopCancel()
		p.capLoopCancel = nil
	}
	p.capBackoffUntil = time.Time{}
	p.mu.Unlock()
	p.inspectSeq++
	if p.cancelInspect != nil {
		p.cancelInspect()
		p.cancelInspect = nil
	}
	p.capSeq++
	if p.cancelCapAct != nil {
		p.cancelCapAct()
		p.cancelCapAct = nil
	}
	p.actions = nil
	done := p.inspectDone
	p.actMu.Unlock()
	if done != nil {
		select {
		case <-done:
		case <-time.After(2 * time.Second):
		}
	}
	waited := make(chan struct{})
	go func() {
		p.capWG.Wait()
		close(waited)
	}()
	select {
	case <-waited:
	case <-time.After(2 * time.Second):
	}
}
