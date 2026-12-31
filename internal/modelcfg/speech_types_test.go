package modelcfg

import (
	"strings"
	"testing"

	"wen/internal/llm"
)

func TestSpeechTypeSetsAreSeparated(t *testing.T) {
	tts := SpeechTTS{
		Enabled: true, Type: llm.SpeechTypeChatAudio, BaseURL: "https://api.openai.com/v1",
		APIKey: "k", Model: "gpt-audio-1.5", Voice: "alloy",
	}
	if !tts.Active() {
		t.Fatal("完整配置的 Chat Audio TTS 应为 Active")
	}
	if cfg := tts.LLMConfig("zh"); cfg.Type != llm.SpeechTypeChatAudio {
		t.Fatalf("LLMConfig 未传递 Type: %+v", cfg)
	}
	asr := SpeechASR{
		Enabled: true, Type: llm.SpeechTypeChatAudio, BaseURL: "https://api.openai.com/v1",
		APIKey: "k", Model: "gpt-transcribe",
	}
	if asr.Active() {
		t.Fatal("ASR 不得把 Chat Audio 合成接口视为可用")
	}
	if err := ValidateSpeech("zh", Speech{TTS: tts, ASR: asr}); err == nil || !strings.Contains(err.Error(), llm.SpeechTypeOpenAI) {
		t.Fatalf("ValidateSpeech 应拒绝 ASR 用 chat_audio 类型并列出 ASR 可选类型: %v", err)
	}
	if err := ValidateSpeech("zh", Speech{TTS: SpeechTTS{Enabled: true, Type: "bogus"}}); err == nil || !strings.Contains(err.Error(), llm.SpeechTypeChatAudio) {
		t.Fatalf("TTS 类型报错应列出 openai_chat_audio: %v", err)
	}

	ttsOpts := TTSTypeOptions("en")
	asrOpts := ASRTypeOptions("en")
	if len(ttsOpts) != 2 || ttsOpts[1]["value"] != llm.SpeechTypeChatAudio {
		t.Fatalf("TTS 下拉应有 openai_compat 与 openai_chat_audio: %+v", ttsOpts)
	}
	if len(asrOpts) != 1 || asrOpts[0]["value"] != llm.SpeechTypeOpenAI {
		t.Fatalf("ASR 下拉应只有 openai_compat: %+v", asrOpts)
	}
	for _, o := range ttsOpts {
		if strings.TrimSpace(o["label"]) == "" {
			t.Fatalf("下拉 label 不能为空: %+v", o)
		}
	}
}
