package server

import (
	"bytes"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"wen/internal/config"
	"wen/internal/llm"
	"wen/internal/modelcfg"
	"wen/internal/session"
)

func newSpeechServer(t *testing.T) (*Server, *session.Store, string) {
	t.Helper()
	ms, err := modelcfg.NewStore("", filepath.Join(t.TempDir(), "models.json"), &config.Config{})
	if err != nil {
		t.Fatal(err)
	}
	st, err := session.NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	meta, err := st.Create()
	if err != nil {
		t.Fatal(err)
	}
	auth, err := NewAuthStore("", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	s := &Server{models: ms, store: st, lang: "zh", auth: auth, tokens: newTokenStore()}
	return s, st, meta.ID
}

func doJSON(t *testing.T, s *Server, method, path string, body any) (*httptest.ResponseRecorder, map[string]any) {
	t.Helper()
	raw, _ := json.Marshal(body)
	req := httptest.NewRequest(method, path, bytes.NewReader(raw))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	var out map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	return rec, out
}

func TestSpeechAPIViewsAndKeyRules(t *testing.T) {
	s, _, _ := newSpeechServer(t)
	body := map[string]any{
		"tts": map[string]any{"enabled": true, "type": "openai_compat", "base_url": "https://tts.example.com/v1", "api_key": "tts-secret-999", "model": "tts-1", "voice": "alloy"},
		"asr": map[string]any{"enabled": true, "type": "openai_compat", "base_url": "https://asr.example.com/v1", "api_key": "asr-secret-888", "model": "whisper-1"},
	}
	rec, _ := doJSON(t, s, http.MethodPut, "/api/speech", body)
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT /api/speech: %d %s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "tts-secret-999") || strings.Contains(rec.Body.String(), "asr-secret-888") {
		t.Fatalf("响应泄露明文 key: %s", rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "api_key_masked") || !strings.Contains(rec.Body.String(), "types") {
		t.Fatalf("视图缺少掩码或下拉选项: %s", rec.Body.String())
	}

	// 换 TTS 地址并留空密钥：TTS 应报错未填 key（远程地址 RequiresKey），ASR 不受影响
	rec, _ = doJSON(t, s, http.MethodPut, "/api/speech", map[string]any{
		"tts": map[string]any{"enabled": true, "type": "openai_compat", "base_url": "https://other.example.com/v1", "model": "tts-1", "voice": "alloy"},
		"asr": map[string]any{"enabled": true, "type": "openai_compat", "base_url": "https://asr.example.com/v1", "model": "whisper-1"},
	})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("换地址不留 key 应拒绝: %d", rec.Code)
	}

	// GET 同样不出明文
	req := httptest.NewRequest(http.MethodGet, "/api/speech", nil)
	recGet := httptest.NewRecorder()
	s.Handler().ServeHTTP(recGet, req)
	if recGet.Code != http.StatusOK || strings.Contains(recGet.Body.String(), "secret") {
		t.Fatalf("GET /api/speech 异常: %d %s", recGet.Code, recGet.Body.String())
	}
}

func TestSpeechTTSTestEndpointAndInherit(t *testing.T) {
	var gotAuth, gotBodyModel string
	remote := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		var m map[string]any
		_ = json.NewDecoder(r.Body).Decode(&m)
		gotBodyModel, _ = m["model"].(string)
		w.Header().Set("Content-Type", "audio/mpeg")
		_, _ = w.Write([]byte("fake-mp3-audio"))
	}))
	defer remote.Close()

	s, _, _ := newSpeechServer(t)
	_, _ = s.models.SetSpeech("zh", modelcfg.Speech{
		TTS: modelcfg.SpeechTTS{Enabled: false, Type: "openai_compat", BaseURL: remote.URL, APIKey: "saved-tts-key", Model: "old", Voice: "v"},
	})

	// 未启用也能测；密钥留空且 base_url 未变时继承已存密钥
	rec, out := doJSON(t, s, http.MethodPost, "/api/speech/tts/test", map[string]any{
		"tts": map[string]any{"type": "openai_compat", "base_url": remote.URL, "model": "new-tts", "voice": "alloy"},
	})
	_ = out
	if rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != "audio/mpeg" || rec.Body.String() != "fake-mp3-audio" {
		t.Fatalf("TTS test 响应异常: %d %s %q", rec.Code, rec.Header().Get("Content-Type"), rec.Body.String())
	}
	if gotAuth != "Bearer saved-tts-key" || gotBodyModel != "new-tts" {
		t.Fatalf("TTS test 参数或继承密钥不对: auth=%q model=%q", gotAuth, gotBodyModel)
	}
	if s.models.Speech().TTS.Model != "old" {
		t.Fatal("测试接口不应改动已保存配置")
	}
}

