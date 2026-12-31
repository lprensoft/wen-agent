package modelcfg

import (
	"fmt"
	"net/url"
	"strings"

	"wen/internal/i18n"
	"wen/internal/llm"
)

// 语音服务（TTS 与 ASR）配置，落在 models.json 的 speech 段。与嵌入服务同理：
// 与聊天提供商分开保存、保存即热生效，不随 Store.Save 整档保存被覆盖。

// SpeechTTS 是语音合成服务配置。Type 支持 openai_compat（/audio/speech）与
// openai_chat_audio（/chat/completions 音频模型），输出格式固定为 MP3。
type SpeechTTS struct {
	Enabled bool   `json:"enabled"`
	Type    string `json:"type"`
	BaseURL string `json:"base_url"`
	APIKey  string `json:"api_key"`
	Model   string `json:"model"`
	Voice   string `json:"voice"`
}

// SpeechASR 是语音转写服务配置。
type SpeechASR struct {
	Enabled bool   `json:"enabled"`
	Type    string `json:"type"`
	BaseURL string `json:"base_url"`
	APIKey  string `json:"api_key"`
	Model   string `json:"model"`
}

// Speech 是 models.json 的 speech 段。零值就是「关」。
type Speech struct {
	TTS SpeechTTS `json:"tts"`
	ASR SpeechASR `json:"asr"`
}

// LLMConfig 转成构造 Synthesizer 的参数。
func (c SpeechTTS) LLMConfig(lang string) llm.TTSConfig {
	return llm.TTSConfig{Type: c.Type, BaseURL: c.BaseURL, APIKey: c.APIKey, Model: c.Model, Voice: c.Voice, Lang: lang}
}

// Active 回答「现在要不要用 TTS」：显式开启且必填项完整、接口类型受支持。
func (c SpeechTTS) Active() bool {
	return c.Enabled && llm.IsKnownTTSType(c.Type) && c.BaseURL != "" && c.Model != "" && c.Voice != ""
}

// LLMConfig 转成构造 Transcriber 的参数。
func (c SpeechASR) LLMConfig(lang string) llm.ASRConfig {
	return llm.ASRConfig{BaseURL: c.BaseURL, APIKey: c.APIKey, Model: c.Model, Lang: lang}
}

// Active 回答「现在要不要用 ASR」。
func (c SpeechASR) Active() bool {
	return c.Enabled && llm.IsKnownASRType(c.Type) && c.BaseURL != "" && c.Model != ""
}

// NormalizeSpeech 规整用户输入：去首尾空白、去地址末尾斜杠。
func NormalizeSpeech(s Speech) Speech {
	s.TTS.Type = strings.TrimSpace(s.TTS.Type)
	s.TTS.BaseURL = strings.TrimRight(strings.TrimSpace(s.TTS.BaseURL), "/")
	s.TTS.APIKey = strings.TrimSpace(s.TTS.APIKey)
	s.TTS.Model = strings.TrimSpace(s.TTS.Model)
	s.TTS.Voice = strings.TrimSpace(s.TTS.Voice)

	s.ASR.Type = strings.TrimSpace(s.ASR.Type)
	s.ASR.BaseURL = strings.TrimRight(strings.TrimSpace(s.ASR.BaseURL), "/")
	s.ASR.APIKey = strings.TrimSpace(s.ASR.APIKey)
	s.ASR.Model = strings.TrimSpace(s.ASR.Model)
	return s
}

// ValidateSpeech 校验语音配置：开启的部分必须完整；未开启的部分只校验已填项。
func ValidateSpeech(lang string, s Speech) error {
	if err := validateSpeechTTS(lang, s.TTS); err != nil {
		return err
	}
	return validateSpeechASR(lang, s.ASR)
}

func validateSpeechTTS(lang string, e SpeechTTS) error {
	if e.Type != "" && !llm.IsKnownTTSType(e.Type) {
		return fmt.Errorf(i18n.T(lang, "modelcfg.err.speech_bad_type", "语音接口 %q 不支持（可选：%s）"),
			e.Type, strings.Join(llm.KnownTTSTypes, " / "))
	}
	if e.BaseURL != "" {
		if err := validateBaseURL(lang, e.BaseURL); err != nil {
			return err
		}
	}
	if !e.Enabled {
		return nil
	}
	if !llm.IsKnownTTSType(e.Type) {
		return fmt.Errorf("%s", i18n.T(lang, "modelcfg.err.tts_no_type", "请选择语音合成接口"))
	}
	if e.BaseURL == "" {
		return fmt.Errorf("%s", i18n.T(lang, "modelcfg.err.tts_no_base_url", "请填写语音合成服务地址"))
	}
	if e.Model == "" {
		return fmt.Errorf("%s", i18n.T(lang, "modelcfg.err.tts_no_model", "请填写语音合成模型"))
	}
	if e.Voice == "" {
		return fmt.Errorf("%s", i18n.T(lang, "modelcfg.err.tts_no_voice", "请填写语音音色（voice）"))
	}
	if e.APIKey == "" && RequiresKey(e.BaseURL) {
		return fmt.Errorf("%s", i18n.T(lang, "modelcfg.err.tts_no_key", "请填写语音合成服务的 API Key"))
	}
	return nil
}

