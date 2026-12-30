package plugin

import (
	"context"
	"errors"
)

// 语音合成与语音转写是通用核心机制：配置在核心一侧（models.json 的 speech 段），
// 插件只拿到闭包，不知道服务商是谁，也不各自保存一份密钥。

// ErrSpeechUnavailable 表示当前没有启用对应的语音服务或必填配置不完整。
// 它是默认关闭下的常态而不是故障，插件据此向模型说明并降级到文字。
var ErrSpeechUnavailable = errors.New("speech service is not enabled")

// SynthesizeSpeechFunc 把一段口播文字合成为 MP3 音频字节。
// 见 InitContext.SynthesizeSpeech。
type SynthesizeSpeechFunc func(ctx context.Context, text string) ([]byte, error)

// TranscribeAudioFunc 把一段音频字节转写成文字，filename 用于保留真实扩展名。
// 见 InitContext.TranscribeAudio。
type TranscribeAudioFunc func(ctx context.Context, data []byte, filename string) (string, error)
