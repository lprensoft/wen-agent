package llm

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestTTSRequestAndResponse(t *testing.T) {
	var gotPath, gotAuth string
	var gotBody map[string]string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotAuth = r.Header.Get("Authorization")
		_ = json.NewDecoder(r.Body).Decode(&gotBody)
		w.Header().Set("Content-Type", "audio/mpeg")
		_, _ = w.Write([]byte("mp3-bytes"))
	}))
	defer srv.Close()

	syn, err := NewSynthesizer(TTSConfig{BaseURL: srv.URL + "/v1/", APIKey: "tts-key", Model: "tts-1", Voice: "alloy"})
	if err != nil {
		t.Fatal(err)
	}
	data, usage, err := syn.Synthesize(context.Background(), "你好")
	if usage != nil {
		t.Fatalf("/audio/speech 无 token 用量回传，应返回 nil usage，得到 %+v", usage)
	}
	if err != nil || string(data) != "mp3-bytes" {
		t.Fatalf("data=%q err=%v", data, err)
	}
	if gotPath != "/v1/audio/speech" || gotAuth != "Bearer tts-key" {
		t.Fatalf("path=%q auth=%q", gotPath, gotAuth)
	}
	if gotBody["model"] != "tts-1" || gotBody["voice"] != "alloy" || gotBody["input"] != "你好" || gotBody["response_format"] != "mp3" {
		t.Fatalf("body=%v", gotBody)
	}
}

func TestTTSErrors(t *testing.T) {
	if _, err := NewSynthesizer(TTSConfig{BaseURL: "http://x", Model: "m"}); err == nil {
		t.Fatal("缺 voice 应报错")
	}
	if _, err := NewSynthesizer(TTSConfig{BaseURL: "http://x", Voice: "v"}); err == nil {
		t.Fatal("缺 model 应报错")
	}
	if _, err := NewSynthesizer(TTSConfig{Model: "m", Voice: "v"}); err == nil {
		t.Fatal("缺 base_url 应报错")
	}

	key := "sk-super-secret-tts"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Header.Get("X-Test-Mode") {
		case "large":
			_, _ = w.Write(make([]byte, ttsMaxAudioBytes+1))
		default:
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":"bad key ` + key + `"}`))
		}
	}))
	defer srv.Close()

	syn, _ := NewSynthesizer(TTSConfig{BaseURL: srv.URL, APIKey: key, Model: "m", Voice: "v", Lang: "zh"})
	if _, _, err := syn.Synthesize(context.Background(), "  "); err == nil {
		t.Fatal("空文本应报错")
	}
	if _, _, err := syn.Synthesize(context.Background(), strings.Repeat("字", speechMaxInputRunes+1)); err == nil {
		t.Fatal("超字数应报错")
	}
	_, _, err := syn.Synthesize(context.Background(), "你好")
	var ae *APIError
	if !errors.As(err, &ae) || ae.Status != 400 {
		t.Fatalf("应返回 APIError: %v", err)
	}
	if strings.Contains(err.Error(), key) || !strings.Contains(err.Error(), "***") {
		t.Fatalf("错误必须脱敏: %v", err)
	}
}

func TestASRMultipartUsageAndErrors(t *testing.T) {
	var gotName, gotModel, gotFormat, gotAuth string
	var fileBytes []byte
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		mr, err := r.MultipartReader()
		if err != nil {
			http.Error(w, "bad multipart", 400)
			return
		}
		for {
			part, err := mr.NextPart()
			if errors.Is(err, io.EOF) {
				break
			}
			if err != nil {
				t.Errorf("part: %v", err)
				return
			}
			b, _ := io.ReadAll(part)
			switch part.FormName() {
			case "file":
				gotName = part.FileName()
				fileBytes = b
			case "model":
				gotModel = string(b)
			case "response_format":
				gotFormat = string(b)
			case "language":
				t.Errorf("不应主动传 language 字段")
			}
		}
		_, _ = w.Write([]byte(`{"text":"ok"}`))
	}))
	defer srv.Close()

	tr, err := NewTranscriber(ASRConfig{BaseURL: srv.URL + "/v1/", APIKey: "asr-key", Model: "whisper-1", Lang: "en"})
	if err != nil {
		t.Fatal(err)
	}
	text, u, err := tr.Transcribe(context.Background(), []byte("oga-data"), `C:\temp\clip.oga`)
	if err != nil || text != "ok" || u != nil {
		t.Fatalf("text=%q u=%v err=%v", text, u, err)
	}
	if gotModel != "whisper-1" || gotFormat != "json" || gotAuth != "Bearer asr-key" || string(fileBytes) != "oga-data" {
		t.Fatalf("multipart 字段不符: model=%q fmt=%q auth=%q", gotModel, gotFormat, gotAuth)
	}

	_, _, err = tr.Transcribe(context.Background(), []byte("x"), "/tmp/voice.mp3")
	if err != nil || gotName != "voice.mp3" {
		t.Fatalf("name=%q err=%v", gotName, err)
	}
	if _, _, err := tr.Transcribe(context.Background(), nil, "a.oga"); err == nil {
		t.Fatal("空音频应报错")
	}
	if _, _, err := tr.Transcribe(context.Background(), make([]byte, asrMaxAudioBytes+1), "a.oga"); err == nil {
		t.Fatal("超 25MB 音频应报错")
	}

	key := "asr-secret-key"
	errSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte("invalid bearer " + key))
	}))
	defer errSrv.Close()
	trErr, _ := NewTranscriber(ASRConfig{BaseURL: errSrv.URL, APIKey: key, Model: "m", Lang: "en"})
	_, _, err = trErr.Transcribe(context.Background(), []byte("x"), "a.mp3")
	if err == nil || strings.Contains(err.Error(), key) || !strings.Contains(err.Error(), "***") {
		t.Fatalf("ASR 错误未脱敏: %v", err)
	}
}

func TestASRUsageInputOutputTokens(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"text":"早上好","usage":{"input_tokens":8,"output_tokens":2}}`))
	}))
	defer srv.Close()
	tr, _ := NewTranscriber(ASRConfig{BaseURL: srv.URL, Model: "m"})
	text, u, err := tr.Transcribe(context.Background(), []byte("x"), "a.webm")
	if err != nil || text != "早上好" || u == nil || u.PromptTokens != 8 || u.CompletionTokens != 2 || u.TotalTokens != 10 {
		t.Fatalf("u=%+v text=%q err=%v", u, text, err)
	}
}

func TestASRUsageOptional(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"text":"hi","usage":{"prompt_tokens":5,"completion_tokens":2,"total_tokens":7}}`))
	}))
	defer srv.Close()
	tr, _ := NewTranscriber(ASRConfig{BaseURL: srv.URL, Model: "m"})
	_, u, err := tr.Transcribe(context.Background(), []byte("x"), "a.ogg")
	if err != nil || u == nil || u.PromptTokens != 5 || u.CompletionTokens != 2 || u.TotalTokens != 7 {
		t.Fatalf("u=%+v err=%v", u, err)
	}
}
