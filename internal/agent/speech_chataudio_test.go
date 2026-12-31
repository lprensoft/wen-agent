package agent

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"wen/internal/llm"
	"wen/internal/usage"
)

func TestChatAudioSpeechRecordsRealUsage(t *testing.T) {
	remote := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" {
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{{"message": map[string]any{
				"audio": map[string]any{"data": base64.StdEncoding.EncodeToString([]byte("mp3-data"))},
			}}},
			"usage": map[string]any{"prompt_tokens": 4, "completion_tokens": 9, "total_tokens": 13},
		})
	}))
	defer remote.Close()

	ag, _ := budgetAgent(t, &mockProvider{}, budgetSettings(100, usage.OverBlockAll), 0)
	data, err := ag.SynthesizeSpeech(context.Background(), llm.TTSConfig{
		Type: llm.SpeechTypeChatAudio, BaseURL: remote.URL + "/v1", Model: "gpt-audio-1.5", Voice: "alloy",
	}, "你好")
	if err != nil || string(data) != "mp3-data" {
		t.Fatalf("合成失败: %q %v", data, err)
	}
	if st := ag.usageBudget.Load().Status(time.Now()); st.SpentTokens != 13 {
		t.Fatalf("Chat Audio 返回了实测 13 tokens，应按实入账，得到 %+v", st)
	}
}

func TestChatAudioSpeechRecordsUsageAndRejectsTruncatedOnFailure(t *testing.T) {
	for _, finish := range []string{"length", "content_filter"} {
		t.Run(finish, func(t *testing.T) {
			remote := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_ = json.NewEncoder(w).Encode(map[string]any{
					"choices": []map[string]any{{
						"finish_reason": finish,
						"message": map[string]any{"audio": map[string]any{
							"data": base64.StdEncoding.EncodeToString([]byte("partial-mp3")),
						}},
					}},
					"usage": map[string]any{"prompt_tokens": 4, "completion_tokens": 9, "total_tokens": 13},
				})
			}))
			defer remote.Close()

			ag, _ := budgetAgent(t, &mockProvider{}, budgetSettings(100, usage.OverBlockAll), 0)
			data, err := ag.SynthesizeSpeech(context.Background(), llm.TTSConfig{
				Type: llm.SpeechTypeChatAudio, BaseURL: remote.URL + "/v1", Model: "gpt-audio-1.5", Voice: "alloy",
			}, "你好")
			if err == nil || len(data) != 0 {
				t.Fatalf("%s 截断音频不得当作成功返回: data=%q err=%v", finish, data, err)
			}
			if st := ag.usageBudget.Load().Status(time.Now()); st.SpentTokens != 13 {
				t.Fatalf("失败响应已产生 13 tokens，应记入预算账本，得到 %+v", st)
			}
		})
	}
}
