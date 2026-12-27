package imbot

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"wen/internal/llm"
	"wen/internal/plugin"
	"wen/internal/usage"
)

func reviewOverSkipBudget(t *testing.T) *usage.Budget {
	t.Helper()
	dir := t.TempDir()
	ledger, err := usage.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := ledger.Append(usage.Entry{TS: time.Now(), Kind: usage.KindTurn, Prompt: 20}); err != nil {
		t.Fatal(err)
	}
	s := usage.DefaultSettings()
	s.MonthlyTokens = 10
	s.Over = usage.OverSkipBackground
	return usage.NewBudget(s, ledger, nil, time.Now())
}

// P1-3：默认 skip_background 策略已超支时，真人 IM 语音转写必须按交互身份过预算闸门。
func TestReviewInboundVoiceBudgetGateSeesInteractive(t *testing.T) {
	b := reviewOverSkipBudget(t)
	if _, blocked := b.Blocked(time.Now(), false); !blocked {
		t.Fatal("前置条件：非交互在 skip_background 超支下应被拦")
	}
	if _, blocked := b.Blocked(time.Now(), true); blocked {
		t.Fatal("前置条件：交互在 skip_background 超支下不应被拦")
	}

	inputCh := make(chan string, 1)
	sender := newFakeSender()
	var seq atomic.Int32
	c, err := New(Config{
		PluginName: "voice_budget_review", Sender: sender, StateDir: t.TempDir(),
		Allow: func(string) bool { return true },
		TranscribeAudio: func(ctx context.Context, _ []byte, _ string) (string, error) {
			if !plugin.IsInteractive(ctx) {
				return "", errors.New("not interactive")
			}
			if _, blocked := b.Blocked(time.Now(), plugin.IsInteractive(ctx)); blocked {
				return "", plugin.ErrBudgetExceeded
			}
			return "真人说话", nil
		},
		RunTurn: func(_ context.Context, _, text string) (string, error) {
			inputCh <- text
			return "好", nil
		},
		NewSession: func() (string, error) { return fmt.Sprintf("s%d", seq.Add(1)), nil },
		Sessions:   fakeSessions{},
	})
	if err != nil {
		t.Fatal(err)
	}
	c.Start(context.Background())
	t.Cleanup(c.Stop)

	c.Handle(context.Background(), Message{UserID: "u1", Audio: []llm.FilePart{{Name: "a.oga", Data: []byte("x")}}})
	select {
	case got := <-inputCh:
		if got != "【语音】真人说话" {
			t.Fatalf("交互语音应通过预算并转写，得到 %q", got)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("真人语音被 skip_background 预算误拦")
	}

	// 父 ctx 不被污染：直接调 transcribeItems 后调用方 ctx 仍保持原交互标记。
	parent := context.Background()
	_ = c.transcribeItems(parent, &Message{Audio: []llm.FilePart{{Name: "a.oga", Data: []byte("x")}}})
	if plugin.IsInteractive(parent) {
		t.Fatal("transcribeItems 不应修改调用方父 ctx 的交互标记")
	}
}

// P1-4：带用户文字的语音在 HTTP 失败、空转写时先发本地化说明再处理文字；
// 预算拦截时不另发本地提示，交由模型轮次预算闸门给出统一的超限说明。
func TestReviewVoiceFailureKeepsUserText(t *testing.T) {
	cases := []struct {
		name          string
		tr            func(context.Context, []byte, string) (string, error)
		wantReply     string
		localTextNote bool
	}{
		{"http_fail", func(context.Context, []byte, string) (string, error) { return "", errors.New("http 500") },
			"没能转写成功，先处理你发来的文字", true},
		{"empty_text", func(context.Context, []byte, string) (string, error) { return "   ", nil },
			"没听清这条语音，先处理你发来的文字", true},
		{"budget", func(context.Context, []byte, string) (string, error) { return "", plugin.ErrBudgetExceeded },
			"额度已达上限", false},
	}
	for _, tc := range cases {
		t.Run(tc.name+"_with_caption", func(t *testing.T) {
			runInput := make(chan string, 2)
			c, sender, turns := newVoiceInCore(t, "zh", tc.tr, func(_ context.Context, _, text string) (string, error) {
				runInput <- text
				return "回复", nil
			})
			c.Handle(context.Background(), Message{
				UserID: "u1", Text: "用户附带的问题",
				Audio: []llm.FilePart{{Name: "a.oga", Data: []byte("x")}},
			})
			select {
			case got := <-runInput:
				if got != "用户附带的问题" {
					t.Fatalf("文字轮次正文必须只含用户原文字（Audio 已清、无失败前缀），得到 %q", got)
				}
			case <-time.After(3 * time.Second):
				t.Fatalf("%s 把用户文字吞掉了，未进 RunTurn", tc.name)
			}
			if tc.localTextNote {
				first := sender.expect(t)
				if !strings.Contains(first.text, tc.wantReply) {
					t.Fatalf("语音说明 = %q，期望含 %q", first.text, tc.wantReply)
				}
				if second := sender.expect(t); second.text != "回复" {
					t.Fatalf("第二条应为文字轮次回复: %q", second.text)
				}
			} else {
				// 预算分支不另发本地提示：第一条（也是唯一一条）用户可见消息就是模型轮次回复
				if first := sender.expect(t); first.text != "回复" {
					t.Fatalf("带文字且预算拦截不应先发本地预算提示，第一条却是 %q", first.text)
				}
				time.Sleep(50 * time.Millisecond)
				sender.mu.Lock()
				n := len(sender.sent)
				sender.mu.Unlock()
				if n != 1 {
					t.Fatalf("预算分支不应有多余提示消息，实际消息数 %d", n)
				}
			}
			if turns.Load() != 1 {
				t.Fatalf("RunTurn 调用次数 = %d，期望 1", turns.Load())
			}
		})
		t.Run(tc.name+"_pure_voice", func(t *testing.T) {
			c, sender, turns := newVoiceInCore(t, "zh", tc.tr, func(_ context.Context, _, text string) (string, error) {
				return text, nil
			})
			c.Handle(context.Background(), Message{
				UserID: "u1",
				Audio:  []llm.FilePart{{Name: "a.oga", Data: []byte("x")}},
			})
			notice := sender.expect(t)
			pureWant := tc.wantReply
			if tc.name == "http_fail" {
				pureWant = "没能转写成功"
			} else if tc.name == "empty_text" {
				pureWant = "没听清这条语音"
			}
			if !strings.Contains(notice.text, pureWant) {
				t.Fatalf("纯语音回执 = %q，期望含 %q", notice.text, pureWant)
			}
			time.Sleep(50 * time.Millisecond)
			if turns.Load() != 0 {
				t.Fatalf("纯语音失败/空转写/预算不应进 RunTurn，实际 %d 次", turns.Load())
			}
		})
	}
}

// P2-2：部分失败保留成功片段；每段独立超时 ctx；畸形空字节稳健处理；预算中断不烧后续段。
func TestReviewVoicePartialFailureAndPerItemTimeout(t *testing.T) {
	var calls int
	var secondCtx context.Context
	c, _, _ := newVoiceInCore(t, "zh", func(ctx context.Context, _ []byte, name string) (string, error) {
		calls++
		switch name {
		case "one.oga":
			return "第一段话", nil
		case "two.oga":
			secondCtx = ctx
			if err := ctx.Err(); err != nil {
				t.Fatalf("第二段开始时不应因第一段结束而取消: %v", err)
			}
			return "", errors.New("segment 2 boom")
		}
		return "", nil
	}, func(_ context.Context, _, text string) (string, error) { return text, nil })

	msg := Message{Text: "附带文字", Audio: []llm.FilePart{
		{Name: "one.oga", Data: []byte("a")},
		{Name: "zero.oga", Data: nil}, // 空字节畸形片段：不调用转写、不 panic
		{Name: "two.oga", Data: []byte("b")},
	}}
	if !c.transcribeItems(context.Background(), &msg) {
		t.Fatal("已有成功片段时应继续进入文字轮次")
	}
	if calls != 2 {
		t.Fatalf("转写调用次数 = %d，期望 2（空字节跳过）", calls)
	}
	want := "附带文字\n【语音】第一段话"
	if msg.Text != want || len(msg.Audio) != 0 {
		t.Fatalf("部分失败正文合并结果 = %q, Audio=%d", msg.Text, len(msg.Audio))
	}
	if secondCtx == nil {
		t.Fatal("未调用第二段")
	}

	// 预算错误发生在第二段：已转出的第一段保留，预算提示发一次，不请求第三段。
	var callN int
	c2, sender, _ := newVoiceInCore(t, "zh", func(context.Context, []byte, string) (string, error) {
		callN++
		if callN == 1 {
			return "第一句成功", nil
		}
		return "", plugin.ErrBudgetExceeded
	}, nil)
	msg2 := Message{Audio: []llm.FilePart{
		{Name: "a.oga", Data: []byte("1")}, {Name: "b.oga", Data: []byte("2")}, {Name: "c.oga", Data: []byte("3")},
	}}
	if !c2.transcribeItems(context.Background(), &msg2) {
		t.Fatal("已有成功转写文本时预算中断后应继续处理")
	}
	if callN != 2 {
		t.Fatalf("预算超限后应停止后续片段请求，实际调用 %d 次", callN)
	}
	if !strings.Contains(msg2.Text, "【语音】第一句成功") {
		t.Fatalf("预算中断前成功的片段不应丢弃: %q", msg2.Text)
	}
	if n := sender.expect(t); !strings.Contains(n.text, "额度已达上限") {
		t.Fatalf("预算提示未发: %q", n.text)
	}
}

// P2-2：合并窗口的 Audio 条数与总字节预算拆批。
func TestReviewSplitByMediaBudgetCountsAudio(t *testing.T) {
	var msgs []Message
	for i := 0; i < 6; i++ {
		msgs = append(msgs, Message{UserID: "u1", Text: "x", Audio: []llm.FilePart{{Name: "a.oga", Data: []byte("x")}}})
	}
	groups := splitByMediaBudget(msgs)
	if len(groups) != 2 {
		t.Fatalf("6 段语音按 MaxFiles=4 应拆成 2 组，得到 %d", len(groups))
	}
	if len(mergeMessages(groups[0]).Audio) != 4 || len(mergeMessages(groups[1]).Audio) != 2 {
		t.Fatal("合并组内 Audio 条数不符")
	}

	shared := make([]byte, 11<<20) // 复用底层缓冲：单段 11MB，四段超 40 MB 总预算
	var bigMsgs []Message
	for i := 0; i < 4; i++ {
		bigMsgs = append(bigMsgs, Message{UserID: "u1", Audio: []llm.FilePart{{Name: "b.oga", Data: shared, Size: len(shared)}}})
	}
	bigGroups := splitByMediaBudget(bigMsgs)
	if len(bigGroups) != 2 || len(bigGroups[0]) != 3 || len(bigGroups[1]) != 1 {
		t.Fatalf("总字节超 40 MB 应按 3+1 拆批，得到 %v", bigGroups)
	}
}

// P1-5：忙时扣留 held.json 保存 Audio 字节、msg 内无重复元数据、0600，重启后恢复并正常转写。
func TestReviewHeldVoicePersistsAcrossRestartAndReleases(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "held.json")
	h := &holder{path: path, users: map[string][]heldMsg{}, kick: make(chan struct{}, 1)}
	audioBytes := []byte("restart-oga-bytes")
	h.users["u1"] = []heldMsg{{
		Msg: Message{UserID: "u1", Audio: []llm.FilePart{{Name: "voice.oga", MediaType: "audio/ogg", Size: len(audioBytes), Data: audioBytes}}},
	}}
	if err := h.saveLocked(); err != nil {
		t.Fatal(err)
	}

	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string][]struct {
		Msg   map[string]json.RawMessage `json:"msg"`
		Audio []struct {
			Name string `json:"name"`
			Data []byte `json:"data"`
		} `json:"audio"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil || len(doc["u1"]) != 1 {
		t.Fatalf("held.json 结构不符: %v %s", err, raw)
	}
	entry := doc["u1"][0]
	if _, ok := entry.Msg["Audio"]; ok {
		t.Fatalf("held.json 的 msg 内不应重复出现 Audio 字段: %s", raw)
	}
	if len(entry.Audio) != 1 || string(entry.Audio[0].Data) != string(audioBytes) {
		t.Fatalf("held.json 的 audio 暂存字节缺失: %s", raw)
	}
	if fi, err := os.Stat(path); err == nil {
		if runtime.GOOS != "windows" && fi.Mode().Perm() != 0o600 {
			t.Fatalf("held.json 权限应为 0600，得到 %v", fi.Mode())
		}
	} else {
		t.Fatal(err)
	}

	// 模拟进程重启：新建 Core 时 newHolder 从同一 StateDir 恢复扣留批次，随后放行转写。
	loaded := newHolder(dir)
	if got := loaded.users["u1"]; len(got) != 1 || len(got[0].Msg.Audio) != 1 || string(got[0].Msg.Audio[0].Data) != string(audioBytes) {
		t.Fatalf("newHolder 未恢复 Audio 字节: %+v", got)
	}

	runInput := make(chan string, 1)
	var seq atomic.Int32
	c, err := New(Config{
		PluginName: "held_voice_review", Sender: newFakeSender(), StateDir: dir, Lang: "zh",
		TurnTimeout:  5 * time.Second,
		Allow:        func(string) bool { return true },
		HoldWhenBusy: false, // 开关已关，重启后的残留批次立即放行（与 releaseDue 语义一致）
		TranscribeAudio: func(_ context.Context, data []byte, _ string) (string, error) {
			if string(data) != string(audioBytes) {
				return "", fmt.Errorf("字节恢复不符: %q", data)
			}
			return "重启后说出来的话", nil
		},
		RunTurn:    func(_ context.Context, _, text string) (string, error) { runInput <- text; return "收到", nil },
		NewSession: func() (string, error) { return fmt.Sprintf("s%d", seq.Add(1)), nil },
		Sessions:   fakeSessions{},
	})
	if err != nil {
		t.Fatal(err)
	}
	c.Start(context.Background())
	t.Cleanup(c.Stop)

	if next := c.releaseDue(time.Now()); !next.IsZero() {
		t.Fatalf("应立即放行，next=%v", next)
	}
	select {
	case got := <-runInput:
		if got != "【语音】重启后说出来的话" {
			t.Fatalf("重启放行后的转写正文不符: %q", got)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("重启后扣留语音未被转写进 RunTurn")
	}
}

// P1-6：本轮 send_voice 真实投递成功且模型返回空正文时，不再发 no_reply 占位文本。
func TestReviewChatVoiceDeliveredSuppressesNoReply(t *testing.T) {
	clip := llm.FilePart{Name: "voice.mp3", MediaType: "audio/mpeg", Data: []byte("mp3")}

	// 模拟模型调用 send_voice 成功收到回执后返回空正文：RunTurn 返回 ("", nil)。
	Declare("voice_noreply_a", "VoiceNoReplyA")
	c2Sender := newFakeVoiceSender()
	c2 := newNamedImageCore(t, "voice_noreply_a", c2Sender, func(ctx context.Context, _, _ string) (string, error) {
		ctx = plugin.WithTurnOrigin(ctx, "voice_noreply_a")
		_ = SendTurnVoice(ctx, clip)
		return "", nil
	})
	c2.Handle(context.Background(), Message{UserID: "u1", Text: "用语音说", ReplyTo: "m1"})
	time.Sleep(150 * time.Millisecond)
	if got := c2Sender.list(); len(got) != 1 {
		t.Fatalf("应发出 1 条语音，实际 %d", len(got))
	}
	c2Sender.fakeSender.mu.Lock()
	textCount := len(c2Sender.fakeSender.sent)
	c2Sender.fakeSender.mu.Unlock()
	if textCount != 0 {
		t.Fatalf("语音已成功发出，不应再发 no_reply 文本，实际文本数 %d", textCount)
	}

	// 投递返回 ErrNoMediaChannel（未外发）：不得置位标记，空正文仍给 no_reply 提示
	Declare("voice_noreply_b", "VoiceNoReplyB")
	c3Sender := newFakeVoiceSender()
	c3Sender.mu.Lock()
	c3Sender.err = ErrNoMediaChannel
	c3Sender.mu.Unlock()
	c3 := newNamedImageCore(t, "voice_noreply_b", c3Sender, func(ctx context.Context, _, _ string) (string, error) {
		ctx = plugin.WithTurnOrigin(ctx, "voice_noreply_b")
		_ = SendTurnVoice(ctx, clip)
		return "", nil
	})
	c3.Handle(context.Background(), Message{UserID: "u1", Text: "用语音说", ReplyTo: "m2"})
	gotMsg := c3Sender.fakeSender.expect(t)
	if !strings.Contains(gotMsg.text, "本轮没有文本回复") {
		t.Fatalf("未真实外发时不应吞掉 no_reply 提示，得到 %q", gotMsg.text)
	}

	// 普通发送错误（如平台 500）同样不置位：空正文仍给 no_reply 提示
	Declare("voice_noreply_c", "VoiceNoReplyC")
	c4Sender := newFakeVoiceSender()
	c4Sender.mu.Lock()
	c4Sender.err = errors.New("platform 500")
	c4Sender.mu.Unlock()
	c4 := newNamedImageCore(t, "voice_noreply_c", c4Sender, func(ctx context.Context, _, _ string) (string, error) {
		ctx = plugin.WithTurnOrigin(ctx, "voice_noreply_c")
		_ = SendTurnVoice(ctx, clip)
		return "", nil
	})
	c4.Handle(context.Background(), Message{UserID: "u1", Text: "用语音说", ReplyTo: "m3"})
	if msg := c4Sender.fakeSender.expect(t); !strings.Contains(msg.text, "本轮没有文本回复") {
		t.Fatalf("发送失败时不应吞掉 no_reply 提示，得到 %q", msg.text)
	}
}

// 部分片段失败或空转写、但已有片段成功时：只发一条轻提示，不中断后续 RunTurn。
func TestReviewVoicePartialFailureSendsSingleLightNotice(t *testing.T) {
	runInput := make(chan string, 1)
	c, sender, turns := newVoiceInCore(t, "zh", func(_ context.Context, _ []byte, name string) (string, error) {
		switch name {
		case "ok.oga":
			return "前半句听清了", nil
		case "bad.oga":
			return "", errors.New("http 500")
		default:
			return "", nil // 空转写片段
		}
	}, func(_ context.Context, _, text string) (string, error) {
		runInput <- text
		return "按听到的回复", nil
	})
	c.Handle(context.Background(), Message{
		UserID: "u1", Text: "补充",
		Audio: []llm.FilePart{
			{Name: "ok.oga", Data: []byte("1")},
			{Name: "bad.oga", Data: []byte("2")},
			{Name: "empty.oga", Data: []byte("3")},
		},
	})
	select {
	case got := <-runInput:
		if got != "补充\n【语音】前半句听清了" {
			t.Fatalf("RunTurn 正文应保留成功片段与文字: %q", got)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("部分失败不应打断后续 RunTurn")
	}
	first := sender.expect(t)
	second := sender.expect(t)
	if first.text != "有几段语音没能转出来，先按听到的内容回复。" || second.text != "按听到的回复" {
		t.Fatalf("应先一条轻提示再正常回复，得到 %q 与 %q", first.text, second.text)
	}
	time.Sleep(50 * time.Millisecond)
	sender.mu.Lock()
	n := len(sender.sent)
	sender.mu.Unlock()
	if n != 2 || turns.Load() != 1 {
		t.Fatalf("轻提示只应发一条、RunTurn 只应一次: sent=%d turns=%d", n, turns.Load())
	}

	// 预算分支即使另有成功片段也不发部分轻提示（纯语音只保留那一条预算提示）。
	c2, sender2, _ := newVoiceInCore(t, "zh", func(_ context.Context, _ []byte, name string) (string, error) {
		if name == "a.oga" {
			return "成功段", nil
		}
		return "", plugin.ErrBudgetExceeded
	}, func(_ context.Context, _, text string) (string, error) { return text, nil })
	msg := Message{Audio: []llm.FilePart{{Name: "a.oga", Data: []byte("1")}, {Name: "b.oga", Data: []byte("2")}}}
	if !c2.transcribeItems(context.Background(), &msg) {
		t.Fatal("预算前有成功片段时应继续处理已转出的内容")
	}
	if n := sender2.expect(t); !strings.Contains(n.text, "额度已达上限") {
		t.Fatalf("预算前已成功片段时仍应发一条预算提示: %q", n.text)
	}
	sender2.mu.Lock()
	extra := len(sender2.sent)
	sender2.mu.Unlock()
	if extra != 1 {
		t.Fatalf("预算分支不应叠加部分失败轻提示，消息数 %d", extra)
	}
}

// OverBlockAll 超支下，带文字的语音不在本地先发预算提示，模型轮次预算闸门给出唯一准确的超限说明；
// 纯语音（不会跑文字轮次）仍由本地预算提示交代。这里用真实 usage.Budget 与 chat 的 WithInteractive 端到端验证。
func TestReviewVoiceOverBlockAllSingleBudgetNotice(t *testing.T) {
	ledger, err := usage.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := ledger.Append(usage.Entry{TS: time.Now(), Kind: usage.KindTurn, Prompt: 20}); err != nil {
		t.Fatal(err)
	}
	s := usage.DefaultSettings()
	s.MonthlyTokens = 10
	s.Over = usage.OverBlockAll
	b := usage.NewBudget(s, ledger, nil, time.Now())

	budgetMsg := "本月用量已达上限（已用 20 / 上限 10 tokens），请在设置里调整预算或等待下月"
	runErr := fmt.Errorf("%w: %s", plugin.ErrBudgetExceeded, budgetMsg)
	sender := newFakeSender()
	var runs atomic.Int32
	var seq atomic.Int32
	c, err := New(Config{
		PluginName: "block_all_review", Sender: sender, StateDir: t.TempDir(), Lang: "zh",
		TurnTimeout: 5 * time.Second,
		Allow:       func(string) bool { return true },
		TranscribeAudio: func(ctx context.Context, _ []byte, _ string) (string, error) {
			if _, blocked := b.Blocked(time.Now(), plugin.IsInteractive(ctx)); blocked {
				return "", runErr
			}
			return "不该转出", nil
		},
		RunTurn: func(ctx context.Context, _, text string) (string, error) {
			runs.Add(1)
			// chat 已在轮次入口打 WithInteractive；block_all 对前台也拦
			if _, blocked := b.Blocked(time.Now(), plugin.IsInteractive(ctx)); blocked {
				return "", errors.New(budgetMsg)
			}
			return "ok", nil
		},
		NewSession: func() (string, error) { return fmt.Sprintf("s%d", seq.Add(1)), nil },
		Sessions:   fakeSessions{},
	})
	if err != nil {
		t.Fatal(err)
	}
	c.Start(context.Background())
	t.Cleanup(c.Stop)

	// 1. 带文字：只发一条文字轮次的预算超限说明，不夹「也可以打字告诉我」的本地提示
	c.Handle(context.Background(), Message{
		UserID: "u1", Text: "用户文字", Audio: []llm.FilePart{{Name: "a.oga", Data: []byte("x")}},
	})
	only := sender.expect(t)
	if !strings.Contains(only.text, "本月用量已达上限") || strings.Contains(only.text, "也可以打字告诉我") {
		t.Fatalf("OverBlockAll 应只给统一预算说明: %q", only.text)
	}
	time.Sleep(60 * time.Millisecond)
	sender.mu.Lock()
	sentCount := len(sender.sent)
	sender.mu.Unlock()
	if sentCount != 1 || runs.Load() != 1 {
		t.Fatalf("OverBlockAll 带文字预算提示应恰好 1 条且只跑 1 次轮次: sent=%d runs=%d", sentCount, runs.Load())
	}

	// 2. 纯语音：没有文字轮次可报，仍发本地预算提示一次、不进 RunTurn
	c.Handle(context.Background(), Message{
		UserID: "u1", Audio: []llm.FilePart{{Name: "b.oga", Data: []byte("y")}},
	})
	pureNotice := sender.expect(t)
	if !strings.Contains(pureNotice.text, "额度已达上限") {
		t.Fatalf("纯语音预算提示应保留: %q", pureNotice.text)
	}
	time.Sleep(60 * time.Millisecond)
	if runs.Load() != 1 {
		t.Fatalf("纯语音预算拦截不应进入模型轮次，runs=%d", runs.Load())
	}
}
