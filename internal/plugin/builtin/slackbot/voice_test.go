package slackbot

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"wen/internal/imbot"
	"wen/internal/llm"
	"wen/internal/session"
)

type roundTripFuncVoice func(*http.Request) (*http.Response, error)

func (f roundTripFuncVoice) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

type voiceSenderStub struct {
	mu   sync.Mutex
	text []string
}

func (s *voiceSenderStub) Send(_ context.Context, _, text, _ string) {
	s.mu.Lock()
	s.text = append(s.text, text)
	s.mu.Unlock()
}

func TestSlackVoiceClipPredicate(t *testing.T) {
	clip := slackFile{Name: "audio_message.webm", Mimetype: "audio/webm", DurationMS: 1500, Mode: "hosted"}
	mp3 := slackFile{Name: "song.mp3", Mimetype: "audio/mpeg", Filetype: "mp3", DurationMS: 0, Mode: "hosted"}
	if !isSlackVoiceClip(clip) {
		t.Fatal("带 duration_ms 的 audio/* clip 应判为语音消息")
	}
	if isSlackVoiceClip(mp3) {
		t.Fatal("普通上传的 mp3（无 duration_ms）不得一刀切判为语音")
	}
}

func TestSlackVoiceInboundASRAndOrdinaryFile(t *testing.T) {
	store, err := session.NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	turnCh := make(chan string, 4)
	fileCh := make(chan []llm.FilePart, 4)
	trCh := make(chan string, 4)
	c, err := imbot.New(imbot.Config{
		PluginName: "slack_bot",
		Sender:     &voiceSenderStub{},
		StateDir:   t.TempDir(),
		Lang:       "en",
		Allow:      func(string) bool { return true },
		TranscribeAudio: func(_ context.Context, data []byte, name string) (string, error) {
			trCh <- name
			return "good morning", nil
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

	client := &http.Client{Transport: roundTripFuncVoice(func(r *http.Request) (*http.Response, error) {
		if !strings.HasSuffix(r.URL.Hostname(), "slack.com") {
			return nil, io.EOF
		}
		if r.Header.Get("Authorization") != "Bearer xoxb-test" {
			return nil, io.EOF
		}
		return &http.Response{
			StatusCode: 200,
			Header:     http.Header{"Content-Type": []string{"audio/webm"}},
			Body:       io.NopCloser(strings.NewReader("clip-bytes")),
			Request:    r,
		}, nil
	})}

	p := &Plugin{
		lang: "en", botToken: "xoxb-test", client: client, core: c,
		transcribe: func(context.Context, []byte, string) (string, error) { return "", nil },
		asrActive:  func() bool { return true },
	}

	rawEvent := func(files []map[string]any) json.RawMessage {
		b, _ := json.Marshal(map[string]any{
			"type": "event_callback", "event_id": "Ev-" + time.Now().Format("150405.000000"),
			"event": map[string]any{
				"type": "message", "channel": "D1", "channel_type": "im", "user": "U1",
				"ts": "1700000000.1", "subtype": "file_share", "files": files,
			},
		})
		return b
	}

	// 语音 clip 走 ASR，文件名保留 .webm
	p.handleEvent(context.Background(), rawEvent([]map[string]any{{
		"name": "audio_message.webm", "mimetype": "audio/webm", "filetype": "webm", "duration_ms": 2000,
		"size": 10, "mode": "hosted", "url_private": "https://files.slack.com/files-pri/T1/a.webm",
	}}), "env1")

	select {
	case name := <-trCh:
		if name != "audio_message.webm" {
			t.Fatalf("转写文件名未保留扩展名: %q", name)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("语音 clip 未进入转写")
	}
	select {
	case text := <-turnCh:
		if text != "[Voice] good morning" {
			t.Fatalf("语音转写文本不符: %q", text)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("语音轮次超时")
	}

	// 普通 mp3 仍走原文件路径，不进 ASR
	p.handleEvent(context.Background(), rawEvent([]map[string]any{{
		"name": "song.mp3", "mimetype": "audio/mpeg", "filetype": "mp3",
		"size": 10, "mode": "hosted", "url_private": "https://files.slack.com/files-pri/T1/song.mp3",
	}}), "env2")
	select {
	case files := <-fileCh:
		if len(files) != 1 || files[0].Name != "song.mp3" {
			t.Fatalf("普通 mp3 文件路径异常: %+v", files)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("普通 mp3 未走原文件路径")
	}
	select {
	case name := <-trCh:
		t.Fatalf("普通 mp3 不应被转写: %q", name)
	case <-time.After(100 * time.Millisecond):
	}

	// 关闭 ASR 时语音 clip 保持原有行为（作为普通文件走 inboundFiles，不转写）
	p.asrActive = func() bool { return false }
	p.handleEvent(context.Background(), rawEvent([]map[string]any{{
		"name": "audio_message.webm", "mimetype": "audio/webm", "duration_ms": 2000,
		"size": 10, "mode": "hosted", "url_private": "https://files.slack.com/files-pri/T1/a.webm",
	}}), "env3")
	select {
	case files := <-fileCh:
		if len(files) != 1 {
			t.Fatalf("ASR 关闭时语音 clip 应按原普通文件处理: %+v", files)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("ASR 关闭时未按原路径处理语音附件")
	}
}

func TestSlackVoiceLimitsAndNilASRActive(t *testing.T) {
	client := &http.Client{Transport: roundTripFuncVoice(func(r *http.Request) (*http.Response, error) {
		return &http.Response{
			StatusCode: 200, Header: http.Header{},
			Body: io.NopCloser(strings.NewReader("x")), Request: r,
		}, nil
	})}
	p := &Plugin{lang: "zh", botToken: "xoxb-test", client: client}
	p.transcribe = func(context.Context, []byte, string) (string, error) { return "tr", nil }
	p.asrActive = nil
	if p.asrReady() {
		t.Fatal("ASRActive 为 nil 时 asrReady 必须为 false")
	}

	p.asrActive = func() bool { return true }
	var six []slackFile
	for i := 0; i < 6; i++ {
		six = append(six, slackFile{
			Name: "audio_message.webm", Mimetype: "audio/webm", DurationMS: 1000, Size: 2, Mode: "hosted",
			URLPrivate: "https://files.slack.com/files-pri/T1/a.webm",
		})
	}
	out, note := p.inboundVoice(context.Background(), six)
	if len(out) != 4 || note == "" {
		t.Fatalf("Slack 语音条数上限不符: len=%d note=%q", len(out), note)
	}

	// 端到端：ASRActive 为 nil 时带 duration_ms 的音频附件仍走原普通文件路径，不转写
	store, err := session.NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	trCh := make(chan string, 2)
	fileCh := make(chan []llm.FilePart, 2)
	c, err := imbot.New(imbot.Config{
		PluginName: "slack_bot", Sender: &voiceSenderStub{}, StateDir: t.TempDir(), Lang: "en",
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
		"type": "event_callback", "event_id": "Ev-nil-probe",
		"event": map[string]any{
			"type": "message", "channel": "D1", "channel_type": "im", "user": "U1",
			"ts": "1700000001.1", "subtype": "file_share",
			"files": []map[string]any{{
				"name": "audio_message.webm", "mimetype": "audio/webm", "duration_ms": 1500,
				"size": 1, "mode": "hosted", "url_private": "https://files.slack.com/files-pri/T1/a.webm",
			}},
		},
	})
	p.handleEvent(context.Background(), raw, "env-nil")
	select {
	case files := <-fileCh:
		if len(files) != 1 || files[0].Name != "audio_message.webm" {
			t.Fatalf("ASRActive=nil 时 Slack 语音 clip 应走原文件路径: %+v", files)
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
