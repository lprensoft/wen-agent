package album

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"wen/internal/imbot"
	"wen/internal/llm"
	"wen/internal/plugin"
)

func TestDelivery(t *testing.T) {
	for _, tc := range []struct {
		name     string
		delivery error
		want     string
	}{
		{"sent", nil, "已发送"},
		{"local", imbot.ErrNoMediaChannel, "消息通道"},
		{"unknown", imbot.ErrMediaDeliveryUnknown, "请勿重复发送"},
		{"unavailable", imbot.ErrMediaTargetUnavailable, "不可用"},
		{"unsupported", imbot.ErrMediaUnsupported, "不支持"},
		{"platform", errors.New("private platform detail"), "投递失败"},
	} {
		for _, recorded := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/recorded=%t", tc.name, recorded), func(t *testing.T) {
				p, m := setup(t, nil, "food/tea.png")
				ctx := plugin.WithSessionID(context.Background(), "sid")
				attached := false
				ctx = plugin.WithReplyMedia(ctx, func(img llm.ImagePart) error {
					attached = true
					if img.Name != "tea.png" || len(img.Data) == 0 {
						t.Fatal(img)
					}
					if !recorded {
						return errors.New("private attach failure")
					}
					return nil
				})
				tool := p.Tools()[1].(*sendTool)
				tool.deliver = func(ctx context.Context, img llm.ImagePart) error {
					if !attached || img.MediaType != "image/png" {
						t.Fatal("delivery order")
					}
					if tc.delivery == nil {
						return nil
					}
					return fmt.Errorf("private: %w", tc.delivery)
				}
				msg, err := tool.Execute(ctx, []byte(`{"photo":"tea"}`))
				success := tc.delivery == nil || (recorded && tc.delivery == imbot.ErrNoMediaChannel)
				tracked := success || recorded || tc.delivery == imbot.ErrMediaDeliveryUnknown
				if plugin.IsRetryable(err) || (err == nil) != success {
					t.Fatalf("%s, %v", msg, err)
				}
				if err != nil {
					msg = err.Error()
				}
				if strings.Contains(msg, "private") || !strings.Contains(msg, tc.want) {
					t.Fatal(msg)
				}
				if (p.turnSent["sid"] == 1) != tracked {
					t.Fatal(p.turnSent)
				}
				s := p.settings()
				sent, err := load[map[string]sentRecord](s.sent(""))
				check(t, err)
				r := sent["food/tea.png"]
				if (r.SentCount == 1) != tracked || (tracked && !r.LastSentAt.Equal(m.Now())) {
					t.Fatal(sent)
				}
				hist, err := load[[]event](s.history(""))
				check(t, err)
				if (len(hist) == 1) != success {
					t.Fatal(hist)
				}
			})
		}
	}
}

func TestInFlight(t *testing.T) {
	p, _ := setup(t, nil, "x.png", "y.png")
	ctx := conversation("", "one")
	tool := p.Tools()[1].(*sendTool)
	tool.deliver = func(context.Context, llm.ImagePart) error {
		send(t, p, conversation("", "two"), "x", "正在发送")
		send(t, p, ctx, "y", "上限")
		return nil
	}
	if _, err := tool.Execute(ctx, []byte(fmt.Sprintf(`{"photo":"x","note":%q}`, strings.Repeat("字", 61)))); err == nil {
		t.Fatal("long note accepted")
	}
	_, err := tool.Execute(ctx, []byte(fmt.Sprintf(`{"photo":"x","note":%q}`, strings.Repeat("字", 60))))
	check(t, err)
	send(t, p, conversation("", "two"), "x", "冷却")
}

// 网页已经展示，即使 IM 明确拒绝也不能在下一轮重新发送。
func TestRecordedFailureOnce(t *testing.T) {
	p, m := setup(t, map[string]any{"cooldown_days": 0, "max_per_turn": 2}, "one.png")
	ctx := conversation("a", "session")
	tool := p.Tools()[1].(*sendTool)
	tool.deliver = func(context.Context, llm.ImagePart) error { return imbot.ErrMediaUnsupported }
	_, err := tool.Execute(ctx, []byte(`{"photo":"one"}`))
	if err == nil || !strings.Contains(err.Error(), "不支持") || p.turnSent["session"] != 1 {
		t.Fatal(err, p.turnSent)
	}
	send(t, p, ctx, "one", "只能发一次")
	p.OnTurnEnd(ctx, plugin.TurnEndEvent{SessionID: "session"})
	m.Advance(366 * 24 * time.Hour)
	send(t, p, ctx, "one", "只能发一次")
	if p.memSent["a"]["one.png"].SentCount != 1 {
		t.Fatal(p.memSent)
	}
}

func TestFailedRecordStopsHistoryAndKeepsCooldown(t *testing.T) {
	for _, delivery := range []error{nil, imbot.ErrMediaDeliveryUnknown, imbot.ErrMediaTargetUnavailable} {
		t.Run(fmt.Sprint(delivery), func(t *testing.T) {
			p, m := setup(t, nil, "one.png", "other.png")
			s := p.settings()
			ctx := conversation("a", "sid")
			tool := p.Tools()[1].(*sendTool)
			tool.deliver = func(context.Context, llm.ImagePart) error {
				// 在冷却检查后、记账前模拟目录冲突。
				check(t, os.MkdirAll(s.sent("a"), 0700))
				return delivery
			}
			msg, err := tool.Execute(ctx, []byte(`{"photo":"one"}`))
			if (err == nil) != (delivery == nil) {
				t.Fatal(msg, err)
			}
			if err != nil {
				msg = err.Error()
			}
			if !strings.Contains(msg, "保存") {
				t.Fatal(msg)
			}
			if _, err = os.Stat(s.history("a")); !os.IsNotExist(err) {
				t.Fatal("unexpected history", err)
			}
			p.OnTurnEnd(ctx, plugin.TurnEndEvent{SessionID: "sid"})
			send(t, p, ctx, "one", "冷却")
			check(t, os.Remove(s.sent("a")))
			send(t, p, ctx, "one", "冷却")
			// 旧磁盘计数与内存时刻各取较大值。
			check(t, save(s.sent("a"), map[string]sentRecord{"one.png": {SentCount: 7, LastSentAt: m.Now().AddDate(0, 0, -40)}}))
			merged, err := p.readSent(s, "a")
			check(t, err)
			if r := merged["one.png"]; r.SentCount != 7 || !r.LastSentAt.Equal(m.Now()) {
				t.Fatal(r)
			}
			send(t, p, ctx, "one", "冷却")
			check(t, p.EditState(plugin.StateEditRequest{Domain: "a", Section: stateSection, Row: "one.png", Op: "reset"}))
			send(t, p, ctx, "one", "")
			if _, err := os.Stat(s.history("a")); err != nil {
				t.Fatal(err)
			}
		})
	}
}
