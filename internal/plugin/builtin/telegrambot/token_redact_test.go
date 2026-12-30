package telegrambot

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"testing"

	"wen/internal/imbot"
	"wen/internal/llm"
)

type redactRoundTripFunc func(*http.Request) (*http.Response, error)

func (f redactRoundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

type fakeTimeoutCause struct {
	msg string
	sen error
}

func (e *fakeTimeoutCause) Error() string { return e.msg }
func (e *fakeTimeoutCause) Timeout() bool { return true }
func (e *fakeTimeoutCause) Unwrap() error { return e.sen }

type lockedLogBuf struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedLogBuf) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedLogBuf) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func TestTelegramNetworkErrorsRedactBotTokenEverywhere(t *testing.T) {
	const token = "99887766:AAH-secret-bot-token-VALUE-0123456789"
	sentinel := errors.New("network dial sentinel failure")
	transport := redactRoundTripFunc(func(r *http.Request) (*http.Response, error) {
		if strings.HasSuffix(r.URL.Path, "/getFile") {
			return &http.Response{
				StatusCode: 200, Header: http.Header{"Content-Type": []string{"application/json"}},
				Body:    io.NopCloser(strings.NewReader(`{"ok":true,"result":{"file_path":"voice/file_1.oga"}}`)),
				Request: r,
			}, nil
		}
		// 模拟传输层返回带完整 URL（含 Token）与内嵌 Token 的 *url.Error（含 timeout 属性与可 errors.Is 的哨兵）
		inner := &fakeTimeoutCause{msg: "dial tcp timeout at " + r.URL.String() + " for bot" + token, sen: sentinel}
		return nil, &url.Error{Op: r.Method, URL: r.URL.String(), Err: inner}
	})

	p := &Plugin{
		token: token, apiBase: "https://api.telegram.org", lang: "zh",
		client: &http.Client{Transport: transport},
	}

	assertClean := func(label string, err error) {
		t.Helper()
		if err == nil {
			t.Fatalf("%s 应返回错误", label)
		}
		if strings.Contains(err.Error(), token) || !strings.Contains(err.Error(), "***") {
			t.Fatalf("%s 错误未脱敏: %v", label, err)
		}
		var ue *url.Error
		if !errors.As(err, &ue) {
			t.Fatalf("%s errors.As 找不到 *url.Error: %v", label, err)
		}
		var te interface{ Timeout() bool }
		if !errors.As(err, &te) || !te.Timeout() {
			t.Fatalf("%s Timeout() 属性丢失: %v", label, err)
		}
		if !errors.Is(err, sentinel) {
			t.Fatalf("%s errors.Is 链断裂: %v", label, err)
		}
	}

	err := p.apiCall(context.Background(), p.client, "sendMessage", map[string]any{"text": "hi"}, nil)
	assertClean("apiCall", err)

	err = p.apiCallMultipart(context.Background(), p.client, "sendDocument", map[string]string{"chat_id": "42"}, "document", "a.txt", []byte("x"), nil)
	assertClean("apiCallMultipart", err)

	_, err = p.downloadFile(context.Background(), "f1", 1<<20)
	assertClean("downloadFile", err)

	// 入站语音下载失败：日志缓冲与给用户提示都不含 Token
	lb := &lockedLogBuf{}
	origWriter := log.Writer()
	log.SetOutput(lb)
	defer log.SetOutput(origWriter)
	m := &updateMessage{Voice: &voiceAttachment{FileID: "v1", FileSize: 10, MimeType: "audio/ogg"}}
	audio, note := p.inboundVoice(context.Background(), m)
	if len(audio) != 0 || note == "" {
		t.Fatalf("下载失败应返回提示且无 audio: %q", note)
	}
	if logs := lb.String(); strings.Contains(logs, token) || !strings.Contains(logs, "***") {
		t.Fatalf("入站语音下载失败日志泄露 Token: %s", logs)
	}
	if strings.Contains(note, token) {
		t.Fatalf("给用户的下载失败提示泄露 Token: %s", note)
	}

	// 出站 sendVoice / sendImage / sendFile 三条路径都不含 Token；sendVoice 的送达未知分类不丢
	svErr := (sender{p: p}).SendVoice(context.Background(), "42", "", llm.FilePart{Name: "voice.mp3", Data: []byte("mp3")})
	if svErr == nil || strings.Contains(svErr.Error(), token) || !strings.Contains(svErr.Error(), "***") {
		t.Fatalf("SendVoice 错误未脱敏: %v", svErr)
	}
	if !errors.Is(svErr, imbot.ErrMediaDeliveryUnknown) {
		t.Fatalf("SendVoice 送达未知语义被脱敏破坏: %v", svErr)
	}
	if err := (sender{p: p}).SendImage(context.Background(), "42", "", llm.ImagePart{MediaType: "image/png", Data: []byte("png")}); err == nil || strings.Contains(err.Error(), token) {
		t.Fatalf("SendImage 错误含 Token: %v", err)
	}
	if err := (sender{p: p}).SendFile(context.Background(), "42", "", llm.FilePart{Name: "a.txt", Data: []byte("x")}); err == nil || strings.Contains(err.Error(), token) {
		t.Fatalf("SendFile 错误含 Token: %v", err)
	}
}

func TestTelegramBusinessAPIErrorStillAsableAfterRedactHelper(t *testing.T) {
	const token = "123456:ABC-secret-token"
	p := &Plugin{
		token: token, apiBase: "https://api.telegram.org", lang: "zh",
		client: &http.Client{Transport: redactRoundTripFunc(func(r *http.Request) (*http.Response, error) {
			return &http.Response{
				StatusCode: 400, Header: http.Header{"Content-Type": []string{"application/json"}},
				Body:    io.NopCloser(strings.NewReader(`{"ok":false,"error_code":400,"description":"bad voice format"}`)),
				Request: r,
			}, nil
		})},
	}
	err := p.sendVoice(context.Background(), "42", "", llm.FilePart{Name: "voice.mp3", Data: []byte("mp3")})
	var ae *apiError
	if !errors.As(err, &ae) || ae.Code != 400 {
		t.Fatalf("apiError 的 errors.As 应照常工作: %v", err)
	}
	if errors.Is(err, imbot.ErrMediaDeliveryUnknown) {
		t.Fatal("平台明确业务拒绝不应标为送达未知")
	}
}
