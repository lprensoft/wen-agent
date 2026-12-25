package album

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"wen/internal/clock"
	"wen/internal/llm"
	"wen/internal/plugin"
	"wen/internal/session"
)

func setupWithSessionWithClock(t *testing.T, m *clock.Manual, completeImages plugin.CompleteImagesFunc) *albumSessionEnv {
	t.Helper()
	dir := t.TempDir()
	st, err := session.NewStore(filepath.Join(dir, "sessions"))
	check(t, err)
	meta, err := st.Create()
	check(t, err)
	p := New()
	check(t, p.Init(plugin.InitContext{
		StateDir:       filepath.Join(dir, "plugin"),
		Lang:           "zh",
		SessionDir:     filepath.Join(dir, "sessions"),
		Clock:          m,
		ManualTime:     true,
		CompleteImages: completeImages,
	}, map[string]any{"auto_caption": true}))
	t.Cleanup(p.Stop)
	return &albumSessionEnv{p: p, m: m, st: st, sid: meta.ID}
}

// 复审问题 1a：取得执行权瞬间复核后台退避（enforceBackoff=true 即使绕过了 RunBackground 前置检查也跳批）。
func TestRunCaptionBatchRechecksBackoffOnAcquire(t *testing.T) {
	calls := 0
	env := setupWithSession(t, map[string]any{"auto_caption": true}, func(_ context.Context, _ string, _ []llm.ImagePart) (string, error) {
		calls++
		return "说明", nil
	})
	p, s := env.p, env.p.settings()
	put(t, s.root, "a.png", pngData)
	now := env.m.Now()

	// 模拟后台刚检查完退避、还没拿到执行权时手动写失败设置了退避。
	p.setCaptionBackoff(now.Add(captionFailureBackoff))

	if _, _, err := p.runCaptionBatch(context.Background(), s, now, 5, true); !errors.Is(err, errCaptionBackoffSkip) {
		t.Fatalf("background batch must skip at acquisition under backoff, got %v", err)
	}
	if calls != 0 {
		t.Fatalf("model called %d times under acquisition backoff", calls)
	}
	if p.capBusy {
		t.Fatal("skipped batch left capBusy set")
	}
	// 手动主动重试传 enforceBackoff=false，在退避中仍能执行。
	writeCaptionState = save
	okN, _, err := p.runCaptionBatch(context.Background(), s, now, 5, false)
	if err != nil || okN != 1 || calls != 1 {
		t.Fatalf("manual retry during backoff should run: ok=%d calls=%d err=%v", okN, calls, err)
	}
}

