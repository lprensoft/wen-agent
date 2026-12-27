package discordbot

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"wen/internal/imbot"
	"wen/internal/llm"
	"wen/internal/session"
)

type voiceTestSender struct {
	mu   sync.Mutex
	text []string
}

func (s *voiceTestSender) Send(_ context.Context, _, text, _ string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.text = append(s.text, text)
}

func (s *voiceTestSender) last() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.text) == 0 {
		return ""
	}
	return s.text[len(s.text)-1]
}

func TestDiscordVoiceAttachmentSplit(t *testing.T) {
	dur := 2.5
	voice := discordAttachment{Filename: "a.ogg", ContentType: "audio/ogg", URL: "https://cdn.example/a.ogg", Flags: discordFlagVoiceMessage}
	durVoice := discordAttachment{Filename: "b.ogg", ContentType: "audio/ogg", URL: "https://cdn.example/b.ogg", DurationSecs: &dur}
	mp3 := discordAttachment{Filename: "song.mp3", ContentType: "audio/mpeg", URL: "https://cdn.example/s.mp3"}
	img := discordAttachment{Filename: "a.png", ContentType: "image/png", URL: "https://cdn.example/a.png"}

	voices, rest := splitDiscordVoiceAttachments([]discordAttachment{voice, mp3, img, durVoice})
	if len(voices) != 2 || len(rest) != 2 {
		t.Fatalf("语音与普通附件分流不符: voices=%d rest=%d", len(voices), len(rest))
	}
}

func TestDiscordInboundVoiceAndOrdinaryAudio(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("audio-bytes"))
	}))
	defer srv.Close()

	store, err := session.NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	turnCh := make(chan string, 8)
	fileCh := make(chan []llm.FilePart, 8)
	sender := &voiceTestSender{}
	c, err := imbot.New(imbot.Config{
		PluginName: "discord_bot",
		Sender:     sender,
		StateDir:   t.TempDir(),
		Lang:       "en",
		Allow:      func(string) bool { return true },
		TranscribeAudio: func(_ context.Context, data []byte, name string) (string, error) {
			return "hello from voice", nil
		},
		RunTurn: func(_ context.Context, _, text string) (string, error) {
			turnCh <- text
			return "ok", nil
		},
		RunTurnMedia: func(_ context.Context, _, text string, _ []llm.ImagePart, files []llm.FilePart) (string, error) {
			fileCh <- files
			return "ok", nil
		},
		NewSession: func() (string, error) { m, err := store.Create(); return m.ID, err },
		Sessions:   store,
	})
	if err != nil {
		t.Fatal(err)
	}
	c.Start(context.Background())
	t.Cleanup(c.Stop)

	// Core 的 TranscribeAudio 负责真正转写；p.transcribe 非空供 asrReady 判断。
	p := &Plugin{
		lang: "en", client: srv.Client(), core: c,
		transcribe: func(context.Context, []byte, string) (string, error) { return "", nil },
	}

	msgSeq := 0
	payload := func(atts []map[string]any) gatewayFrame {
		msgSeq++
		raw, _ := json.Marshal(map[string]any{
			"id": fmt.Sprintf("m%d", msgSeq), "channel_id": "dm1", "content": "",
			"author": map[string]any{"id": "u1"}, "attachments": atts,
		})
		return gatewayFrame{D: raw}
	}

	// 普通 mp3 留在文件路径，不进 ASR
	mp3 := []map[string]any{
		{"filename": "song.mp3", "content_type": "audio/mpeg", "size": 11, "url": srv.URL + "/s.mp3"},
	}
	p.handleMessageCreate(context.Background(), payload(mp3))
	select {
	case files := <-fileCh:
		if len(files) != 1 || files[0].Name != "song.mp3" {
			t.Fatalf("普通 mp3 应走原文件路径: %+v", files)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("等待普通音频文件轮次超时")
	}
	select {
	case txt := <-turnCh:
		t.Fatalf("普通 mp3 不应走纯文本转写轮次: %q", txt)
	default:
	}

	// 语音消息（flags 8192）走 ASR
	p.handleMessageCreate(context.Background(), payload([]map[string]any{
		{"filename": "voice.ogg", "content_type": "audio/ogg", "size": 11, "url": srv.URL + "/v.ogg", "flags": 8192},
	}))
	select {
	case txt := <-turnCh:
		if txt != "[Voice] hello from voice" {
			t.Fatalf("语音转写文本应带 [Voice] 前缀且无汉字: %q", txt)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("等待纯语音转写轮次超时")
	}
	_ = sender.last()

	// 关闭 ASR：语音附件保持原有普通文件下载路径，不进 ASR
	p.asrActive = func() bool { return false }
	p.handleMessageCreate(context.Background(), payload([]map[string]any{
		{"filename": "voice.ogg", "content_type": "audio/ogg", "size": 11, "url": srv.URL + "/v.ogg", "flags": 8192},
	}))
	select {
	case files := <-fileCh:
		if len(files) != 1 || files[0].Name != "voice.ogg" {
			t.Fatalf("关闭 ASR 后语音附件应按原普通文件处理: %+v", files)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("关闭 ASR 后语音附件未走原文件路径")
	}
}

func containsVoicePrefix(s string) bool {
	for i := 0; i+7 <= len(s); i++ {
		if s[i:i+7] == "[Voice]" {
			return true
		}
	}
	return false
}
