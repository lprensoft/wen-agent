package agent

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"wen/internal/imbot"
	"wen/internal/llm"
	"wen/internal/plugin"
	"wen/internal/session"
	"wen/internal/usage"
)

type asrLedgerPlugin struct {
	name string
	tr   plugin.TranscribeAudioFunc
}

func (p *asrLedgerPlugin) Name() string         { return p.name }
func (p *asrLedgerPlugin) Description() string  { return "测试 ASR 入账归属" }
func (p *asrLedgerPlugin) SystemPrompt() string { return "" }
func (p *asrLedgerPlugin) Tools() []plugin.Tool { return nil }
func (p *asrLedgerPlugin) Init(ic plugin.InitContext, _ map[string]any) error {
	p.tr = ic.TranscribeAudio
	return nil
}

type captureTextSender struct {
	replies chan string
}

func (s *captureTextSender) Send(_ context.Context, _, text, _ string) {
	select {
	case s.replies <- text:
	default:
	}
}

func TestIMVoiceTranscriptionUsageOriginAndInteractive(t *testing.T) {
	asrSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/audio/transcriptions" {
			http.Error(w, "wrong path", http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"text":"早上好语音","usage":{"prompt_tokens":9,"completion_tokens":2,"total_tokens":11}}`))
	}))
	defer asrSrv.Close()

	for _, channelPlugin := range []string{"telegram_bot", "discord_bot", "slack_bot"} {
		t.Run(channelPlugin, func(t *testing.T) {
			store, err := session.NewStore(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			ledgerDir := t.TempDir()
			ledger, err := usage.Open(ledgerDir)
			if err != nil {
				t.Fatal(err)
			}

			ag := New(&mockProvider{}, newTestManager(t), store, Options{Model: "m", Lang: "zh"})
			ag.SetUsageLedger(ledger)

			var sawOrigin string
			var sawInteractive bool
			mgr := plugin.NewManager(plugin.InitContext{
				TranscribeAudio: func(ctx context.Context, data []byte, filename string) (string, error) {
					sawOrigin = plugin.TurnOriginFrom(ctx)
					sawInteractive = plugin.IsInteractive(ctx)
					return ag.TranscribeAudio(ctx, llm.ASRConfig{BaseURL: asrSrv.URL, Model: "whisper-1", Lang: "zh"}, data, filename)
				},
			}, filepath.Join(t.TempDir(), "plugins.state.json"))

			probe := &asrLedgerPlugin{name: channelPlugin}
			if err := mgr.Register(probe, plugin.PluginConfig{Enabled: true}); err != nil {
				t.Fatal(err)
			}

			turnText := make(chan string, 1)
			sender := &captureTextSender{replies: make(chan string, 4)}
			core, err := imbot.New(imbot.Config{
				PluginName:      channelPlugin,
				Sender:          sender,
				StateDir:        t.TempDir(),
				Lang:            "zh",
				Allow:           func(string) bool { return true },
				TranscribeAudio: probe.tr,
				RunTurn:         func(_ context.Context, _, text string) (string, error) { turnText <- text; return "收到", nil },
				NewSession:      func() (string, error) { m, e := store.Create(); return m.ID, e },
				Sessions:        store,
			})
			if err != nil {
				t.Fatal(err)
			}
			core.Start(context.Background())
			t.Cleanup(core.Stop)

			core.Handle(context.Background(), imbot.Message{
				UserID: "u1", Audio: []llm.FilePart{{Name: "voice.oga", MediaType: "audio/ogg", Data: []byte("ogg-bytes")}},
			})

			select {
			case txt := <-turnText:
				if txt != "【语音】早上好语音" {
					t.Fatalf("转写文本不符: %q", txt)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("等待语音转写轮次超时")
			}
			if sawOrigin != channelPlugin || !sawInteractive {
				t.Fatalf("Agent.TranscribeAudio 看到的 origin=%q interactive=%v，期望 origin=%q interactive=true", sawOrigin, sawInteractive, channelPlugin)
			}

			// 读取账本 JSONL 分片，断言 helper 记录 Origin 为该通道插件名而不是网页前台空串
			files, err := filepath.Glob(filepath.Join(ledgerDir, "*.jsonl"))
			if err != nil || len(files) == 0 {
				t.Fatalf("账本文件未生成: %v %v", files, err)
			}
			found := false
			for _, f := range files {
				raw, err := os.ReadFile(f)
				if err != nil {
					t.Fatal(err)
				}
				for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
					if line == "" {
						continue
					}
					var e usage.Entry
					if err := json.Unmarshal([]byte(line), &e); err != nil {
						t.Fatal(err)
					}
					if e.Kind != usage.KindHelper {
						continue
					}
					found = true
					if e.Origin != channelPlugin || e.Origin == "" {
						t.Fatalf("账本 Entry.Origin = %q，期望通道插件名 %q", e.Origin, channelPlugin)
					}
					if e.Prompt != 9 || e.Completion != 2 {
						t.Fatalf("账本 token 数不符: %+v", e)
					}
				}
			}
			if !found {
				t.Fatal("账本里没有找到 KindHelper 入账记录")
			}
		})
	}
}
