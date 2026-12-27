package imbot

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"wen/internal/llm"
	"wen/internal/plugin"
)

func newVoiceInCore(t *testing.T, lang string, tr func(context.Context, []byte, string) (string, error), runTurn func(ctx context.Context, sid, text string) (string, error)) (*Core, *fakeSender, *atomic.Int32) {
	t.Helper()
	sender := newFakeSender()
	var seq atomic.Int32
	var turns atomic.Int32
	wrappedTurn := func(ctx context.Context, sid, text string) (string, error) {
		turns.Add(1)
		return runTurn(ctx, sid, text)
	}
	c, err := New(Config{
		PluginName:      "voice_in_test",
		Sender:          sender,
		StateDir:        t.TempDir(),
		Lang:            lang,
		Allow:           func(string) bool { return true },
		RunTurn:         wrappedTurn,
		NewSession:      func() (string, error) { return fmt.Sprintf("s%d", seq.Add(1)), nil },
		Sessions:        fakeSessions{},
		TranscribeAudio: tr,
	})
	if err != nil {
		t.Fatal(err)
	}
	c.Start(context.Background())
	t.Cleanup(c.Stop)
	return c, sender, &turns
}

func TestInboundVoiceTranscribeSuccessZh(t *testing.T) {
	inputCh := make(chan string, 1)
	c, sender, _ := newVoiceInCore(t, "zh", func(_ context.Context, data []byte, name string) (string, error) {
		if string(data) != "ogg" || name != "voice.oga" {
			t.Errorf("转写入参不符: %q %q", data, name)
		}
		return "今天好累", nil
	}, func(ctx context.Context, _, text string) (string, error) {
		m, ok := turnMessageFrom(ctx)
		if ok && len(m.Audio) != 0 {
			t.Errorf("进入模型轮次时 Audio 应已清空: %+v", m)
		}
		inputCh <- text
		return "收到啦", nil
	})
	c.Handle(context.Background(), Message{
		UserID: "u1", Text: "补充一句",
		Audio: []llm.FilePart{{Name: "voice.oga", Data: []byte("ogg")}},
	})
	select {
	case text := <-inputCh:
		if text != "补充一句\n【语音】今天好累" {
			t.Fatalf("拼入正文的转写文本不符: %q", text)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("等待语音轮次超时")
	}
	if got := sender.expect(t); got.text != "收到啦" {
		t.Fatalf("回复不符: %+v", got)
	}
}

func TestInboundVoiceTranscribeEnglishNoChinesePrefix(t *testing.T) {
	inputCh := make(chan string, 1)
	c, _, _ := newVoiceInCore(t, "en", func(context.Context, []byte, string) (string, error) {
		return "good morning", nil
	}, func(_ context.Context, _, text string) (string, error) {
		inputCh <- text
		return "morning", nil
	})
	c.Handle(context.Background(), Message{
		UserID: "u1",
		Audio:  []llm.FilePart{{Name: "voice.oga", Data: []byte("ogg")}},
	})
	select {
	case text := <-inputCh:
		if text != "[Voice] good morning" || strings.ContainsAny(text, "【】") || strings.Contains(text, "语音") {
			t.Fatalf("英文语音前缀必须本地化且无汉字: %q", text)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("等待英文语音轮次超时")
	}
}

func TestInboundVoiceEmptyFailUnavailableAndBudget(t *testing.T) {
	budgetErr := fmt.Errorf("本月额度已用完: %w", plugin.ErrBudgetExceeded)
	cases := []struct {
		name      string
		lang      string
		tr        func(context.Context, []byte, string) (string, error)
		wantReply string
	}{
		{"empty_zh", "zh", func(context.Context, []byte, string) (string, error) { return "  ", nil },
			"没听清这条语音"},
		{"fail_zh", "zh", func(context.Context, []byte, string) (string, error) { return "", errors.New("http 500") },
			"没能转写成功"},
		{"unavailable_zh", "zh", func(context.Context, []byte, string) (string, error) {
			return "", fmt.Errorf("wrap: %w", plugin.ErrSpeechUnavailable)
		},
			"暂不支持语音消息"},
		{"budget", "zh", func(context.Context, []byte, string) (string, error) { return "", budgetErr },
			"额度已达上限"},
		{"budget_en", "en", func(context.Context, []byte, string) (string, error) { return "", plugin.ErrBudgetExceeded },
			"budget limit"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c, sender, turns := newVoiceInCore(t, tc.lang, tc.tr, func(_ context.Context, _, text string) (string, error) {
				return text, nil
			})
			c.Handle(context.Background(), Message{
				UserID: "u1",
				Audio:  []llm.FilePart{{Name: "a.oga", Data: []byte("x")}},
			})
			got := sender.expect(t)
			if !strings.Contains(got.text, tc.wantReply) {
				t.Fatalf("回执 = %q，期望含 %q", got.text, tc.wantReply)
			}
			time.Sleep(30 * time.Millisecond)
			if turns.Load() != 0 {
				t.Fatalf("空转写/失败/未启用/预算拦截都不得进入模型轮次，实际进了 %d 次", turns.Load())
			}
		})
	}
}
