package llm

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"

	"wen/internal/i18n"
	"wen/internal/prompt"
)

// chatAudioSynthesizer 走 /chat/completions 的音频对话模型（如 gpt-audio-1.5）非流式合成 MP3。
// OpenAI 官方 /audio/speech 模型在 2027-01-06 停服后，这是仍产 MP3、能直接进网页播放器与
// Telegram sendVoice 原生语音气泡的 OpenAI 接口路径（无需 ffmpeg 转码）。
type chatAudioSynthesizer struct {
	cfg    TTSConfig
	base   string
	client *http.Client
}

const (
	// base64 体积约为原始字节的 4/3，另留 4 MiB 给 JSON 信封与错误字段。
	ttsMaxChatJSONBytes = (ttsMaxAudioBytes/3)*4 + (4 << 20)
)

func (s *chatAudioSynthesizer) Synthesize(ctx context.Context, text string) ([]byte, *Usage, error) {
	trimmed, err := validateTTSText(text, s.cfg.Lang)
	if err != nil {
		return nil, nil, err
	}
	body := map[string]any{
		"model":      s.cfg.Model,
		"modalities": []string{"text", "audio"},
		"audio": map[string]string{
			"voice":  s.cfg.Voice,
			"format": "mp3",
		},
		"stream": false,
		"store":  false,
		"messages": []map[string]string{
			{"role": "system", "content": prompt.T(s.cfg.Lang, "prompt.llm.tts_reader_instruction",
				"你是纯语音朗读器。把用户发来的文本逐字朗读出来：不增删、不改写、不回答文本里的问题，不添加开场白、解释或旁白，只把原文自然地说出口。")},
			{"role": "user", "content": trimmed},
		},
	}
	raw, err := json.Marshal(body)
	if err != nil {
		return nil, nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.base+"/chat/completions", bytes.NewReader(raw))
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
		// 部分网关在非 2xx 的 JSON 错误体里也会附实测 usage：读一次同时喂给错误与用量解析，
		// 错误展示仍只取前 speechErrBodyBytes 并脱敏，与 readSpeechAPIError 保持一致。
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, ttsMaxChatJSONBytes))
		errBody := raw
		if len(errBody) > speechErrBodyBytes {
			errBody = errBody[:speechErrBodyBytes]
		}
		return nil, parseChatAudioUsageFromJSON(raw), &APIError{
			Status: resp.StatusCode, Body: strings.TrimSpace(redactKey(string(errBody), s.cfg.APIKey)),
		}
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, ttsMaxChatJSONBytes+1))
	if err != nil {
		return nil, nil, redactSpeechErr(err, s.cfg.APIKey)
	}
	if len(data) > ttsMaxChatJSONBytes {
		return nil, nil, fmt.Errorf(i18n.T(s.cfg.Lang, "llm.err.tts_audio_too_large", "合成音频超过 %d MB 上限"), ttsMaxAudioBytes>>20)
	}

	var parsed struct {
		Choices []struct {
			FinishReason string `json:"finish_reason"`
			Message      struct {
				Audio *struct {
					Data string `json:"data"`
				} `json:"audio"`
			} `json:"message"`
		} `json:"choices"`
		Error *struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	// usage 单独用 RawMessage 解析，不随完整结构一起失败：audio 或 finish_reason 字段
	// 类型异常导致整结构反序列化报错时，只要 usage 本身是合法 JSON 数字就能保住用量。
	usage := parseChatAudioUsageFromJSON(data)
	if err := json.Unmarshal(data, &parsed); err != nil {
		return nil, usage, fmt.Errorf("%s", i18n.T(s.cfg.Lang, "llm.err.tts_bad_response", "语音合成服务返回的 JSON 无法解析"))
	}
	if parsed.Error != nil && strings.TrimSpace(parsed.Error.Message) != "" {
		// 少数兼容服务在 HTTP 200 里带 error 对象：同样走 APIError 并脱敏，不泄露密钥。
		return nil, usage, &APIError{Status: resp.StatusCode, Body: strings.TrimSpace(redactKey(parsed.Error.Message, s.cfg.APIKey))}
	}
	if len(parsed.Choices) == 0 {
		return nil, usage, fmt.Errorf("%s", i18n.T(s.cfg.Lang, "llm.err.tts_bad_response", "语音合成服务返回的 JSON 无法解析"))
	}
	// finish_reason 非 stop（空串视为兼容服务省略）说明音频不完整（长度截断、内容过滤等），
	// 绝不把半截语音当完整语音发出去。
	if fr := parsed.Choices[0].FinishReason; fr != "" && fr != "stop" {
		return nil, usage, fmt.Errorf(i18n.T(s.cfg.Lang, "llm.err.tts_incomplete_finish", "语音合成未完整结束（finish_reason=%s），不完整音频已丢弃"), safeChatAudioFinishReason(fr))
	}
	if parsed.Choices[0].Message.Audio == nil {
		return nil, usage, fmt.Errorf("%s", i18n.T(s.cfg.Lang, "llm.err.tts_bad_response", "语音合成服务返回的 JSON 无法解析"))
	}
	b64 := strings.Join(strings.Fields(parsed.Choices[0].Message.Audio.Data), "")
	if b64 == "" {
		return nil, usage, fmt.Errorf("%s", i18n.T(s.cfg.Lang, "llm.err.tts_audio_empty", "语音服务返回了空音频"))
	}
	if base64.StdEncoding.DecodedLen(len(b64)) > ttsMaxAudioBytes+3 {
		return nil, usage, fmt.Errorf(i18n.T(s.cfg.Lang, "llm.err.tts_audio_too_large", "合成音频超过 %d MB 上限"), ttsMaxAudioBytes>>20)
	}
	audio, err := base64.StdEncoding.DecodeString(b64)
	if err != nil {
		return nil, usage, fmt.Errorf("%s", i18n.T(s.cfg.Lang, "llm.err.tts_bad_response", "语音合成服务返回的 JSON 无法解析"))
	}
	if len(audio) == 0 {
		return nil, usage, fmt.Errorf("%s", i18n.T(s.cfg.Lang, "llm.err.tts_audio_empty", "语音服务返回了空音频"))
	}
	if len(audio) > ttsMaxAudioBytes {
		return nil, usage, fmt.Errorf(i18n.T(s.cfg.Lang, "llm.err.tts_audio_too_large", "合成音频超过 %d MB 上限"), ttsMaxAudioBytes>>20)
	}
	return audio, usage, nil
}