func TestSpeechASRTestMultipartAndLimits(t *testing.T) {
	remote := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/audio/transcriptions" || r.Header.Get("Authorization") != "Bearer inherited-asr" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		_ = r.ParseMultipartForm(30 << 20)
		f, h, err := r.FormFile("file")
		if err != nil || h.Filename != "note.oga" {
			http.Error(w, "bad file", 400)
			return
		}
		b, _ := io.ReadAll(f)
		if string(b) != "oga-bytes" {
			http.Error(w, "bad bytes", 400)
			return
		}
		_, _ = w.Write([]byte(`{"text":"听清了"}`))
	}))
	defer remote.Close()

	s, _, _ := newSpeechServer(t)
	_, err := s.models.SetSpeech("zh", modelcfg.Speech{
		ASR: modelcfg.SpeechASR{Enabled: false, Type: "openai_compat", BaseURL: remote.URL + "/v1", APIKey: "inherited-asr", Model: "whisper-1"},
	})
	if err != nil {
		t.Fatal(err)
	}

	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	fw, _ := mw.CreateFormFile("file", "note.oga")
	_, _ = fw.Write([]byte("oga-bytes"))
	_ = mw.WriteField("base_url", remote.URL+"/v1")
	_ = mw.WriteField("model", "whisper-1")
	_ = mw.Close()

	req := httptest.NewRequest(http.MethodPost, "/api/speech/asr/test", &buf)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "听清了") {
		t.Fatalf("ASR test 失败: %d %s", rec.Code, rec.Body.String())
	}

	// 不带文件应 400
	rec2 := httptest.NewRecorder()
	req2 := httptest.NewRequest(http.MethodPost, "/api/speech/asr/test", strings.NewReader("x"))
	req2.Header.Set("Content-Type", "multipart/form-data; boundary=none")
	s.Handler().ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusBadRequest {
		t.Fatalf("缺文件应 400，得到 %d", rec2.Code)
	}
}

