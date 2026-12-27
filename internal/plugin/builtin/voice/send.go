package voice

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"unicode/utf8"

	"wen/internal/i18n"
	"wen/internal/imbot"
	"wen/internal/llm"
	"wen/internal/plugin"
	"wen/internal/prompt"
)

type sendVoiceTool struct {
	p       *Plugin
	deliver func(context.Context, llm.FilePart) error
}

func newSendVoiceTool(p *Plugin) *sendVoiceTool {
	return &sendVoiceTool{p: p, deliver: imbot.SendTurnVoice}
}

func (*sendVoiceTool) Name() string { return "send_voice" }

func (t *sendVoiceTool) Description() string {
	return prompt.T(t.p.settings().lang, "prompt.voice.send.desc",
		"把一句自然口语合成为语音发出去。只写说出口的话，不要写动作、旁白、表情符号或 markdown；代码、链接和长说明请直接用文字。")
}

func (t *sendVoiceTool) Schema() json.RawMessage {
	return json.RawMessage(prompt.T(t.p.settings().lang, "prompt.voice.send.schema",
		`{"type":"object","properties":{"text":{"type":"string","description":"嘴里说出口的自然口语，不含【】动作描写、emoji 或 markdown"}},"required":["text"]}`))
}

// spokenText 剥掉【...】动作描写与首尾空白，把换行压成空格。遇到未闭合的【
// 或落单的】时返回错误提示，不拿半句旁白去合成。
func spokenText(raw, lang string) (string, error) {
	var b strings.Builder
	rest := raw
	for {
		start := strings.Index(rest, "【")
		closeIdx := strings.Index(rest, "】")
		if closeIdx >= 0 && (start < 0 || closeIdx < start) {
			return "", errors.New(prompt.T(lang, "prompt.voice.bad_action_close",
				"口播文本里有多余的】，请只保留嘴里说出口的话，动作描写请写到文字回复里。"))
		}
		if start < 0 {
			b.WriteString(rest)
			break
		}
		end := strings.Index(rest[start+len("【"):], "】")
		if end < 0 {
			return "", errors.New(prompt.T(lang, "prompt.voice.unclosed_action",
				"口播文本里有未闭合的【，无法分辨哪句是动作哪句是说话，请去掉动作描写后重试。"))
		}
		b.WriteString(rest[:start])
		rest = rest[start+len("【")+end+len("】"):]
	}
	text := strings.Join(strings.Fields(b.String()), " ")
	if text == "" {
		return "", errors.New(prompt.T(lang, "prompt.voice.empty_text",
			"去掉动作描写后没有可说的口播内容，未发送。请只写嘴里说出口的话；如果没有要说的，直接用文字回复。"))
	}
	return text, nil
}

