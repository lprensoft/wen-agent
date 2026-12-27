package main

import (
	"context"
	"errors"
	"testing"

	"wen/internal/agent"
	"wen/internal/config"
	"wen/internal/modelcfg"
	"wen/internal/plugin"
)

func TestSpeechFuncsGateAndProbe(t *testing.T) {
	store, err := modelcfg.NewStore("", "", &config.Config{})
	if err != nil {
		t.Fatal(err)
	}
	synth, transcribe, asrActive := speechFuncs("zh", func() *modelcfg.Store { return store }, func() *agent.Agent { return nil })
	if asrActive() {
		t.Fatal("未配置 ASR 时 asrActive 必须为 false")
	}
	if _, err := synth(context.Background(), "你好"); !errors.Is(err, plugin.ErrSpeechUnavailable) {
		t.Fatalf("TTS 未启用应报 ErrSpeechUnavailable: %v", err)
	}
	if _, err := transcribe(context.Background(), []byte("x"), "a.oga"); !errors.Is(err, plugin.ErrSpeechUnavailable) {
		t.Fatalf("ASR 未启用应报 ErrSpeechUnavailable: %v", err)
	}

	// 填好并开启后，asrActive 立即变 true（每次调用现读配置，无需重启）
	if _, err := store.SetSpeech("zh", modelcfg.Speech{
		ASR: modelcfg.SpeechASR{Enabled: true, Type: "openai_compat", BaseURL: "http://127.0.0.1:9/v1", Model: "whisper"},
	}); err != nil {
		t.Fatal(err)
	}
	if !asrActive() {
		t.Fatal("开启并保存后 asrActive 应立即为 true")
	}
	// agent 尚未就绪时返回 ErrTurnNotStarted 而不是 panic
	if _, err := transcribe(context.Background(), []byte("x"), "a.oga"); !errors.Is(err, plugin.ErrTurnNotStarted) {
		t.Fatalf("agent 未就绪时应降级返回 ErrTurnNotStarted: %v", err)
	}

	// 换地址导致配置不再完整时回到未启用
	if _, err := store.SetSpeech("zh", modelcfg.Speech{
		ASR: modelcfg.SpeechASR{Enabled: true, Type: "openai_compat", BaseURL: "", Model: "whisper"},
	}); err == nil {
		// 开启状态下空地址被校验拒绝，保持上一份有效配置
		if !asrActive() {
			t.Fatal("失败的保存不应让已生效的 ASR 失效")
		}
	}
}
