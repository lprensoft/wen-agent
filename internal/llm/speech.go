package llm

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"wen/internal/i18n"
)

// 语音合成（TTS）与语音转写（ASR）。与嵌入一样独立于聊天 Provider：
// 聊天模型在哪家与语音服务在哪家可以完全不同，配置落在 models.json 的 speech 段。

const (
	// SpeechTypeOpenAI 是 OpenAI 兼容的 /audio/speech 与 /audio/transcriptions。
	SpeechTypeOpenAI = "openai_compat"
	// SpeechTypeChatAudio 走 /chat/completions 的音频对话模型（如 gpt-audio-1.5）非流式合成 MP3，
	// 只用于 TTS，避开 OpenAI 官方 /audio/speech 模型在 2027-01-06 的退役。
	SpeechTypeChatAudio = "openai_chat_audio"
)

// KnownTTSTypes 与 KnownASRTypes 分开：Chat Audio 只支持合成，不能出现在识别下拉里。
var (
	KnownTTSTypes = []string{SpeechTypeOpenAI, SpeechTypeChatAudio}
	KnownASRTypes = []string{SpeechTypeOpenAI}
)

// IsKnownTTSType 判断语音合成接口类型是否受支持。
func IsKnownTTSType(t string) bool { return slices.Contains(KnownTTSTypes, t) }

// IsKnownASRType 判断语音识别接口类型是否受支持。
func IsKnownASRType(t string) bool { return slices.Contains(KnownASRTypes, t) }

// SpeechTypeLabel 返回接口形状的显示名，进设置页下拉框。
func SpeechTypeLabel(lang, typ string) string {
	switch typ {
	case SpeechTypeOpenAI:
		return i18n.T(lang, "llm.speech.type.openai_compat", "OpenAI 兼容（/audio）")
	case SpeechTypeChatAudio:
		return i18n.T(lang, "llm.speech.type.openai_chat_audio", "OpenAI Chat Audio（/chat/completions，MP3）")
	}
	return typ
}

const (
	speechMaxInputRunes = 2000
	ttsMaxAudioBytes    = 20 << 20
	asrMaxAudioBytes    = 25 << 20
	speechErrBodyBytes  = 4096
	speechErrReadBytes  = 4 << 20 // 错误体最多读入 4 MiB 供整体脱敏，展示仍只取脱敏后的前 speechErrBodyBytes
)

// TTSConfig 是文本转语音所需的参数。输出格式固定为 MP3；Type 为空按 openai_compat 处理。
type TTSConfig struct {
	Type    string
	BaseURL string
	APIKey  string
	Model   string
	Voice   string
	Lang    string
}

// ASRConfig 是语音转文字所需的参数。Lang 用于报错文案，识别语言留给服务端自动判断。
type ASRConfig struct {
	BaseURL string
	APIKey  string
	Model   string
	Lang    string
}

// Synthesizer 把文字合成 MP3 音频；服务端返回实测 token 用量时一并带回（无用量则为 nil）。
type Synthesizer interface {
	Synthesize(ctx context.Context, text string) ([]byte, *Usage, error)
}

// Transcriber 把音频字节转写成文字，并在服务端给出时附带 token 用量。
type Transcriber interface {
	Transcribe(ctx context.Context, data []byte, filename string) (string, *Usage, error)
}

