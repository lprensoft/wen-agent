package telegrambot

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"wen/internal/imbot"
	"wen/internal/llm"
	"wen/internal/plugin"
	"wen/internal/session"
)

func TestSendVoiceMultipartAndErrors(t *testing.T) {
	type voiceReq struct {
		chatID, replyJSON, filename, method string
		data                                []byte
	}
	var last voiceReq
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "/sendVoice") {
			http.NotFound(w, r)
			return
		}
		if err := r.ParseMultipartForm(25 << 20); err != nil {
			http.Error(w, err.Error(), 400)
			return
		}
		f, hdr, err := r.FormFile("voice")
		if err != nil {
			http.Error(w, err.Error(), 400)
			return
		}
		b, _ := io.ReadAll(f)
		last = voiceReq{
			chatID: r.FormValue("chat_id"), replyJSON: r.FormValue("reply_parameters"),
			filename: hdr.Filename, data: b, method: "sendVoice",
		}
		writeOK(w, map[string]any{"message_id": 1})
	}))
	defer srv.Close()

	p := &Plugin{token: testToken, apiBase: srv.URL, client: srv.Client(), lang: "zh"}
	err := (sender{p: p}).SendVoice(context.Background(), "42", "77", llm.FilePart{
		Name: "voice.ogg", MediaType: "audio/mpeg", Data: []byte("mp3-data"),
	})
	if err != nil {
		t.Fatalf("SendVoice: %v", err)
	}
	if last.chatID != "42" || last.filename != "voice.mp3" || string(last.data) != "mp3-data" {
		t.Fatalf("multipart 字段不符: %+v", last)
	}
	var rp struct {
		MessageID int64 `json:"message_id"`
	}
	if err := json.Unmarshal([]byte(last.replyJSON), &rp); err != nil || rp.MessageID != 77 {
		t.Fatalf("reply_parameters 不符: %q", last.replyJSON)
	}

	// 超 20 MB 拒绝且不发请求
	if err := p.sendVoice(context.Background(), "42", "", llm.FilePart{Data: make([]byte, imbot.MaxFileBytes+1)}); err == nil {
		t.Fatal("超大语音应拒绝")
	}

	// Telegram 业务错误（400）不当成送达未知
	bizSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(400)
		fmt.Fprint(w, `{"ok":false,"error_code":400,"description":"bad request"}`)
	}))
	defer bizSrv.Close()
	pb := &Plugin{token: testToken, apiBase: bizSrv.URL, client: bizSrv.Client(), lang: "zh"}
	if err := pb.sendVoice(context.Background(), "42", "", llm.FilePart{Data: []byte("a")}); err == nil || errors.Is(err, imbot.ErrMediaDeliveryUnknown) {
		t.Fatalf("平台业务拒绝不应标为送达未知: %v", err)
	}

	// 断连类错误：送达状态未知
	deadSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	deadURL := deadSrv.URL
	deadSrv.Close()
	pd := &Plugin{token: testToken, apiBase: deadURL, client: &http.Client{Timeout: 2 * time.Second}, lang: "zh"}
	if err := pd.sendVoice(context.Background(), "42", "", llm.FilePart{Data: []byte("a")}); !errors.Is(err, imbot.ErrMediaDeliveryUnknown) {
		t.Fatalf("连接失败应标 ErrMediaDeliveryUnknown: %v", err)
	}
}