func validateSpeechASR(lang string, e SpeechASR) error {
	if e.Type != "" && !llm.IsKnownASRType(e.Type) {
		return fmt.Errorf(i18n.T(lang, "modelcfg.err.speech_bad_type", "语音接口 %q 不支持（可选：%s）"),
			e.Type, strings.Join(llm.KnownASRTypes, " / "))
	}
	if e.BaseURL != "" {
		if err := validateBaseURL(lang, e.BaseURL); err != nil {
			return err
		}
	}
	if !e.Enabled {
		return nil
	}
	if !llm.IsKnownASRType(e.Type) {
		return fmt.Errorf("%s", i18n.T(lang, "modelcfg.err.asr_no_type", "请选择语音识别接口"))
	}
	if e.BaseURL == "" {
		return fmt.Errorf("%s", i18n.T(lang, "modelcfg.err.asr_no_base_url", "请填写语音识别服务地址"))
	}
	if e.Model == "" {
		return fmt.Errorf("%s", i18n.T(lang, "modelcfg.err.asr_no_model", "请填写语音识别模型"))
	}
	if e.APIKey == "" && RequiresKey(e.BaseURL) {
		return fmt.Errorf("%s", i18n.T(lang, "modelcfg.err.asr_no_key", "请填写语音识别服务的 API Key"))
	}
	return nil
}

// sameSpeechBase 比较两个服务地址是否为同一处：scheme 与主机名忽略大小写、默认端口
// （http:80 / https:443）归一；path 大小写敏感并去尾部斜杠。query 与 fragment 不参与
// 服务地址身份（通常 base_url 不带 query）。无法解析或缺主机的地址不继承密钥。
func sameSpeechBase(a, b string) bool {
	ua, errA := url.Parse(strings.TrimSpace(a))
	ub, errB := url.Parse(strings.TrimSpace(b))
	if errA != nil || errB != nil || ua.Hostname() == "" || ub.Hostname() == "" {
		return false
	}
	if !strings.EqualFold(ua.Scheme, ub.Scheme) || !strings.EqualFold(ua.Hostname(), ub.Hostname()) {
		return false
	}
	if effectivePort(ua) != effectivePort(ub) {
		return false
	}
	return strings.TrimRight(ua.Path, "/") == strings.TrimRight(ub.Path, "/")
}

func effectivePort(u *url.URL) string {
	if p := u.Port(); p != "" {
		return p
	}
	switch strings.ToLower(u.Scheme) {
	case "http":
		return "80"
	case "https":
		return "443"
	}
	return ""
}

// InheritSpeechKeys 把留空的密钥用已保存的补上。TTS 与 ASR 各自独立判断：
// 只有对应的 base_url 没变时才沿用旧密钥。
func InheritSpeechKeys(next, saved Speech) Speech {
	if next.TTS.APIKey == "" && sameSpeechBase(next.TTS.BaseURL, saved.TTS.BaseURL) {
		next.TTS.APIKey = saved.TTS.APIKey
	}
	if next.ASR.APIKey == "" && sameSpeechBase(next.ASR.BaseURL, saved.ASR.BaseURL) {
		next.ASR.APIKey = saved.ASR.APIKey
	}
	return next
}

// Speech 返回已保存的语音配置（含明文密钥，仅供内部使用）。
func (s *Store) Speech() Speech {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.own.Speech == nil {
		return Speech{}
	}
	return *s.own.Speech
}

// SetSpeech 校验并保存语音配置。api_key 为空且对应地址没变时沿用旧值。
func (s *Store) SetSpeech(lang string, next Speech) (Speech, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	saved := Speech{}
	if s.own.Speech != nil {
		saved = *s.own.Speech
	}
	next = NormalizeSpeech(next)
	next = InheritSpeechKeys(next, saved)
	if err := ValidateSpeech(lang, next); err != nil {
		return Speech{}, err
	}

	prev := s.own.Speech
	if next == (Speech{}) {
		s.own.Speech = nil
	} else {
		cur := next
		s.own.Speech = &cur
	}
	if err := s.persistLocked(lang); err != nil {
		s.own.Speech = prev
		return Speech{}, err
	}
	return next, nil
}

func speechTypeOptions(lang string, types []string) []map[string]string {
	out := make([]map[string]string, 0, len(types))
	for _, t := range types {
		out = append(out, map[string]string{"value": t, "label": llm.SpeechTypeLabel(lang, t)})
	}
	return out
}

// TTSTypeOptions 返回界面 TTS 下拉需要的接口候选。
func TTSTypeOptions(lang string) []map[string]string {
	return speechTypeOptions(lang, llm.KnownTTSTypes)
}

// ASRTypeOptions 返回界面 ASR 下拉需要的接口候选。
func ASRTypeOptions(lang string) []map[string]string {
	return speechTypeOptions(lang, llm.KnownASRTypes)
}