// 复审问题 1b：用 channel 精确编排顺序，不赌手动/后台谁先抢到执行权：
// 1) 手动先取得执行权并进入模型回调（只阻塞第一次调用，必持 capBusy）；
// 2) 后台此时进入 RunBackground，必因执行权被占而返回 errCaptionBusy 且不调用模型；
// 3) 放行手动模型返回并触发写盘失败（断言返回 errCaptionWrite），同一临界区写好退避后释放执行权；
// 4) 随后再触发后台到期 tick，断言退避已生效且全程只有手动那一次模型调用。
// 所有等待都有超时兜底、后续意外模型调用直接返回错误，互斥回归时快速报错而不是拖到整体超时。
func TestConcurrentManualFailureNeverFollowedByBackgroundModelCall(t *testing.T) {
	for round := 0; round < 20; round++ {
		var calls atomic.Int32
		modelEntered := make(chan struct{}, 1)
		releaseModel := make(chan struct{})
		var releaseOnce sync.Once
		release := func() { releaseOnce.Do(func() { close(releaseModel) }) }

		env := setupWithSessionWithClock(t, clock.NewManual(testStart), func(_ context.Context, _ string, _ []llm.ImagePart) (string, error) {
			if n := calls.Add(1); n > 1 {
				return "", fmt.Errorf("非预期额外模型调用（第 %d 次）", n)
			}
			modelEntered <- struct{}{}
			select {
			case <-releaseModel:
				return "画面说明", nil
			case <-time.After(5 * time.Second):
				return "", errors.New("模型回调等待放行信号超时（5s）")
			}
		})
		p, s := env.p, env.p.settings()
		put(t, s.root, "a.png", pngData)
		check(t, save(s.captionState, captionBook{Done: map[string]string{}}))
		origWrite := writeCaptionState
		writeCaptionState = func(path string, data any) error {
			if path == s.captions || path == s.captionState {
				return errors.New("disk read-only")
			}
			return origWrite(path, data)
		}
		defer release()

		now := env.m.Now()
		manualErrCh := make(chan error, 1)
		go func() {
			_, _, err := p.runCaptionBatch(context.Background(), s, now, 5, false)
			manualErrCh <- err
		}()

		// 手动已确认在模型回调里（持有执行权），此时后台进入必然只能撞执行权占用。
		recvWithin(t, modelEntered, "手动批次进入模型回调")
		bgBusyCh := make(chan error, 1)
		go func() { bgBusyCh <- p.RunBackground(context.Background(), now) }()
		bgBusyErr := recvWithin(t, bgBusyCh, "后台在手动占锁期间返回执行权忙")
		if !errors.Is(bgBusyErr, errCaptionBusy) {
			release()
			recvWithin(t, manualErrCh, "异常分支等待手动批次收尾")
			t.Fatalf("round %d: background while manual holds capBusy want errCaptionBusy, got %v", round, bgBusyErr)
		}
		if calls.Load() != 1 {
			release()
			recvWithin(t, manualErrCh, "异常分支等待手动批次收尾")
			t.Fatalf("round %d: model called %d times while manual busy", round, calls.Load())
		}

		// 放行手动写盘失败，断言返回的是写失败而非执行权忙，退避已写好。
		release()
		manualErr := recvWithin(t, manualErrCh, "手动批次返回写盘错误")
		writeCaptionState = origWrite
		if !errors.Is(manualErr, errCaptionWrite) || errors.Is(manualErr, errCaptionBusy) {
			t.Fatalf("round %d: manual want errCaptionWrite, got %v", round, manualErr)
		}

		// 手动失败后 1 秒后台再 tick：必须处于退避期且不再调用模型。
		after := now.Add(time.Second)
		if _, active := p.captionBackoffActive(after); !active {
			t.Fatalf("round %d: manual write failure did not arm backoff", round)
		}
		if err := p.RunBackground(context.Background(), after); err != nil {
			t.Fatalf("round %d: background in backoff returned err: %v", round, err)
		}
		if calls.Load() != 1 {
			t.Fatalf("round %d: model called %d times total, want only manual's 1", round, calls.Load())
		}
	}
}

func recvWithin[T any](t *testing.T, ch <-chan T, what string) T {
	t.Helper()
	select {
	case v := <-ch:
		return v
	case <-time.After(5 * time.Second):
		t.Fatalf("等待超时（5s）：%s", what)
		var zero T
		return zero
	}
}

// 复审问题 2：批次开始于 10:00:00，写盘失败发生在 10:05:50，退避必须算到 10:20:50 而不是 10:15:00。
func TestBackoffMeasuredFromFailureMoment(t *testing.T) {
	m := clock.NewManual(testStart) // testStart = 10:00:00
	startTime := testStart
	env := setupWithSessionWithClock(t, m, func(_ context.Context, _ string, _ []llm.ImagePart) (string, error) {
		// 模型调用与写盘阶段推进到 10:05:50 才失败。
		m.Advance(5*time.Minute + 50*time.Second)
		return "生成完成但写盘失败", nil
	})
	p, s := env.p, env.p.settings()
	put(t, s.root, "slow.png", pngData)
	check(t, save(s.captionState, captionBook{Done: map[string]string{}}))
	withBlockedWrites(t, s, true, true)

	err := p.RunBackground(context.Background(), startTime)
	if err == nil || !errors.Is(err, errCaptionWrite) {
		t.Fatalf("want write error from batch, got %v", err)
	}
	wantUntil := testStart.Add(5*time.Minute + 50*time.Second).Add(captionFailureBackoff)
	gotUntil, active := p.captionBackoffActive(testStart)
	if !active || !gotUntil.Equal(wantUntil) {
		t.Fatalf("backoff until = %v (active=%v), want %v (15m from failure 10:05:50)", gotUntil, active, wantUntil)
	}
}
