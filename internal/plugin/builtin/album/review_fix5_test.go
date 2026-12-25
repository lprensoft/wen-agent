package album

import (
	"context"
	"errors"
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

// 复审问题 1b：手动失败释放执行权与后台获取执行权并发交错，手动收尾完成后不再有后台调用模型。
func TestConcurrentManualFailureNeverFollowedByBackgroundModelCall(t *testing.T) {
	origWrite := writeCaptionState
	t.Cleanup(func() { writeCaptionState = origWrite })

	for round := 0; round < 100; round++ {
		var callsAfterManual atomic.Int32
		var manualFinished atomic.Bool

		m := clock.NewManual(testStart)
		env := setupWithSessionWithClock(t, m, func(_ context.Context, _ string, _ []llm.ImagePart) (string, error) {
			if manualFinished.Load() {
				callsAfterManual.Add(1)
			}
			return "画面说明", nil
		})
		p, s := env.p, env.p.settings()
		put(t, s.root, "a.png", pngData)
		check(t, save(s.captionState, captionBook{Done: map[string]string{}}))
		writeCaptionState = func(path string, data any) error {
			if path == s.captions || path == s.captionState {
				return errors.New("disk read-only")
			}
			return origWrite(path, data)
		}

		now := m.Now()
		start := make(chan struct{})
		var wg sync.WaitGroup
		wg.Add(2)
		go func() {
			defer wg.Done()
			<-start
			_, _, _ = p.runCaptionBatch(context.Background(), s, now, 5, false)
			manualFinished.Store(true)
		}()
		go func() {
			defer wg.Done()
			<-start
			_ = p.RunBackground(context.Background(), now)
		}()
		close(start)
		wg.Wait()
		if callsAfterManual.Load() != 0 {
			t.Fatalf("round %d: %d background model call(s) happened after manual failure finished", round, callsAfterManual.Load())
		}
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
