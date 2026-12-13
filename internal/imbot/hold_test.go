package imbot

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"wen/internal/availability"
	"wen/internal/llm"
)

// busy 在忙碌公告板上写一条状态，用例结束时撤掉：公告板是进程级的。
func busy(t *testing.T, st availability.State) {
	t.Helper()
	if st.Source == "" {
		st.Source = "agenda"
	}
	availability.Set(st)
	t.Cleanup(func() { availability.Clear(st.Source) })
}

func holdingCore(t *testing.T, rec *turnRecorder, tweak func(*Config)) (*Core, *fakeSender) {
	t.Helper()
	return newCore(t, rec.run, func(cfg *Config) {
		cfg.HoldWhenBusy = true
		cfg.WakeAfter = DefaultWakeAfter
		if tweak != nil {
			tweak(cfg)
		}
	})
}

func TestReleaseAtByLevel(t *testing.T) {
	c, _ := holdingCore(t, newTurnRecorder(), nil)
	now := time.Now()
	until := now.Add(2 * time.Hour)
	cases := []struct {
		name string
		st   availability.State
		want time.Time
	}{
		{"轻忙立即", availability.State{Level: availability.Light, Until: until}, now},
		{"重忙抽空看一眼", availability.State{Level: availability.Heavy, Until: until}, now.Add(heavyHold)},
		{"重忙但快忙完了", availability.State{Level: availability.Heavy, Until: now.Add(time.Minute)}, now.Add(time.Minute)},
		{"不回等到忙完", availability.State{Level: availability.Away, Until: until}, until},
		{"睡着攒一阵被吵醒", availability.State{Level: availability.Away, Until: until, Sleeping: true}, now.Add(DefaultWakeAfter)},
		{"快睡醒了就随之醒", availability.State{Level: availability.Away, Until: now.Add(time.Minute), Sleeping: true}, now.Add(time.Minute)},
	}
	for _, tc := range cases {
		tc.st.Source = "agenda"
		availability.Set(tc.st)
		if got := c.releaseAt(now, now); !got.Equal(tc.want) {
			t.Errorf("%s: releaseAt = %v, want %v", tc.name, got.Sub(now), tc.want.Sub(now))
		}
		availability.Clear("agenda")
	}
	if got := c.releaseAt(now, now); !got.Equal(now) {
		t.Errorf("空闲时不扣：%v", got.Sub(now))
	}

	// 被动回复窗口封顶
	c.cfg.ReplyWindow = 45 * time.Minute
	busy(t, availability.State{Level: availability.Away, Until: until})
	if got := c.releaseAt(now, now); !got.Equal(now.Add(45 * time.Minute)) {
		t.Errorf("应按回复窗口封顶：%v", got.Sub(now))
	}
}

func TestHoldUntilBusyEndsThenOneTurn(t *testing.T) {
	rec := newTurnRecorder()
	c, _ := holdingCore(t, rec, nil)
	busy(t, availability.State{Activity: "开会", Level: availability.Away, Until: time.Now().Add(300 * time.Millisecond)})

	c.Handle(context.Background(), Message{UserID: "u1", Text: "在吗"})
	c.Handle(context.Background(), Message{UserID: "u1", Text: "下班一起吃饭？"})
	rec.expectNone(t, 150*time.Millisecond)
	if got := rec.expect(t); got != "在吗\n下班一起吃饭？" {
		t.Errorf("忙完后扣着的几条应合成一轮：%q", got)
	}
}

func TestHoldReleasedWhenBusyClearsEarly(t *testing.T) {
	rec := newTurnRecorder()
	c, _ := holdingCore(t, rec, nil)
	busy(t, availability.State{Activity: "开会", Level: availability.Away, Until: time.Now().Add(time.Hour)})

	c.Handle(context.Background(), Message{UserID: "u1", Text: "在吗"})
	rec.expectNone(t, 100*time.Millisecond)
	availability.Clear("agenda") // 会提前开完了
	if got := rec.expect(t); got != "在吗" {
		t.Errorf("忙完应立即放行：%q", got)
	}
}

func TestHoldNotAppliedToCommandsOrWhenOff(t *testing.T) {
	rec := newTurnRecorder()
	c, f := holdingCore(t, rec, nil)
	busy(t, availability.State{Activity: "开会", Level: availability.Away, Until: time.Now().Add(time.Hour)})
	c.Handle(context.Background(), Message{UserID: "u1", Text: "/help"})
	if got := f.expect(t); !strings.Contains(got.text, "/new") {
		t.Errorf("命令不该被扣：%q", got.text)
	}

	rec2 := newTurnRecorder()
	off, _ := newCore(t, rec2.run, nil) // 开关默认关
	off.Handle(context.Background(), Message{UserID: "u1", Text: "在吗"})
	if got := rec2.expect(t); got != "在吗" {
		t.Errorf("开关关着时不扣：%q", got)
	}
}

