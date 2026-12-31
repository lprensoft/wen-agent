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
		return nil, nil, readSpeechAPIError(resp, s.cfg.APIKey)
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
		Usage json.RawMessage `json:"usage"`
		Error *struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(data, &parsed); err != nil {
		return nil, nil, fmt.Errorf("%s", i18n.T(s.cfg.Lang, "llm.err.tts_bad_response", "语音合成服务返回的 JSON 无法解析"))
	}
	// 用量在 JSON 解析成功后立即取出：即便后续缺音频、Base64 损坏或截断过滤失败，
	// 服务端已经产生的花费也要带回给 Agent 入账。
	usage := parseChatAudioUsage(parsed.Usage)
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
		return nil, usage, fmt.Errorf(i18n.T(s.cfg.Lang, "llm.err.tts_incomplete_finish", "语音合成未完整结束（finish_reason=%s），不完整音频已丢弃"), fr)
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
