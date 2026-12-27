package main

import (
	"context"

	"wen/internal/agent"
	"wen/internal/modelcfg"
	"wen/internal/plugin"
)

// speechFuncs 把模型配置里的语音服务接成插件可用的闭包，每次调用现读配置，
// 设置页保存即热生效。未启用或配置不完整时返回 ErrSpeechUnavailable；
// 预算闸门与 ASR 用量入账在 Agent 侧方法里统一做。
func speechFuncs(lang string, models func() *modelcfg.Store, agentOf func() *agent.Agent) (
	plugin.SynthesizeSpeechFunc, plugin.TranscribeAudioFunc, func() bool,
) {
	synth := func(ctx context.Context, text string) ([]byte, error) {
		store := models()
		if store == nil {
			return nil, plugin.ErrSpeechUnavailable
		}
		tts := store.Speech().TTS
		if !tts.Active() {
			return nil, plugin.ErrSpeechUnavailable
		}
		a := agentOf()
		if a == nil {
			return nil, plugin.ErrTurnNotStarted
		}
		return a.SynthesizeSpeech(ctx, tts.LLMConfig(lang), text)
	}
	transcribe := func(ctx context.Context, data []byte, filename string) (string, error) {
		store := models()
		if store == nil {
			return "", plugin.ErrSpeechUnavailable
		}
		asr := store.Speech().ASR
		if !asr.Active() {
			return "", plugin.ErrSpeechUnavailable
		}
		a := agentOf()
		if a == nil {
			return "", plugin.ErrTurnNotStarted
		}
		return a.TranscribeAudio(ctx, asr.LLMConfig(lang), data, filename)
	}
	asrActive := func() bool {
		store := models()
		return store != nil && store.Speech().ASR.Active()
	}
	return synth, transcribe, asrActive
}