func TestHeldMessagesSurviveRestart(t *testing.T) {
	dir := t.TempDir()
	rec := newTurnRecorder()
	busy(t, availability.State{Activity: "开会", Level: availability.Away, Until: time.Now().Add(time.Hour)})
	c1, _ := holdingCore(t, rec, func(cfg *Config) { cfg.StateDir = dir })
	c1.Handle(context.Background(), Message{UserID: "u1", Text: "在吗"})
	rec.expectNone(t, 100*time.Millisecond)
	c1.Stop()

	availability.Clear("agenda") // 重启期间忙完了
	holdingCore(t, rec, func(cfg *Config) { cfg.StateDir = dir })
	if got := rec.expect(t); got != "在吗" {
		t.Errorf("重启后应把扣着的放出去：%q", got)
	}
}

// 重启时先不放行扣着的消息：agenda 的忙碌状态尚未恢复，Agent 也还没就绪。
// 提前放行会把消息从 held.json 删除，而那一轮失败后不会重新入队。
func TestHeldMessagesWaitForReady(t *testing.T) {
	dir := t.TempDir()
	h := &holder{path: filepath.Join(dir, "held.json"), users: map[string][]heldMsg{}, kick: make(chan struct{}, 1)}
	h.users["u1"] = []heldMsg{{Msg: Message{UserID: "u1", Text: "在吗"}, Arrived: time.Now()}}
	if err := h.saveLocked(); err != nil {
		t.Fatal(err)
	}

	ready := make(chan struct{})
	rec := newTurnRecorder()
	holdingCore(t, rec, func(cfg *Config) {
		cfg.StateDir = dir
		cfg.Ready = ready
	})
	rec.expectNone(t, 150*time.Millisecond)
	if _, err := os.Stat(filepath.Join(dir, "held.json")); err != nil {
		t.Fatalf("未就绪时扣着的消息不该被删除：%v", err)
	}

	close(ready)
	if got := rec.expect(t); got != "在吗" {
		t.Errorf("就绪后应放行扣着的消息：%q", got)
	}
}

func TestHeldTurnKnowsItIsLate(t *testing.T) {
	held := make(chan context.Context, 1)
	c, _ := newCore(t, func(ctx context.Context, _, _ string) (string, error) {
		held <- ctx
		return "嗯", nil
	}, func(cfg *Config) { cfg.HoldWhenBusy = true })
	busy(t, availability.State{Activity: "开会", Level: availability.Away, Until: time.Now().Add(100 * time.Millisecond)})
	c.Handle(context.Background(), Message{UserID: "u1", Text: "在吗"})
	select {
	case ctx := <-held:
		h, ok := ctx.Value(heldKey{}).(heldInfo)
		if !ok || h.activity != "开会" || h.asleep {
			t.Errorf("放行那一轮应带着扣留信息：%+v %v", h, ok)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("等待轮次超时")
	}

	// 注入的那一行：不到一分钟不提，久了说清多久、在忙什么
	msg := Message{heldSince: time.Now().Add(-25 * time.Minute), heldFor: "开会"}
	if got := heldNote(withHeld(context.Background(), msg), ""); !strings.Contains(got, "25 分钟") || !strings.Contains(got, "开会") {
		t.Errorf("heldNote = %q", got)
	}
	msg.heldAsleep = true
	if got := heldNote(withHeld(context.Background(), msg), ""); !strings.Contains(got, "睡着了") {
		t.Errorf("睡着时的说法：%q", got)
	}
	msg.heldSince = time.Now().Add(-10 * time.Second)
	if got := heldNote(withHeld(context.Background(), msg), ""); got != "" {
		t.Errorf("不到一分钟不该提：%q", got)
	}
}

// 通道初始化时 StateDir 往往还不存在：第一条消息就被扣住时也要落得了盘。
func TestHoldCreatesStateDir(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "plugins", "qq_bot")
	rec := newTurnRecorder()
	busy(t, availability.State{Activity: "开会", Level: availability.Away, Until: time.Now().Add(time.Hour)})
	c, _ := holdingCore(t, rec, func(cfg *Config) { cfg.StateDir = dir })
	c.Handle(context.Background(), Message{UserID: "u1", Text: "在吗"})
	rec.expectNone(t, 100*time.Millisecond)
	if _, err := os.Stat(filepath.Join(dir, "held.json")); err != nil {
		t.Fatalf("扣住的消息应已落盘：%v", err)
	}
}

