package modelcfg

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"wen/internal/config"
)

func TestSpeechPersistNormalizeAndSaveKeepsIt(t *testing.T) {
	path := filepath.Join(t.TempDir(), "models.json")
	s, err := NewStore("zh", path, &config.Config{})
	if err != nil {
		t.Fatal(err)
	}
	in := Speech{
		TTS: SpeechTTS{Enabled: true, Type: "openai_compat", BaseURL: "https://tts.example.com/v1/", APIKey: "tts-k", Model: "tts-1", Voice: "alloy"},
		ASR: SpeechASR{Enabled: true, Type: "openai_compat", BaseURL: "https://asr.example.com/v1/", APIKey: "asr-k", Model: "whisper-1"},
	}
	got, err := s.SetSpeech("zh", in)
	if err != nil {
		t.Fatal(err)
	}
	if got.TTS.BaseURL != "https://tts.example.com/v1" || got.ASR.BaseURL != "https://asr.example.com/v1" {
		t.Fatalf("未归一化地址: %+v", got)
	}

	// Store.Save 整档保存不能冲掉 speech
	_, err = s.Save("zh", File{Providers: []Provider{{
		Name: "p", Type: "openai_compat", BaseURL: "https://chat.example.com/v1", APIKey: "chat-k",
		Models: []Model{{ID: "m"}},
	}}})
	if err != nil {
		t.Fatal(err)
	}
	if s.Speech().TTS.APIKey != "tts-k" || s.Speech().ASR.Model != "whisper-1" {
		t.Fatalf("Save 冲掉了 speech: %+v", s.Speech())
	}

	// 重新载入磁盘文件确认落盘
	s2, err := NewStore("zh", path, &config.Config{})
	if err != nil {
		t.Fatal(err)
	}
	if s2.Speech().TTS.Voice != "alloy" || s2.Speech().ASR.APIKey != "asr-k" {
		t.Fatalf("重载后 speech 丢失: %+v", s2.Speech())
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil || doc["speech"] == nil {
		t.Fatalf("models.json 没有 speech 字段: %s", raw)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatal(err)
	}
}

func TestSpeechKeyInheritanceIndependent(t *testing.T) {
	s, _ := NewStore("zh", filepath.Join(t.TempDir(), "models.json"), &config.Config{})
	_, err := s.SetSpeech("zh", Speech{
		TTS: SpeechTTS{Enabled: true, Type: "openai_compat", BaseURL: "https://a.example.com/v1", APIKey: "key-a", Model: "m", Voice: "v"},
		ASR: SpeechASR{Enabled: true, Type: "openai_compat", BaseURL: "https://b.example.com/v1", APIKey: "key-b", Model: "m"},
	})
	if err != nil {
		t.Fatal(err)
	}

	// 只换 TTS base_url：TTS 留空不继承，ASR 留空仍继承自己的 key
	got, err := s.SetSpeech("zh", Speech{
		TTS: SpeechTTS{Enabled: false, Type: "openai_compat", BaseURL: "https://other.example.com/v1", Model: "m", Voice: "v"},
		ASR: SpeechASR{Enabled: true, Type: "openai_compat", BaseURL: "https://b.example.com/v1/", Model: "m2"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if got.TTS.APIKey != "" {
		t.Fatalf("换地址后继承了旧 TTS key: %q", got.TTS.APIKey)
	}
	if got.ASR.APIKey != "key-b" || got.ASR.Model != "m2" {
		t.Fatalf("同地址 ASR 未继承 key: %+v", got.ASR)
	}

	// TTS 填回新 key 后原地址留空保存应继承
	got, err = s.SetSpeech("zh", Speech{
		TTS: SpeechTTS{Enabled: true, Type: "openai_compat", BaseURL: "https://other.example.com/v1", APIKey: "key-new", Model: "m", Voice: "v"},
		ASR: SpeechASR{Enabled: true, Type: "openai_compat", BaseURL: "https://b.example.com/v1", Model: "m"},
	})
	if err != nil || got.TTS.APIKey != "key-new" {
		t.Fatalf("新 key 保存失败: %+v %v", got, err)
	}
	got, err = s.SetSpeech("zh", Speech{
		TTS: SpeechTTS{Enabled: true, Type: "openai_compat", BaseURL: "https://other.example.com/v1", Model: "m", Voice: "v"},
		ASR: SpeechASR{Enabled: true, Type: "openai_compat", BaseURL: "https://b.example.com/v1", Model: "m"},
	})
	if err != nil || got.TTS.APIKey != "key-new" || got.ASR.APIKey != "key-b" {
		t.Fatalf("同地址留空未继承: %+v %v", got, err)
	}
}

func TestSpeechValidationAndActive(t *testing.T) {
	s, _ := NewStore("zh", filepath.Join(t.TempDir(), "models.json"), &config.Config{})
	if _, err := s.SetSpeech("zh", Speech{
		TTS: SpeechTTS{Enabled: true, Type: "openai_compat", BaseURL: "https://api.example.com/v1", APIKey: "k", Model: "m"},
	}); err == nil {
		t.Fatal("开启 TTS 缺 voice 应被拒绝")
	}
	if s.Speech().TTS.Enabled {
		t.Fatal("失败的保存不应生效")
	}
	// 未开启时允许留一份写了一半的配置
	got, err := s.SetSpeech("zh", Speech{TTS: SpeechTTS{Type: "openai_compat", BaseURL: "https://api.example.com/v1"}})
	if err != nil || got.TTS.Active() {
		t.Fatalf("未开启配置处理异常: %+v %v", got, err)
	}
	if got.TTS.Active() {
		t.Fatal("Enabled=false 时 Active 必须为 false")
	}
}

func TestSameSpeechBaseURLComparison(t *testing.T) {
	cases := []struct {
		name string
		a, b string
		want bool
	}{
		{"默认 https 端口与尾斜杠归一", "https://example.com:443/v1", "https://example.com/v1/", true},
		{"默认 http 端口与主机大小写", "HTTP://EXAMPLE.com:80/v1", "http://example.com/v1", true},
		{"路径大小写敏感不继承", "https://example.com/TenantA/v1", "https://example.com/tenanta/v1", false},
		{"显式非默认端口不同", "https://example.com:8443/v1", "https://example.com/v1", false},
		{"不同主机不继承", "https://a.example.com/v1", "https://b.example.com/v1", false},
		{"不同 scheme 不继承", "http://example.com/v1", "https://example.com/v1", false},
		{"query 与 fragment 不参与地址身份", "https://example.com/v1?x=1", "https://example.com/v1?x=2#f", true},
		{"空地址或非法地址不继承", "", "", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := sameSpeechBase(tc.a, tc.b); got != tc.want {
				t.Fatalf("sameSpeechBase(%q, %q) = %v，期望 %v", tc.a, tc.b, got, tc.want)
			}
		})
	}
}
