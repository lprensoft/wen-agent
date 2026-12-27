package plugin

import (
	"context"

	"wen/internal/llm"
)

// 本轮回复里附带的语音。工具把语音合成了以后调用它，由核心落盘、记进会话，
// 并在前台界面轮次里经 SSE 推给界面。与 ReplyMedia 同形：核心装回调，插件调用。

// ReplyAudioFunc 把一段要随本轮回复发出的语音交给核心。f.Data 必须有值：
// 先合成、再登记，核心负责落盘，调用方不需要自己存。
type ReplyAudioFunc func(audio llm.FilePart) error

type replyAudioKey struct{}

// WithReplyAudio 为本轮安装出站语音回调；不安装时 ReplyAudioFrom 返回 nil，
// 插件应把它当成「没有界面可记」降级，而不是失败。
func WithReplyAudio(ctx context.Context, fn ReplyAudioFunc) context.Context {
	return context.WithValue(ctx, replyAudioKey{}, fn)
}

// ReplyAudioFrom 取出本轮的出站语音回调，未安装返回 nil。
func ReplyAudioFrom(ctx context.Context) ReplyAudioFunc {
	if fn, ok := ctx.Value(replyAudioKey{}).(ReplyAudioFunc); ok {
		return fn
	}
	return nil
}