// NewSynthesizer 校验参数并创建 TTS 客户端。
func NewSynthesizer(cfg TTSConfig) (Synthesizer, error) {
	if strings.TrimSpace(cfg.Model) == "" {
		return nil, fmt.Errorf("%s", i18n.T(cfg.Lang, "llm.err.tts_no_model", "未填写语音合成模型"))
	}
	if strings.TrimSpace(cfg.Voice) == "" {
		return nil, fmt.Errorf("%s", i18n.T(cfg.Lang, "llm.err.tts_no_voice", "未填写语音音色"))
	}
	if strings.TrimSpace(cfg.BaseURL) == "" {
		return nil, fmt.Errorf("%s", i18n.T(cfg.Lang, "llm.err.tts_no_base_url", "未填写语音合成服务地址"))
	}
	if cfg.Type == "" {
		cfg.Type = SpeechTypeOpenAI
	}
	base := strings.TrimRight(strings.TrimSpace(cfg.BaseURL), "/")
	client := &http.Client{Timeout: 120 * time.Second}
	switch cfg.Type {
	case SpeechTypeOpenAI:
		return &httpSynthesizer{cfg: cfg, base: base, client: client}, nil
	case SpeechTypeChatAudio:
		return &chatAudioSynthesizer{cfg: cfg, base: base, client: client}, nil
	default:
		return nil, fmt.Errorf(i18n.T(cfg.Lang, "llm.err.tts_bad_type", "不支持的语音合成接口类型 %q"), cfg.Type)
	}
}

// NewTranscriber 校验参数并创建 ASR 客户端。
func NewTranscriber(cfg ASRConfig) (Transcriber, error) {
	if strings.TrimSpace(cfg.Model) == "" {
		return nil, fmt.Errorf("%s", i18n.T(cfg.Lang, "llm.err.asr_no_model", "未填写语音识别模型"))
	}
	if strings.TrimSpace(cfg.BaseURL) == "" {
		return nil, fmt.Errorf("%s", i18n.T(cfg.Lang, "llm.err.asr_no_base_url", "未填写语音识别服务地址"))
	}
	return &httpTranscriber{
		cfg:    cfg,
		base:   strings.TrimRight(strings.TrimSpace(cfg.BaseURL), "/"),
		client: &http.Client{Timeout: 120 * time.Second},
	}, nil
}

type httpSynthesizer struct {
	cfg    TTSConfig
	base   string
	client *http.Client
}

func (s *httpSynthesizer) Synthesize(ctx context.Context, text string) ([]byte, *Usage, error) {
	trimmed, err := validateTTSText(text, s.cfg.Lang)
	if err != nil {
		return nil, nil, err
	}
	raw, err := json.Marshal(map[string]string{
		"model":           s.cfg.Model,
		"voice":           s.cfg.Voice,
		"input":           trimmed,
		"response_format": "mp3",
	})
	if err != nil {
		return nil, nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.base+"/audio/speech", bytes.NewReader(raw))
	if err != nil {
		return nil, nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	if s.cfg.APIKey != "" {
		req.Header.Set("Authorization", "Bearer "+s.cfg.APIKey)
	}
	resp, err := s.client.Do(req)
	if err != nil {
		return nil, nil, redactSpeechErr(err, s.cfg.APIKey)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, nil, readSpeechAPIError(resp, s.cfg.APIKey)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, ttsMaxAudioBytes+1))
	if err != nil {
		return nil, nil, redactSpeechErr(err, s.cfg.APIKey)
	}
	if len(data) > ttsMaxAudioBytes {
		return nil, nil, fmt.Errorf(i18n.T(s.cfg.Lang, "llm.err.tts_audio_too_large", "合成音频超过 %d MB 上限"), ttsMaxAudioBytes>>20)
	}
	if len(data) == 0 {
		return nil, nil, fmt.Errorf("%s", i18n.T(s.cfg.Lang, "llm.err.tts_audio_empty", "语音服务返回了空音频"))
	}
	// /audio/speech 返回纯音频字节、无 token 用量：返回 nil 用量，绝不虚构入账。
	return data, nil, nil
}

func validateTTSText(text, lang string) (string, error) {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return "", fmt.Errorf("%s", i18n.T(lang, "llm.err.tts_empty_text", "合成文本不能为空"))
	}
	if utf8.RuneCountInString(trimmed) > speechMaxInputRunes {
		return "", fmt.Errorf(i18n.T(lang, "llm.err.tts_text_too_long", "合成文本超过 %d 字上限"), speechMaxInputRunes)
	}
	return trimmed, nil
}

type httpTranscriber struct {
	cfg    ASRConfig
	base   string
	client *http.Client
}