// 存不上盘就不扣：立刻回，免得扣在内存里、一重启就丢了。
func TestHoldFallsThroughWhenUnsavable(t *testing.T) {
	blocker := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(blocker, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	rec := newTurnRecorder()
	busy(t, availability.State{Activity: "开会", Level: availability.Away, Until: time.Now().Add(time.Hour)})
	c, _ := newCore(t, rec.run, func(cfg *Config) {
		cfg.HoldWhenBusy = true
		cfg.StateDir = t.TempDir()
	})
	c.hold.path = filepath.Join(blocker, "held.json") // 父路径是个文件，目录建不出来
	c.Handle(context.Background(), Message{UserID: "u1", Text: "在吗"})
	if got := rec.expect(t); got != "在吗" {
		t.Errorf("存不上盘时应立刻处理：%q", got)
	}
}

// 扣着期间用户被移出白名单（跨过一次重启）：放行时按此刻的白名单再认一次。
func TestHeldMessagesRecheckWhitelist(t *testing.T) {
	dir := t.TempDir()
	rec := newTurnRecorder()
	busy(t, availability.State{Activity: "开会", Level: availability.Away, Until: time.Now().Add(time.Hour)})
	c1, _ := holdingCore(t, rec, func(cfg *Config) { cfg.StateDir = dir })
	c1.Handle(context.Background(), Message{UserID: "u1", Text: "在吗"})
	rec.expectNone(t, 100*time.Millisecond)
	c1.Stop()

	availability.Clear("agenda")
	holdingCore(t, rec, func(cfg *Config) {
		cfg.StateDir = dir
		cfg.Allow = func(string) bool { return false } // 管理员把人移出了白名单
	})
	rec.expectNone(t, 300*time.Millisecond)
	if _, err := os.Stat(filepath.Join(dir, "held.json")); !os.IsNotExist(err) {
		t.Errorf("丢弃后不该再留在盘上：%v", err)
	}
}

func TestHeldMessagePersistsImages(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "held.json")
	h := &holder{path: path, users: map[string][]heldMsg{}, kick: make(chan struct{}, 1)}
	img := llm.ImagePart{MediaType: "image/png", Size: 3, Data: []byte("png")}
	file := llm.FilePart{Name: "报告.txt", MediaType: "text/plain", Size: 5, Data: []byte("hello")}
	h.users["u1"] = []heldMsg{{Msg: Message{UserID: "u1", Text: "看图", Images: []llm.ImagePart{img}, Files: []llm.FilePart{file}}}}
	if err := h.saveLocked(); err != nil {
		t.Fatal(err)
	}

	loaded := newHolder(dir)
	batch := loaded.users["u1"]
	if len(batch) != 1 || len(batch[0].Msg.Images) != 1 || len(batch[0].Msg.Files) != 1 {
		t.Fatalf("held batch = %+v", batch)
	}
	if string(batch[0].Msg.Images[0].Data) != "png" || batch[0].Msg.Images[0].MediaType != "image/png" {
		t.Fatalf("held image = %+v", batch[0].Msg.Images[0])
	}
	if string(batch[0].Msg.Files[0].Data) != "hello" || batch[0].Msg.Files[0].Name != "报告.txt" {
		t.Fatalf("held file = %+v", batch[0].Msg.Files[0])
	}
}

func TestRequeuedHeldMessageRetriesAfterQueueDrains(t *testing.T) {
	gate := make(chan struct{})
	var mu sync.Mutex
	runs := 0
	var seen []string
	runTurn := func(_ context.Context, _, input string) (string, error) {
		mu.Lock()
		runs++
		seen = append(seen, input)
		mu.Unlock()
		select {
		case <-gate:
		case <-time.After(2 * time.Second):
		}
		return "收到", nil
	}
	c, _ := newCore(t, runTurn, func(cfg *Config) { cfg.QueueSize = 1 })

	c.Handle(context.Background(), Message{UserID: "u1", Text: "第一轮"})
	for {
		mu.Lock()
		n := runs
		mu.Unlock()
		if n >= 1 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	c.Handle(context.Background(), Message{UserID: "u1", Text: "占住队列"})

	c.hold.mu.Lock()
	c.hold.users["u1"] = []heldMsg{
		{Msg: Message{UserID: "u1", Text: "扣1"}, Arrived: time.Now().Add(-time.Minute)},
		{Msg: Message{UserID: "u1", Text: "扣2"}, Arrived: time.Now().Add(-time.Minute)},
		{Msg: Message{UserID: "u1", Text: "扣3"}, Arrived: time.Now().Add(-time.Minute)},
	}
	c.hold.mu.Unlock()

	c.releaseDue(time.Now())
	c.hold.mu.Lock()
	if got := len(c.hold.users["u1"]); got != 3 {
		c.hold.mu.Unlock()
		t.Fatalf("queue full should requeue all held messages, got %d", got)
	}
	c.hold.mu.Unlock()

	close(gate)
	deadline := time.Now().Add(3 * time.Second)
	for {
		mu.Lock()
		got := append([]string(nil), seen...)
		mu.Unlock()
		for _, input := range got {
			if strings.Contains(input, "扣3") {
				return
			}
		}
		if time.Now().After(deadline) {
			c.hold.mu.Lock()
			left := len(c.hold.users["u1"])
			c.hold.mu.Unlock()
			t.Fatalf("requeued messages never retried, held=%d seen=%v", left, got)
		}
		time.Sleep(20 * time.Millisecond)
	}
}
