package agent

import (
	"context"
	"net/url"

	"wen/internal/llm"
	"wen/internal/plugin"
	"wen/internal/usage"
)

// SynthesizeSpeech 过预算闸门后把口播文字交给 TTS 服务合成 MP3。
// openai_compat 只有音频字节、没有 token 用量回传，不虚构入账；openai_chat_audio
// 返回实测 usage 时按 KindHelper 入账（与 ASR 一致），没返回则不记假账。
func (a *Agent) SynthesizeSpeech(ctx context.Context, cfg llm.TTSConfig, text string) ([]byte, error) {
	if err := a.budgetBlocked(ctx, plugin.IsInteractive(ctx), false); err != nil {
		return nil, err
	}
	syn, err := llm.NewSynthesizer(cfg)
	if err != nil {
		return nil, err
	}
	data, u, err := syn.Synthesize(ctx, text)
	if u != nil {
		a.recordUsage(ctx, usage.KindHelper, speechBaseHost(cfg.BaseURL), cfg.Model, u)
	}
	if err != nil {
		return nil, err
	}
	return data, nil
}

// TranscribeAudio 过预算闸门后把语音消息交给 ASR 服务转写。
// 服务端返回了实测 usage 时按 KindHelper 入账；没返回则只花预算不记假账。
func (a *Agent) TranscribeAudio(ctx context.Context, cfg llm.ASRConfig, data []byte, filename string) (string, error) {
	if err := a.budgetBlocked(ctx, plugin.IsInteractive(ctx), false); err != nil {
		return "", err
	}
	tr, err := llm.NewTranscriber(cfg)
	if err != nil {
		return "", err
	}
	text, u, err := tr.Transcribe(ctx, data, filename)
	if u != nil {
		a.recordUsage(ctx, usage.KindHelper, speechBaseHost(cfg.BaseURL), cfg.Model, u)
	}
	if err != nil {
		return "", err
	}
	return text, nil
}

func speechBaseHost(base string) string {
	if u, err := url.Parse(base); err == nil && u.Host != "" {
		return u.Host
	}
	return base
}