func (t *httpTranscriber) Transcribe(ctx context.Context, data []byte, filename string) (string, *Usage, error) {
	if len(data) == 0 {
		return "", nil, fmt.Errorf("%s", i18n.T(t.cfg.Lang, "llm.err.asr_empty_audio", "音频内容为空"))
	}
	if len(data) > asrMaxAudioBytes {
		return "", nil, fmt.Errorf(i18n.T(t.cfg.Lang, "llm.err.asr_audio_too_large", "音频文件超过 %d MB 上限"), asrMaxAudioBytes>>20)
	}
	name := filepath.Base(strings.TrimSpace(filename))
	if name == "" || name == "." || name == string(filepath.Separator) {
		name = "audio"
	}

	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	if err := mw.WriteField("model", t.cfg.Model); err != nil {
		return "", nil, err
	}
	// 统一用 json：gpt-transcribe 官方指定用 json 且不支持 verbose_json，旧款
	// gpt-4o 系转写模型同样只收 json；usage 字段有则解析入账、无则忽略。
	if err := mw.WriteField("response_format", "json"); err != nil {
		return "", nil, err
	}
	fw, err := mw.CreateFormFile("file", name)
	if err != nil {
		return "", nil, err
	}
	if _, err := fw.Write(data); err != nil {
		return "", nil, err
	}
	if err := mw.Close(); err != nil {
		return "", nil, err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, t.base+"/audio/transcriptions", &buf)
	if err != nil {
		return "", nil, err
	}
	req.Header.Set("Content-Type", mw.FormDataContentType())
	if t.cfg.APIKey != "" {
		req.Header.Set("Authorization", "Bearer "+t.cfg.APIKey)
	}
	resp, err := t.client.Do(req)
	if err != nil {
		return "", nil, redactSpeechErr(err, t.cfg.APIKey)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", nil, readSpeechAPIError(resp, t.cfg.APIKey)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return "", nil, redactSpeechErr(err, t.cfg.APIKey)
	}
	var parsed struct {
		Text  string          `json:"text"`
		Usage json.RawMessage `json:"usage"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return "", nil, fmt.Errorf("%s", i18n.T(t.cfg.Lang, "llm.err.asr_bad_response", "语音识别服务返回的内容无法解析"))
	}
	var usage *Usage
	if len(parsed.Usage) > 0 && string(parsed.Usage) != "null" {
		var u struct {
			Usage
			InputTokens  int `json:"input_tokens"`
			OutputTokens int `json:"output_tokens"`
		}
		if err := json.Unmarshal(parsed.Usage, &u); err == nil {
			if u.PromptTokens == 0 {
				u.PromptTokens = u.InputTokens
			}
			if u.CompletionTokens == 0 {
				u.CompletionTokens = u.OutputTokens
			}
			if u.TotalTokens == 0 {
				u.TotalTokens = u.PromptTokens + u.CompletionTokens
			}
			usage = &u.Usage
		}
	}
	return strings.TrimSpace(parsed.Text), usage, nil
}

func readSpeechAPIError(resp *http.Response, apiKey string) error {
	// 先脱敏完整读入的正文再截断展示：先截断会让跨越 4096 边界的密钥前缀露出来。
	body, _ := io.ReadAll(io.LimitReader(resp.Body, speechErrReadBytes))
	return &APIError{Status: resp.StatusCode, Body: speechAPIErrorMessage(body, apiKey)}
}

func speechAPIErrorMessage(body []byte, apiKey string) string {
	s := strings.TrimSpace(redactKey(string(body), apiKey))
	if len(s) > speechErrBodyBytes {
		s = s[:speechErrBodyBytes]
		for !utf8.ValidString(s) {
			s = s[:len(s)-1]
		}
	}
	return s
}

func redactSpeechErr(err error, apiKey string) error {
	if err == nil || apiKey == "" || !strings.Contains(err.Error(), apiKey) {
		return err
	}
	return fmt.Errorf("%s", redactKey(err.Error(), apiKey))
}

func redactKey(s, apiKey string) string {
	if apiKey == "" {
		return s
	}
	return strings.ReplaceAll(s, apiKey, "***")
}
