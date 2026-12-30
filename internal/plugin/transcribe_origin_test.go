package plugin

import (
	"context"
	"path/filepath"
	"testing"
)

type transcribeOriginPlugin struct {
	name string
	ictx InitContext
}

func (p *transcribeOriginPlugin) Name() string         { return p.name }
func (p *transcribeOriginPlugin) Description() string  { return "捕获转写环境" }
func (p *transcribeOriginPlugin) SystemPrompt() string { return "" }
func (p *transcribeOriginPlugin) Tools() []Tool        { return nil }
func (p *transcribeOriginPlugin) Init(ic InitContext, _ map[string]any) error {
	p.ictx = ic
	return nil
}

func TestInitCtxForInjectsOriginIntoTranscribeAudioOnly(t *testing.T) {
	var trOrigin string
	var trInteractive bool
	var synthOrigin string
	m := NewManager(InitContext{
		TranscribeAudio: func(ctx context.Context, _ []byte, _ string) (string, error) {
			trOrigin = TurnOriginFrom(ctx)
			trInteractive = IsInteractive(ctx)
			return "ok", nil
		},
		SynthesizeSpeech: func(ctx context.Context, _ string) ([]byte, error) {
			synthOrigin = TurnOriginFrom(ctx)
			return []byte("mp3"), nil
		},
	}, filepath.Join(t.TempDir(), "plugins.state.json"))

	p := &transcribeOriginPlugin{name: "telegram_bot"}
	if err := m.Register(p, PluginConfig{Enabled: true}); err != nil {
		t.Fatal(err)
	}
	if p.ictx.TranscribeAudio == nil {
		t.Fatal("插件 Init 未拿到包装后的 TranscribeAudio")
	}

	// 调用方 ctx 原先带别的发起方，也应按 Complete 同规则被插件名覆盖，同时保留交互标记
	ctx := WithInteractive(WithTurnOrigin(context.Background(), "someone_else"))
	if _, err := p.ictx.TranscribeAudio(ctx, []byte("x"), "a.oga"); err != nil {
		t.Fatal(err)
	}
	if trOrigin != "telegram_bot" {
		t.Fatalf("转写闭包收到的 TurnOrigin = %q，期望 telegram_bot", trOrigin)
	}
	if !trInteractive {
		t.Fatal("包装 TurnOrigin 不应丢失 IsInteractive 标记")
	}
	if got := TurnOriginFrom(ctx); got != "someone_else" {
		t.Fatalf("调用方原 ctx 不应被改写，得到 %q", got)
	}

	// SynthesizeSpeech 不包装：对话工具里已有轮次发起方（heartbeat / telegram_bot），必须原样保留
	sctx := WithTurnOrigin(context.Background(), "heartbeat")
	if _, err := p.ictx.SynthesizeSpeech(sctx, "说话"); err != nil {
		t.Fatal(err)
	}
	if synthOrigin != "heartbeat" {
		t.Fatalf("SynthesizeSpeech 的发起方不应被插件名覆盖，实际 %q", synthOrigin)
	}
}