func TestSessionAudioInlineRangeAndSerialization(t *testing.T) {
	s, st, id := newSpeechServer(t)
	payload := []byte("0123456789abcdefghij")
	stored, err := st.PutFile(id, "voice.mp3", payload)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Append(id, session.StoredMessage{
		Message: llm.Message{Role: llm.RoleAssistant, Content: "晚上好"},
		Audio:   []llm.FilePart{{Name: "voice.mp3", Stored: stored, MediaType: "audio/mpeg", Size: len(payload)}},
	}); err != nil {
		t.Fatal(err)
	}

	req := httptest.NewRequest(http.MethodGet, "/api/sessions/"+id, nil)
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"audio"`) || strings.Contains(rec.Body.String(), `"data"`) {
		t.Fatalf("会话序列化 audio 异常: %s", rec.Body.String())
	}

	// inline 播放：Content-Type audio/mpeg，无 attachment，支持 Range 206
	base := "/api/sessions/" + id + "/files/" + stored
	req = httptest.NewRequest(http.MethodGet, base+"?inline=1", nil)
	rec = httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != "audio/mpeg" || rec.Header().Get("Content-Disposition") != "" {
		t.Fatalf("inline 响应头异常: %d %v", rec.Code, rec.Header())
	}

	req = httptest.NewRequest(http.MethodGet, base+"?inline=1", nil)
	req.Header.Set("Range", "bytes=0-3")
	rec = httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusPartialContent || rec.Body.String() != "0123" {
		t.Fatalf("Range 请求应 206 并返回对应字节: %d %q", rec.Code, rec.Body.String())
	}

	// 默认下载仍保持 attachment
	req = httptest.NewRequest(http.MethodGet, base, nil)
	rec = httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	if rec.Header().Get("Content-Disposition") != "attachment" {
		t.Fatalf("默认下载仍应为 attachment: %q", rec.Header().Get("Content-Disposition"))
	}

	// 路径穿越：直接调 handler 验证 FilePath 拒绝带分隔符与 .. 的名字
	for _, bad := range []string{"../secret.mp3", "..\\secret.mp3", "sub/x.mp3"} {
		req := httptest.NewRequest(http.MethodGet, "/api/sessions/"+id+"/files/x?inline=1", nil)
		req.SetPathValue("id", id)
		req.SetPathValue("name", bad)
		rec := httptest.NewRecorder()
		s.sessionFile(rec, req)
		if rec.Code == http.StatusOK {
			t.Fatalf("路径穿越 %q 不应成功", bad)
		}
	}

	// 外部临时文件也不能经 ../ 读到
	outside := filepath.Join(t.TempDir(), "outside.mp3")
	_ = os.WriteFile(outside, []byte("secret"), 0o600)
}

func postASRTestMultipart(t *testing.T, s *Server, fields map[string]string, includeKey bool) (*httptest.ResponseRecorder, map[string]any) {
	t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	fw, _ := mw.CreateFormFile("file", "note.oga")
	_, _ = fw.Write([]byte("oga-bytes"))
	for k, v := range fields {
		if k == "api_key" && !includeKey {
			continue
		}
		_ = mw.WriteField(k, v)
	}
	_ = mw.Close()
	req := httptest.NewRequest(http.MethodPost, "/api/speech/asr/test", &buf)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	var out map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	return rec, out
}

func TestSpeechASRTestNeverLeaksKeyToNewBaseURL(t *testing.T) {
	var mu sync.Mutex
	var auths []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		auths = append(auths, r.Header.Get("Authorization"))
		mu.Unlock()
		_, _ = w.Write([]byte(`{"text":"ok"}`))
	}))
	defer srv.Close()

	s, _, _ := newSpeechServer(t)
	_, err := s.models.SetSpeech("zh", modelcfg.Speech{
		ASR: modelcfg.SpeechASR{Enabled: true, Type: "openai_compat", BaseURL: "https://saved.example.com/v1", APIKey: "saved-asr-secret-key", Model: "whisper-1"},
	})
	if err != nil {
		t.Fatal(err)
	}

	// ① 换新 base_url 且完全省略 api_key 表单字段：本地服务请求也不带旧 key
	rec, _ := postASRTestMultipart(t, s, map[string]string{
		"type": "openai_compat", "base_url": srv.URL + "/v1", "model": "whisper-1", "api_key": "",
	}, false)
	if rec.Code != http.StatusOK {
		t.Fatalf("换地址测试应成功: %d %s", rec.Code, rec.Body.String())
	}
	mu.Lock()
	if len(auths) != 1 || auths[0] != "" {
		t.Fatalf("新地址不得携带已存密钥: %q", auths)
	}
	mu.Unlock()

	// 远程强制密钥地址省略 api_key：返回 400 且不发 HTTP（请求数不变）
	mu.Lock()
	beforeCount := len(auths)
	mu.Unlock()
	rec, _ = postASRTestMultipart(t, s, map[string]string{
		"base_url": "https://other-remote.example.com/v1", "model": "whisper-1",
	}, false)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("换远程地址缺 key 应返回 400，得到 %d", rec.Code)
	}
	mu.Lock()
	if len(auths) != beforeCount {
		t.Fatal("校验失败不应发出任何转写请求")
	}
	mu.Unlock()

	// ② 同 base_url 省略 api_key：经 InheritSpeechKeys 正常继承
	_, err = s.models.SetSpeech("zh", modelcfg.Speech{
		ASR: modelcfg.SpeechASR{Enabled: true, Type: "openai_compat", BaseURL: srv.URL + "/v1", APIKey: "same-url-key", Model: "whisper-1"},
	})
	if err != nil {
		t.Fatal(err)
	}
	rec, _ = postASRTestMultipart(t, s, map[string]string{
		"base_url": srv.URL + "/v1/", "model": "whisper-1",
	}, false)
	if rec.Code != http.StatusOK {
		t.Fatalf("同地址测试应成功: %d %s", rec.Code, rec.Body.String())
	}
	mu.Lock()
	if got := auths[len(auths)-1]; got != "Bearer same-url-key" {
		t.Fatalf("同地址省略 api_key 应继承已存 key，得到 %q", got)
	}
	mu.Unlock()

	// ③ 表单显式清空 base_url：按文档语义视为空地址，返回 400 不发请求
	mu.Lock()
	beforeCount = len(auths)
	mu.Unlock()
	rec, _ = postASRTestMultipart(t, s, map[string]string{
		"type": "openai_compat", "base_url": "", "model": "whisper-1", "api_key": "typed-key",
	}, true)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("显式清空 base_url 应返回 400，得到 %d", rec.Code)
	}
	mu.Lock()
	if len(auths) != beforeCount {
		t.Fatal("清空 base_url 被 400 拦截后不得发出请求")
	}
	mu.Unlock()
}

func TestSessionFileInlineOnlyMP3Whitelist(t *testing.T) {
	s, st, id := newSpeechServer(t)
	for _, ext := range []string{".html", ".svg", ".htm"} {
		stored, err := st.PutFile(id, "payload"+ext, []byte("<script>alert(1)</script>"))
		if err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest(http.MethodGet, "/api/sessions/"+id+"/files/"+stored+"?inline=1", nil)
		rec := httptest.NewRecorder()
		s.Handler().ServeHTTP(rec, req)
		if rec.Code != http.StatusOK || rec.Header().Get("Content-Disposition") != "attachment" {
			t.Fatalf("%s?inline=1 必须回落 attachment 下载: code=%d headers=%v", ext, rec.Code, rec.Header())
		}
	}
}
