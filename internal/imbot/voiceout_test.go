package imbot

import (
	"context"
	"errors"
	"sync"
	"testing"

	"wen/internal/llm"
	"wen/internal/plugin"
)

type sentVoice struct {
	userID  string
	replyTo string
	v       llm.FilePart
}

type fakeVoiceSender struct {
	*fakeSender
	mu    sync.Mutex
	voice []sentVoice
	err   error
}

func newFakeVoiceSender() *fakeVoiceSender {
	return &fakeVoiceSender{fakeSender: newFakeSender()}
}

func (f *fakeVoiceSender) SendVoice(_ context.Context, userID, replyTo string, v llm.FilePart) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.voice = append(f.voice, sentVoice{userID: userID, replyTo: replyTo, v: v})
	return f.err
}

func (f *fakeVoiceSender) list() []sentVoice {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]sentVoice(nil), f.voice...)
}

func TestSendTurnVoiceForegroundAndUnsupported(t *testing.T) {
	Declare("voice_front_bot", "VoiceFront")
	sender := newFakeVoiceSender()
	clip := llm.FilePart{Name: "voice.mp3", MediaType: "audio/mpeg", Data: []byte("mp3")}
	c := newNamedImageCore(t, "voice_front_bot", sender, func(ctx context.Context, _, _ string) (string, error) {
		ctx = plugin.WithTurnOrigin(ctx, "voice_front_bot")
		return "done", SendTurnVoice(ctx, clip)
	})
	c.Handle(context.Background(), Message{UserID: "u1", Text: "说句语音", ReplyTo: "m42"})
	sender.fakeSender.expect(t)

	got := sender.list()
	if len(got) != 1 || got[0].userID != "u1" || got[0].replyTo != "m42" || string(got[0].v.Data) != "mp3" {
		t.Fatalf("前台语音被动回复不符: %+v", got)
	}

	// 只实现 Sender 不实现 VoiceSender 的通道报 ErrMediaUnsupported
	plain := newFakeSender()
	cPlain := newNamedImageCore(t, "voice_plain_core", plain, func(context.Context, string, string) (string, error) { return "ok", nil })
	ctxPlain := withTurnMessage(context.Background(), Message{UserID: "u1"})
	if err := cPlain.sendTurnVoice(ctxPlain, clip); !errors.Is(err, ErrMediaUnsupported) {
		t.Fatalf("不支持 VoiceSender 的通道应报 ErrMediaUnsupported，得到 %v", err)
	}
}

func TestSendTurnVoiceWebBackgroundAndRouter(t *testing.T) {
	Declare("voice_bg_src", "VoiceBgSrc")
	Declare("voice_bg_dst", "VoiceBgDst")
	sender := newFakeVoiceSender()
	c := newNamedImageCore(t, "voice_bg_src", sender, func(context.Context, string, string) (string, error) { return "ok", nil })

	// Web 前台轮次 origin 为空：返回 ErrNoMediaChannel
	if err := SendTurnVoice(context.Background(), llm.FilePart{Name: "voice.mp3"}); !errors.Is(err, ErrNoMediaChannel) {
		t.Fatalf("Web 前台轮次应报 ErrNoMediaChannel，得到 %v", err)
	}

	// 后台轮次推给绑定用户
	if err := c.Bind("u1", "sess-bg"); err != nil {
		t.Fatal(err)
	}
	bgCtx := plugin.WithSessionID(plugin.WithTurnOrigin(context.Background(), "heartbeat"), "sess-bg")
	if err := SendTurnVoice(bgCtx, llm.FilePart{Name: "voice.mp3", Data: []byte("a")}); err != nil {
		t.Fatalf("后台语音投递失败: %v", err)
	}
	if got := sender.list(); len(got) != 1 || got[0].userID != "u1" || got[0].replyTo != "" {
		t.Fatalf("后台投递收件人不符: %+v", got)
	}

	// 分通道路由到别的通道：不回落来源通道；目标不存在报 ErrMediaTargetUnavailable
	dstSender := newFakeVoiceSender()
	dst := newNamedImageCore(t, "voice_bg_dst", dstSender, func(context.Context, string, string) (string, error) { return "ok", nil })
	if err := dst.Bind("u2", "sess-bg"); err != nil {
		t.Fatal(err)
	}
	beforeSrc := len(sender.list())
	SetRouter(func(string) string { return "voice_bg_dst" })
	err := SendTurnVoice(bgCtx, llm.FilePart{Name: "voice.mp3", Data: []byte("b")})
	if err != nil {
		t.Fatalf("路由到目标通道投递失败: %v", err)
	}
	if len(dstSender.list()) != 1 || len(sender.list()) != beforeSrc {
		t.Fatalf("路由投递走了错误的通道: src=%d dst=%d", len(sender.list()), len(dstSender.list()))
	}

	SetRouter(func(string) string { return "voice_ghost_channel" })
	err = SendTurnVoice(bgCtx, llm.FilePart{Name: "voice.mp3", Data: []byte("c")})
	if !errors.Is(err, ErrMediaTargetUnavailable) {
		t.Fatalf("路由目标缺失应报 ErrMediaTargetUnavailable，得到 %v", err)
	}
	SetRouter(nil)

	// 送达状态未知原样透传（先停掉另一条通道，避免别的通道成功按多通道规则算成功）
	dst.Stop()
	sender.mu.Lock()
	sender.err = ErrMediaDeliveryUnknown
	sender.mu.Unlock()
	if err := SendTurnVoice(bgCtx, llm.FilePart{Name: "voice.mp3", Data: []byte("d")}); !errors.Is(err, ErrMediaDeliveryUnknown) {
		t.Fatalf("ErrMediaDeliveryUnknown 应透传，得到 %v", err)
	}
}
