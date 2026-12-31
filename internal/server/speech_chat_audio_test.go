package server

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"testing"

	"wen/internal/modelcfg"
)

func TestSpeechViewSeparatesTTSAndASRTypes(t *testing.T) {
	s, _, _ := newSpeechServer(t)
	rec, body := doJSON(t, s, http.MethodGet, "/api/speech", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/speech: %d %s", rec.Code, rec.Body.String())
	}
	ttsTypes, ok := body["tts_types"].([]any)
	if !ok || len(ttsTypes) != 2 {
		t.Fatalf("tts_types 应有两项: %v", body["tts_types"])
	}
	asrTypes, ok := body["asr_types"].([]any)
	if !ok || len(asrTypes) != 1 {
		t.Fatalf("asr_types 只应有 openai_compat: %v", body["asr_types"])
	}
}

func TestSpeechChatAudioTTSTestEndpoint(t *testing.T) {
	mp3 := []byte("chat-audio-mp3")
	var gotAuth string
	remote := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		if r.URL.Path != "/v1/chat/completions" {
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{{"message": map[string]any{
				"audio": map[string]any{"data": base64.StdEncoding.EncodeToString(mp3)},
			}}},
			"usage": map[string]any{"prompt_tokens": 5, "completion_tokens": 6, "total_tokens": 11},
		})
	}))
	defer remote.Close()

	s, _, _ := newSpeechServer(t)
	_, _ = s.models.SetSpeech("zh", modelcfg.Speech{
		TTS: modelcfg.SpeechTTS{Enabled: false, Type: "openai_compat", BaseURL: remote.URL + "/v1", APIKey: "saved-tts-key", Model: "old", Voice: "alloy"},
	})
	rec, _ := doJSON(t, s, http.MethodPost, "/api/speech/tts/test", map[string]any{
		"tts": map[string]any{"type": "openai_chat_audio", "base_url": remote.URL + "/v1", "model": "gpt-audio-1.5", "voice": "alloy"},
	})
	if rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != "audio/mpeg" || string(rec.Body.Bytes()) != string(mp3) {
		t.Fatalf("Chat Audio 试听响应异常: %d %s %q", rec.Code, rec.Header().Get("Content-Type"), rec.Body.Bytes())
	}
	if gotAuth != "Bearer saved-tts-key" {
		t.Fatalf("同地址应继承已存密钥: %q", gotAuth)
	}
}

func TestSpeechWebUI(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("未找到 node，跳过语音设置页 Web UI 测试脚本")
	}
	out, err := exec.Command(node, "--test", "speech_webui.test.cjs").CombinedOutput()
	if err != nil {
		t.Fatalf("语音设置页 Web UI 测试失败: %v\n%s", err, out)
	}
}