func (t *sendVoiceTool) Execute(ctx context.Context, raw json.RawMessage) (string, error) {
	s := t.p.settings()
	var a struct {
		Text string `json:"text"`
	}
	if err := json.Unmarshal(raw, &a); err != nil {
		return "", plugin.BadArgs(s.lang, err)
	}
	text, err := spokenText(a.Text, s.lang)
	if err != nil {
		return "", err
	}
	n := utf8.RuneCountInString(text)
	if n > s.maxChars {
		return "", errors.New(prompt.Tf(s.lang, "prompt.voice.too_long",
			"这条口播有 %d 字，超过单条语音 %d 字的上限，未发送。请缩短成一口气能说完的话，或改用文字回复。", n, s.maxChars))
	}
	if s.synth == nil {
		return "", errors.New(prompt.T(s.lang, "prompt.voice.unavailable",
			"语音服务未启用或未配置完整，请改用文字回复，不要重试发送语音。"))
	}

	sid := plugin.SessionIDFrom(ctx)
	if !t.p.reserveTurn(sid, s.maxPerTurn) {
		return "", errors.New(prompt.Tf(s.lang, "prompt.voice.turn_limit",
			"本轮语音已达最多 %d 条的上限，未发送，请勿重试。剩下的内容请直接用文字说完。", s.maxPerTurn))
	}
	count := false
	defer func() { t.p.releaseTurn(sid, count) }()

	data, err := s.synth(ctx, text)
	if err != nil {
		switch {
		case errors.Is(err, plugin.ErrSpeechUnavailable):
			return "", errors.New(prompt.T(s.lang, "prompt.voice.unavailable",
				"语音服务未启用或未配置完整，请改用文字回复，不要重试发送语音。"))
		case errors.Is(err, plugin.ErrBudgetExceeded):
			return "", errors.New(prompt.T(s.lang, "prompt.voice.budget",
				"本月预算已达上限，语音未合成。请勿重试，请直接改用文字回复。"))
		default:
			i18n.Logf(s.lang, "log.voice.tts_failed", "voice: 语音合成失败（%d 字）: %v", n, err)
			return "", errors.New(prompt.T(s.lang, "prompt.voice.tts_failed",
				"语音合成失败，未发送。请改用文字回复，或稍后再试。"))
		}
	}

	f := llm.FilePart{Name: "voice.mp3", MediaType: "audio/mpeg", Size: len(data), Data: data}
	recorded := false
	if attach := plugin.ReplyAudioFrom(ctx); attach != nil {
		if err := attach(f); err != nil {
			i18n.Logf(s.lang, "log.voice.record_failed", "voice: 语音记入会话失败: %v", err)
		} else {
			recorded = true
		}
	}

	deliver := t.deliver
	if deliver == nil {
		deliver = imbot.SendTurnVoice
	}
	err = deliver(ctx, f)
	unknown := errors.Is(err, imbot.ErrMediaDeliveryUnknown)
	saved := !unknown && recorded && errors.Is(err, imbot.ErrNoMediaChannel)
	count = recorded || err == nil || unknown

	switch {
	case err == nil:
		return prompt.T(s.lang, "prompt.voice.sent",
			"语音已经说出去了，对方能听到。最终回复里不要原样重复刚才说出口的内容；如果没有别的要补充，就直接简短收尾或不写正文，并且不要再调用任何工具。"), nil
	case saved:
		return prompt.T(s.lang, "prompt.voice.saved",
			"语音已留在当前网页对话里，对方可以在网页上播放。最终回复里不要原样重复说出口的内容，简短收尾即可，并且不要再调用任何工具。"), nil
	}

	i18n.Logf(s.lang, "log.voice.send_failed", "voice: 语音投递失败（已记入会话=%v）: %v", recorded, err)
	switch {
	case unknown && recorded:
		return "", errors.New(prompt.T(s.lang, "prompt.voice.unknown_recorded",
			"语音可能已送达，但平台没有确认，请勿重复调用重发。语音已留在网页对话中。"))
	case unknown:
		return "", errors.New(prompt.T(s.lang, "prompt.voice.unknown",
			"语音可能已送达，但平台没有确认，请勿重复调用重发。"))
	case errors.Is(err, imbot.ErrMediaUnsupported) && recorded:
		return "", errors.New(prompt.T(s.lang, "prompt.voice.unsupported_recorded",
			"当前通道不支持发送语音，请改用文字回复。语音已留在网页对话里，不会重发成普通文件。"))
	case errors.Is(err, imbot.ErrMediaUnsupported):
		return "", errors.New(prompt.T(s.lang, "prompt.voice.unsupported",
			"当前通道不支持发送语音，请改用文字回复。"))
	case errors.Is(err, imbot.ErrMediaTargetUnavailable):
		return "", errors.New(prompt.T(s.lang, "prompt.voice.target_unavailable",
			"目标语音投递通道当前不可用或无人可收，语音未送达且未回落到来源通道，请勿重试，请改用文字回复。"))
	default:
		return "", errors.New(prompt.T(s.lang, "prompt.voice.failed",
			"语音投递失败，请改用文字回复。"))
	}
}
