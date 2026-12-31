package llm

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"unicode"
	"unicode/utf8"
)

func TestChatAudioSynthesizeRequestResponseAndUsage(t *testing.T) {
	mp3 := []byte("ID3-fake-mp3-audio-bytes")
	for _, tc := range []struct {
		lang string
		zh   bool
	}{{"zh", true}, {"en", false}} {
		t.Run(tc.lang, func(t *testing.T) {
			var gotPath, gotAuth string
			var body map[string]any
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				gotPath = r.URL.Path
				gotAuth = r.Header.Get("Authorization")
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
					t.Errorf("decode request: %v", err)
				}
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(map[string]any{
					"choices": []map[string]any{{"message": map[string]any{
						"audio": map[string]any{"data": base64.StdEncoding.EncodeToString(mp3), "transcript": "你好"},
					}}},
					"usage": map[string]any{
						"prompt_tokens": 20, "completion_tokens": 50, "total_tokens": 70,
						"prompt_tokens_details": map[string]int{"cached_tokens": 8},
					},
				})
			}))
			defer srv.Close()

			syn, err := NewSynthesizer(TTSConfig{
				Type: SpeechTypeChatAudio, BaseURL: srv.URL + "/v1/", APIKey: "chat-audio-key",
				Model: "gpt-audio-1.5", Voice: "marin", Lang: tc.lang,
			})
			if err != nil {
				t.Fatal(err)
			}
			data, u, err := syn.Synthesize(context.Background(), "  你好，今晚见。  ")
			if err != nil || string(data) != string(mp3) {
				t.Fatalf("data=%q err=%v", data, err)
			}
			if gotPath != "/v1/chat/completions" || gotAuth != "Bearer chat-audio-key" {
				t.Fatalf("path=%q auth=%q", gotPath, gotAuth)
			}
			if body["model"] != "gpt-audio-1.5" || body["stream"] != false || body["store"] != false {
				t.Fatalf("model/stream/store 不对: %v", body)
			}
			mods, _ := body["modalities"].([]any)
			if len(mods) != 2 || mods[0] != "text" || mods[1] != "audio" {
				t.Fatalf("modalities 不对: %v", body["modalities"])
			}
			audioObj, _ := body["audio"].(map[string]any)
			if audioObj["voice"] != "marin" || audioObj["format"] != "mp3" {
				t.Fatalf("audio 参数不对: %v", audioObj)
			}
			msgs, _ := body["messages"].([]any)
			if len(msgs) != 2 {
				t.Fatalf("messages 应有 system+user 两条: %v", msgs)
			}
			sys, _ := msgs[0].(map[string]any)
			usr, _ := msgs[1].(map[string]any)
			sysText, _ := sys["content"].(string)
			if sys["role"] != "system" || strings.TrimSpace(sysText) == "" || usr["role"] != "user" || usr["content"] != "你好，今晚见。" {
				t.Fatalf("messages 内容不对: %+v %+v", sys, usr)
			}
			hasHan := false
			for _, r := range sysText {
				if unicode.Is(unicode.Han, r) {
					hasHan = true
					break
				}
			}
			if tc.zh && !hasHan {
				t.Fatal("中文进程的朗读指令应为中文")
			}
			if !tc.zh && hasHan {
				t.Fatalf("英文进程的朗读指令不得含汉字: %s", sysText)
			}
			if u == nil || u.PromptTokens != 20 || u.CompletionTokens != 50 || u.TotalTokens != 70 || u.CachedTokens != 8 {
				t.Fatalf("usage 解析不对: %+v", u)
			}
		})
	}
}