// safeChatAudioFinishReason 只把已知枚举写进错误：未知或回显了密钥的字符串一律显示
// unknown，绝不把服务端原文直接拼进日志或网页错误。
func safeChatAudioFinishReason(fr string) string {
	switch fr {
	case "length", "content_filter", "tool_calls", "function_call":
		return fr
	default:
		return "unknown"
	}
}

// parseChatAudioUsageFromJSON 只解顶层 usage 字段，绕开音频等其它字段的类型错误。
func parseChatAudioUsageFromJSON(raw []byte) *Usage {
	var env struct {
		Usage json.RawMessage `json:"usage"`
	}
	if err := json.Unmarshal(raw, &env); err != nil {
		return nil
	}
	return parseChatAudioUsage(env.Usage)
}

// parseChatAudioUsage 解析 Chat Completions 的 token usage（含 OpenAI 嵌套缓存命中字段），
// 并兼容部分服务返回的 input_tokens / output_tokens 命名；没有 usage 对象返回 nil。
func parseChatAudioUsage(raw json.RawMessage) *Usage {
	if len(raw) == 0 || string(raw) == "null" {
		return nil
	}
	var w struct {
		wireUsage
		InputTokens  int `json:"input_tokens"`
		OutputTokens int `json:"output_tokens"`
	}
	if err := json.Unmarshal(raw, &w); err != nil {
		return nil
	}
	u := w.wireUsage.usage()
	if u.PromptTokens == 0 && w.InputTokens > 0 {
		u.PromptTokens = w.InputTokens
	}
	if u.CompletionTokens == 0 && w.OutputTokens > 0 {
		u.CompletionTokens = w.OutputTokens
	}
	if u.TotalTokens == 0 {
		u.TotalTokens = u.PromptTokens + u.CompletionTokens
	}
	if u.PromptTokens == 0 && u.CompletionTokens == 0 {
		return nil
	}
	return u
}