func TestTelegramVoiceInboundASRAndFallback(t *testing.T) {
	var voiceDownloads atomic.Int32
	mux := http.NewServeMux()
	mux.HandleFunc("POST /bot"+testToken+"/getFile", func(w http.ResponseWriter, r *http.Request) {
		writeOK(w, map[string]any{"file_path": "voice/file_9.oga"})
	})
	mux.HandleFunc("GET /file/bot"+testToken+"/voice/file_9.oga", func(w http.ResponseWriter, r *http.Request) {
		voiceDownloads.Add(1)
		_, _ = w.Write([]byte("oga-bytes"))
	})
	sentTexts := make(chan string, 16)
	mux.HandleFunc("POST /bot"+testToken+"/sendMessage", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Text string `json:"text"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		sentTexts <- body.Text
		writeOK(w, map[string]any{"message_id": 1})
	})
	mux.HandleFunc("POST /bot"+testToken+"/getUpdates", func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(20 * time.Millisecond)
		writeOK(w, []update{})
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)

	store, err := session.NewStore(filepath.Join(t.TempDir(), "sessions"))
	if err != nil {
		t.Fatal(err)
	}
	inputCh := make(chan string, 8)
	mediaCh := make(chan []llm.FilePart, 8)
	ictx := plugin.InitContext{
		Lang:     "zh",
		StateDir: t.TempDir(),
		TranscribeAudio: func(_ context.Context, data []byte, name string) (string, error) {
			if string(data) != "oga-bytes" || !strings.HasSuffix(name, ".oga") {
				return "", fmt.Errorf("unexpected audio %q %q", data, name)
			}
			return "喂，听得到吗", nil
		},
		ASRActive: func() bool { return true },
		RunTurn: func(_ context.Context, _, text string) (string, error) {
			inputCh <- text
			return "好", nil
		},
		RunTurnMedia: func(_ context.Context, _, text string, _ []llm.ImagePart, files []llm.FilePart) (string, error) {
			inputCh <- text
			mediaCh <- files
			return "好", nil
		},
		NewSession: func() (string, error) { m, err := store.Create(); return m.ID, err },
		Sessions:   store,
	}
	p := New()
	if err := p.Init(ictx, map[string]any{"bot_token": testToken, "api_base": srv.URL, "whitelist": "42", "merge_window_sec": 0}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(p.Stop)

	// 1. 语音消息（带 caption）：走 ASR 下载，扩展名取 file_path 的 .oga
	var voiceMsg updateMessage
	if err := json.Unmarshal([]byte(`{"message_id":10,"voice":{"file_id":"v1","file_size":100,"mime_type":"audio/ogg","duration":3},"caption":"顺便说"}`), &voiceMsg); err != nil {
		t.Fatal(err)
	}
	voiceMsg.Chat.ID, voiceMsg.Chat.Type = 42, "private"
	p.dispatch(context.Background(), update{UpdateID: 101, Message: &voiceMsg})
	select {
	case got := <-inputCh:
		if got != "顺便说\n【语音】喂，听得到吗" {
			t.Fatalf("语音入站转写拼接不符: %q", got)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("等待语音转写轮次超时")
	}

	// 2. 普通 mp3 document：即使 ASR 开着也仍走普通文件路径（RunTurnMedia），不转写
	docMsg := &updateMessage{MessageID: 11}
	docMsg.Chat.ID, docMsg.Chat.Type = 42, "private"
	docMsg.Document = &struct {
		FileID   string `json:"file_id"`
		FileName string `json:"file_name"`
		MimeType string `json:"mime_type"`
		FileSize int64  `json:"file_size"`
	}{FileID: "d1", FileName: "song.mp3", MimeType: "audio/mpeg", FileSize: 9}
	p.dispatch(context.Background(), update{UpdateID: 103, Message: docMsg})
	select {
	case files := <-mediaCh:
		if len(files) != 1 || files[0].FileName() != "song.mp3" || files[0].MediaType != "audio/mpeg" {
			t.Fatalf("document 音频应保持原文件路径: %+v", files)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("document 音频未走 RunTurnMedia")
	}
	if extra := <-inputCh; strings.Contains(extra, "【语音】") {
		t.Fatalf("document 音频不应被转写进正文: %q", extra)
	}

	// 3. 关闭 ASR（ASRActive=false）：不下载语音、保持原有「暂不支持」提示。
	// 前两轮的助手回复可能还在发送途中，按序忽略非兜底文案直到读到它。
	beforeDownloads := voiceDownloads.Load()
	p.mu.Lock()
	p.asrActive = func() bool { return false }
	p.mu.Unlock()
	pureVoice := &updateMessage{MessageID: 12}
	pureVoice.Chat.ID, pureVoice.Chat.Type = 42, "private"
	pureVoice.Voice = &voiceAttachment{FileID: "v2", FileSize: 100, MimeType: "audio/ogg", Duration: 2}
	p.dispatch(context.Background(), update{UpdateID: 102, Message: pureVoice})
	deadline := time.After(3 * time.Second)
	foundFallback := false
	for !foundFallback {
		select {
		case txt := <-sentTexts:
			if txt == "暂不支持该消息类型，请发文字。" {
				foundFallback = true
			}
		case <-deadline:
			t.Fatal("ASR 关闭时未收到原样的「暂不支持该消息类型，请发文字。」兜底提示")
		}
	}
	if got := voiceDownloads.Load(); got != beforeDownloads {
		t.Fatalf("ASR 关闭时不应下载语音: %d -> %d", beforeDownloads, got)
	}

	// 4. P2-3：ASRActive 探针为 nil 也视为未启用：不下载语音，走原兜底提示
	p.mu.Lock()
	p.asrActive = nil
	p.mu.Unlock()
	if p.asrReady() {
		t.Fatal("ASRActive 为 nil 时 asrReady 必须为 false")
	}
	nilProbeVoice := &updateMessage{MessageID: 13}
	nilProbeVoice.Chat.ID, nilProbeVoice.Chat.Type = 42, "private"
	nilProbeVoice.Voice = &voiceAttachment{FileID: "v3", FileSize: 100, MimeType: "audio/ogg"}
	p.dispatch(context.Background(), update{UpdateID: 105, Message: nilProbeVoice})
	deadline2 := time.After(3 * time.Second)
	gotFallbackNil := false
	for !gotFallbackNil {
		select {
		case txt := <-sentTexts:
			if txt == "暂不支持该消息类型，请发文字。" {
				gotFallbackNil = true
			}
		case <-deadline2:
			t.Fatal("ASRActive=nil 时未收到原兜底提示")
		}
	}
	if got := voiceDownloads.Load(); got != beforeDownloads {
		t.Fatalf("ASRActive=nil 时不应下载语音: %d -> %d", beforeDownloads, got)
	}
}

// 追加在现有测试文件末尾，借用前面 TestTelegramVoiceInboundASRAndFallback 的独立用例单独验证 asrReady。
func TestTelegramASRActiveNilProbeIsFalse(t *testing.T) {
	p := &Plugin{transcribe: func(context.Context, []byte, string) (string, error) { return "x", nil }, asrActive: nil}
	if p.asrReady() {
		t.Fatal("ASRActive 探针为 nil 时 asrReady 必须为 false")
	}
}
