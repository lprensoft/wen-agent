package discordbot

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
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
	// 仅靠 duration_secs、Flags 为 0 的附件不能算语音消息，必须留在普通 Files 路径
	durOnlyFile := discordAttachment{Filename: "b.ogg", ContentType: "audio/ogg", URL: "https://cdn.example/b.ogg", DurationSecs: &dur}
	mp3 := discordAttachment{Filename: "song.mp3", ContentType: "audio/mpeg", URL: "https://cdn.example/s.mp3"}
	img := discordAttachment{Filename: "a.png", ContentType: "image/png", URL: "https://cdn.example/a.png"}

	voices, rest := splitDiscordVoiceAttachments([]discordAttachment{voice, mp3, img, durOnlyFile})
	if len(voices) != 1 || len(rest) != 3 {
		t.Fatalf("语音与普通附件分流不符: voices=%d rest=%d", len(voices), len(rest))
	}
	if voices[0].Filename != "a.ogg" || rest[2].Filename != "b.ogg" {
		t.Fatalf("只有 IS_VOICE_MESSAGE 的附件才进语音路径: voices=%+v rest=%+v", voices, rest)
	}
	if isDiscordVoiceAttachment(discordAttachment{Filename: "x", ContentType: "video/mp4", URL: "https://cdn.example/x", Flags: discordFlagVoiceMessage}) {
		t.Fatal("非音频 MIME 不应进语音转写")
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

	// Core 的 TranscribeAudio 负责真正转写；p.transcribe 与 asrActive 供 asrReady 判断。
	p := &Plugin{
		lang: "en", client: srv.Client(), core: c,
		transcribe: func(context.Context, []byte, string) (string, error) { return "", nil },
		asrActive:  func() bool { return true },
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

func TestDiscordVoiceLimitsAndNilASRActive(t *testing.T) {
	var downloads int
	elevenMB := make([]byte, 11<<20)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		downloads++
		if strings.Contains(r.URL.Path, "/b") {
			_, _ = w.Write(elevenMB)
			return
		}
		_, _ = w.Write([]byte("x"))
	}))
	defer srv.Close()

	p := &Plugin{lang: "zh", client: srv.Client()}
	p.transcribe = func(context.Context, []byte, string) (string, error) { return "tr", nil }
	p.asrActive = nil
	if p.asrReady() {
		t.Fatal("ASRActive 为 nil 时 asrReady 必须为 false")
	}

	// 开启探针后验证批量条数上限（最多 MaxFiles=4 段，保留已下载的前 4 段并给提示）
	p.asrActive = func() bool { return true }
	var six []discordAttachment
	for i := 0; i < 6; i++ {
		six = append(six, discordAttachment{
			Filename: fmt.Sprintf("v%d.ogg", i), ContentType: "audio/ogg",
			Size: 2, URL: srv.URL + fmt.Sprintf("/%d", i),
		})
	}
	out, note := p.inboundVoice(context.Background(), six)
	if len(out) != 4 || note == "" || downloads != 4 {
		t.Fatalf("条数上限不符: len=%d downloads=%d note=%q", len(out), downloads, note)
	}

	// 总量预算：声明单段 11 MB，第 4 段声明后合计 44 MB > 40 MB，预检拦截且不下载第 4 段
	downloads = 0
	var big []discordAttachment
	for i := 0; i < 4; i++ {
		big = append(big, discordAttachment{
			Filename: "b.ogg", ContentType: "audio/ogg", Size: 11 << 20, URL: srv.URL + "/b",
		})
	}
	outBig, noteBig := p.inboundVoice(context.Background(), big)
	if len(outBig) != 3 || noteBig == "" || downloads != 3 {
		t.Fatalf("总量上限不符: len=%d downloads=%d note=%q", len(outBig), downloads, noteBig)
	}

	// 端到端：ASRActive 为 nil 时语音附件仍走原普通文件路径（RunTurnMedia），不转写
	store, err := session.NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	trCh := make(chan string, 2)
	fileCh := make(chan []llm.FilePart, 2)
	c, err := imbot.New(imbot.Config{
		PluginName: "discord_bot", Sender: &voiceTestSender{}, StateDir: t.TempDir(), Lang: "en",
		Allow: func(string) bool { return true },
		TranscribeAudio: func(context.Context, []byte, string) (string, error) {
			trCh <- "called"
			return "tr", nil
		},
		RunTurn: func(_ context.Context, _, text string) (string, error) { return text, nil },
		RunTurnMedia: func(_ context.Context, _, _ string, _ []llm.ImagePart, files []llm.FilePart) (string, error) {
			fileCh <- files
			return "ok", nil
		},
		NewSession: func() (string, error) { m, e := store.Create(); return m.ID, e },
		Sessions:   store,
	})
	if err != nil {
		t.Fatal(err)
	}
	c.Start(context.Background())
	t.Cleanup(c.Stop)

	p.core = c
	p.asrActive = nil
	raw, _ := json.Marshal(map[string]any{
		"id": "nil-probe-1", "channel_id": "dm1", "content": "",
		"author": map[string]any{"id": "u1"},
		"attachments": []map[string]any{{
			"filename": "voice.ogg", "content_type": "audio/ogg", "size": 1, "url": srv.URL + "/v.ogg", "flags": 8192,
		}},
	})
	p.handleMessageCreate(context.Background(), gatewayFrame{D: raw})
	select {
	case files := <-fileCh:
		if len(files) != 1 || files[0].Name != "voice.ogg" {
			t.Fatalf("ASRActive=nil 时语音附件应走原文件路径: %+v", files)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("ASRActive=nil 时未走原文件路径")
	}
	select {
	case <-trCh:
		t.Fatal("ASRActive=nil 时不应触发转写")
	case <-time.After(100 * time.Millisecond):
	}
}