func TestChatAudioErrorsAndRedaction(t *testing.T) {
	if _, err := NewSynthesizer(TTSConfig{Type: "bogus", BaseURL: "http://x", Model: "m", Voice: "v"}); err == nil {
		t.Fatal("未知 TTS 类型应拒绝")
	}
	// 默认 type 为空仍走 openai_compat，不破坏已有直接构造 TTSConfig 的调用。
	legacy, err := NewSynthesizer(TTSConfig{BaseURL: "http://x", Model: "m", Voice: "v"})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := legacy.(*httpSynthesizer); !ok {
		t.Fatalf("空 Type 应为 httpSynthesizer，得到 %T", legacy)
	}

	const key = "sk-secret-chat-audio-999"
	modes := map[string]func(http.ResponseWriter){
		"http_401": func(w http.ResponseWriter) {
			w.WriteHeader(401)
			_, _ = w.Write([]byte(`{"error":{"message":"bad ` + key + `"}}`))
		},
		"err_in_200": func(w http.ResponseWriter) { _, _ = w.Write([]byte(`{"error":{"message":"invalid ` + key + `"}}`)) },
		"no_audio": func(w http.ResponseWriter) {
			_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"只回了文字"}}]}`))
		},
		"bad_b64": func(w http.ResponseWriter) {
			_, _ = w.Write([]byte(`{"choices":[{"message":{"audio":{"data":"!!!not-base64"}}}]}`))
		},
		"empty_b64": func(w http.ResponseWriter) { _, _ = w.Write([]byte(`{"choices":[{"message":{"audio":{"data":""}}}]}`)) },
		"bad_json":  func(w http.ResponseWriter) { _, _ = w.Write([]byte(`{broken`)) },
	}
	for name, handler := range modes {
		t.Run(name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { handler(w) }))
			defer srv.Close()
			syn, err := NewSynthesizer(TTSConfig{
				Type: SpeechTypeChatAudio, BaseURL: srv.URL, APIKey: key, Model: "gpt-audio-1.5", Voice: "alloy", Lang: "zh",
			})
			if err != nil {
				t.Fatal(err)
			}
			data, u, err := syn.Synthesize(context.Background(), "你好")
			if err == nil || len(data) != 0 || u != nil {
				t.Fatalf("期望失败，得到 data=%q u=%+v err=%v", data, u, err)
			}
			if strings.Contains(err.Error(), key) {
				t.Fatalf("错误泄露 API Key: %v", err)
			}
			if name == "http_401" {
				var ae *APIError
				if !errors.As(err, &ae) || ae.Status != 401 {
					t.Fatalf("401 应返回 APIError(401): %v", err)
				}
			}
		})
	}

	syn, _ := NewSynthesizer(TTSConfig{Type: SpeechTypeChatAudio, BaseURL: "http://127.0.0.1:1", Model: "m", Voice: "v"})
	if _, _, err := syn.Synthesize(context.Background(), " "); err == nil {
		t.Fatal("空文本应在发请求前报错")
	}
}

func TestChatAudioFinishReasonAndFailureUsage(t *testing.T) {
	partialB64 := base64.StdEncoding.EncodeToString([]byte("partial-mp3"))
	usageObj := map[string]any{"prompt_tokens": 4, "completion_tokens": 9, "total_tokens": 13}
	cases := []struct {
		name      string
		finish    string
		audioData *string
		withUsage bool
		wantErr   bool
	}{
		{"stop_full", "stop", strPtrForTest(partialB64), true, false},
		{"empty_finish_compat", "", strPtrForTest(partialB64), true, false},
		{"length_partial_audio", "length", strPtrForTest(partialB64), true, true},
		{"content_filter_partial_audio", "content_filter", strPtrForTest(partialB64), true, true},
		{"other_non_stop", "tool_calls", strPtrForTest(partialB64), true, true},
		{"missing_audio_with_usage", "stop", nil, true, true},
		{"empty_audio_with_usage", "stop", strPtrForTest(""), true, true},
		{"bad_b64_with_usage", "stop", strPtrForTest("!!!bad-b64"), true, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			choiceMsg := map[string]any{"content": "文字"}
			if tc.audioData != nil {
				choiceMsg["audio"] = map[string]any{"data": *tc.audioData}
			}
			respBody := map[string]any{"choices": []map[string]any{{"finish_reason": tc.finish, "message": choiceMsg}}}
			if tc.withUsage {
				respBody["usage"] = usageObj
			}
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_ = json.NewEncoder(w).Encode(respBody)
			}))
			defer srv.Close()
			syn, err := NewSynthesizer(TTSConfig{Type: SpeechTypeChatAudio, BaseURL: srv.URL, Model: "gpt-audio-1.5", Voice: "alloy", Lang: "zh"})
			if err != nil {
				t.Fatal(err)
			}
			data, u, err := syn.Synthesize(context.Background(), "你好")
			if tc.wantErr {
				if err == nil || len(data) != 0 {
					t.Fatalf("应失败且不返回音频，得到 data=%q err=%v", data, err)
				}
				if tc.finish == "length" || tc.finish == "content_filter" {
					if !strings.Contains(err.Error(), tc.finish) {
						t.Fatalf("错误应指明 finish_reason=%s: %v", tc.finish, err)
					}
				}
			} else if err != nil || string(data) != "partial-mp3" {
				t.Fatalf("正常完成应成功: data=%q err=%v", data, err)
			}
			if tc.withUsage {
				if u == nil || u.PromptTokens != 4 || u.CompletionTokens != 9 || u.TotalTokens != 13 {
					t.Fatalf("无论成功失败都应返回实测 13 tokens 用量，得到 %+v (err=%v)", u, err)
				}
			} else if u != nil {
				t.Fatalf("未返回 usage 时应为 nil，得到 %+v", u)
			}
		})
	}
}

func strPtrForTest(s string) *string { return &s }

func TestChatAudioUsageSurvivesWrongTypesAndHTTP502(t *testing.T) {
	usage13 := `"usage":{"prompt_tokens":4,"completion_tokens":9,"total_tokens":13}`
	const key = "sk-secret-edge-key-777"
	cases := []struct {
		name     string
		status   int
		body     string
		wantOK   bool
		wantUse  bool
		wantText string
	}{
		{"audio_field_is_number", 200, `{"choices":[{"finish_reason":"stop","message":{"audio":123}}],` + usage13 + `}`, false, true, ""},
		{"audio_field_is_string", 200, `{"choices":[{"finish_reason":"stop","message":{"audio":"bad"}}],` + usage13 + `}`, false, true, ""},
		{"finish_reason_wrong_type", 200, `{"choices":[{"finish_reason":7,"message":{"audio":{"data":"eA=="}}}],` + usage13 + `}`, false, true, ""},
		{"http_502_json_usage", 502, "", false, true, ""},
		{"http_502_plain_no_usage", 502, `bad gateway`, false, false, ""},
	}
	// 含密钥的错误体用结构化 map 生成，避免手写 JSON 转义："
	cases[3].body = string(mustMarshalForTest(t, map[string]any{
		"error": map[string]any{"message": "gateway down " + key},
		"usage": map[string]any{"prompt_tokens": 4, "completion_tokens": 9, "total_tokens": 13},
	}))

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			}))
			defer srv.Close()
			syn, err := NewSynthesizer(TTSConfig{Type: SpeechTypeChatAudio, BaseURL: srv.URL, APIKey: key, Model: "gpt-audio-1.5", Voice: "alloy", Lang: "zh"})
			if err != nil {
				t.Fatal(err)
			}
			data, u, err := syn.Synthesize(context.Background(), "你好")
			if tc.wantOK {
				if err != nil || len(data) == 0 {
					t.Fatalf("期望成功: data=%q err=%v", data, err)
				}
			} else if err == nil || len(data) != 0 {
				t.Fatalf("期望失败: data=%q err=%v", data, err)
			}
			if err != nil && strings.Contains(err.Error(), key) {
				t.Fatalf("错误信息泄露密钥: %v", err)
			}
			if tc.wantUse {
				if u == nil || u.PromptTokens != 4 || u.CompletionTokens != 9 || u.TotalTokens != 13 {
					t.Fatalf("应保留实测 13 tokens 用量，得到 %+v (err=%v)", u, err)
				}
			} else if u != nil {
				t.Fatalf("无 usage 时应为 nil，得到 %+v", u)
			}
			if tc.status == 502 {
				var ae *APIError
				if !errors.As(err, &ae) || ae.Status != 502 {
					t.Fatalf("非 2xx 应返回 APIError(502): %v", err)
				}
			}
		})
	}
}

func TestChatAudioFinishReasonNeverEchoesUnknownOrSecret(t *testing.T) {
	const key = "sk-finish-echo-secret-999"
	for _, fr := range []string{key, "length-" + key, strings.Repeat("x", 10000)} {
		t.Run("case", func(t *testing.T) {
			body, _ := json.Marshal(map[string]any{
				"choices": []map[string]any{{
					"finish_reason": fr,
					"message":       map[string]any{"audio": map[string]any{"data": base64.StdEncoding.EncodeToString([]byte("partial"))}},
				}},
				"usage": map[string]any{"prompt_tokens": 4, "completion_tokens": 9, "total_tokens": 13},
			})
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_, _ = w.Write(body)
			}))
			defer srv.Close()
			syn, _ := NewSynthesizer(TTSConfig{Type: SpeechTypeChatAudio, BaseURL: srv.URL, APIKey: key, Model: "gpt-audio-1.5", Voice: "alloy", Lang: "zh"})
			_, u, err := syn.Synthesize(context.Background(), "你好")
			if err == nil || strings.Contains(err.Error(), key) || !strings.Contains(err.Error(), "unknown") {
				t.Fatalf("未知 finish_reason 必须只显示 unknown 且不泄露密钥: err=%v", err)
			}
			if len(err.Error()) > 256 {
				t.Fatalf("错误长度应受控: %d", len(err.Error()))
			}
			if u == nil || u.TotalTokens != 13 {
				t.Fatalf("失败用量仍应返回: %+v", u)
			}
		})
	}
}

func mustMarshalForTest(t *testing.T, v any) []byte {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestSpeechAPIErrorRedactsBeforeTruncating(t *testing.T) {
	const key = "sk-cross-boundary-secret-key-0123456789"
	placements := []struct {
		name  string
		body  string
		noKey bool
	}{
		{"inside", strings.Repeat("a", 3000) + key + " tail", true},
		{"last_1_byte_past", strings.Repeat("a", 4096-len(key)+1) + key, true},
		{"last_4_bytes_past", strings.Repeat("a", 4096-len(key)+4) + key, true},
	}
	for _, p := range placements {
		t.Run("chat_audio_"+p.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(502)
				_, _ = w.Write([]byte(p.body))
			}))
			defer srv.Close()
			syn, err := NewSynthesizer(TTSConfig{Type: SpeechTypeChatAudio, BaseURL: srv.URL, APIKey: key, Model: "m", Voice: "v"})
			if err != nil {
				t.Fatal(err)
			}
			_, _, err = syn.Synthesize(context.Background(), "hi")
			assertNoKeyLeak(t, err, key)
		})

		t.Run("shared_helper_"+p.name, func(t *testing.T) {
			resp := &http.Response{StatusCode: 502, Body: io.NopCloser(strings.NewReader(p.body))}
			err := readSpeechAPIError(resp, key)
			assertNoKeyLeak(t, err, key)
		})
	}

	// 多字节汉字截断边界不应留下半个 UTF-8 字符。
	longHan := strings.Repeat("汉", 2000)
	resp := &http.Response{StatusCode: 400, Body: io.NopCloser(strings.NewReader(longHan))}
	err := readSpeechAPIError(resp, key)
	var ae *APIError
	if !errors.As(err, &ae) || len(ae.Body) == 0 || len(ae.Body) > speechErrBodyBytes || !utf8.ValidString(ae.Body) {
		t.Fatalf("截断后应是非空、<=4096 且合法 UTF-8 的字符串: len=%d valid=%v", len(ae.Body), utf8.ValidString(ae.Body))
	}
}

func assertNoKeyLeak(t *testing.T, err error, key string) {
	t.Helper()
	if err == nil {
		t.Fatal("应返回错误")
	}
	if strings.Contains(err.Error(), key[:len(key)-1]) || strings.Contains(err.Error(), key) {
		t.Fatalf("错误泄露了密钥或其前缀: %v", err)
	}
	if !strings.Contains(err.Error(), "***") {
		t.Fatalf("完整密钥位置应显示为 ***: %v", err)
	}
	var ae *APIError
	if errors.As(err, &ae) && len(ae.Body) > speechErrBodyBytes {
		t.Fatalf("错误展示长度超过 %d: %d", speechErrBodyBytes, len(ae.Body))
	}
}
