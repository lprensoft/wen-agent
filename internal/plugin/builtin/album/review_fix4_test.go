package album

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"wen/internal/llm"
	"wen/internal/plugin"
)

// 复审问题 1：手动生成在 10:01:59 写盘失败并提示已进退避后，后台在 10:02:00 到期不得再调模型。
// 退避统一在 runCaptionBatch 设置，手动与后台共用同一份内存退避。
func TestManualWriteFailureSetsSharedBackoff(t *testing.T) {
	calls := 0
	env := setupWithSession(t, map[string]any{"auto_caption": true}, func(_ context.Context, _ string, _ []llm.ImagePart) (string, error) {
		calls++
		return "正常说明", nil
	})
	p, s := env.p, env.p.settings()
	put(t, s.root, "a.png", pngData)
	put(t, s.root, "b.png", pngData)
	check(t, save(s.captionState, captionBook{Done: map[string]string{}}))
	withBlockedWrites(t, s, true, true)

	// 模拟 10:01:59 的手动生成。
	_ = p.StartAction(context.Background(), captionNow)
	st := waitAlbumAction(t, p, captionNow)
	if st.Status != plugin.ActionError || !strings.Contains(st.Message, "退避") {
		t.Fatalf("manual error message should promise backoff: %+v", st)
	}
	manualCalls := calls
	if manualCalls == 0 {
		t.Fatal("manual batch never reached model before failing to write")
	}
	if _, active := p.captionBackoffActive(env.m.Now()); !active {
		t.Fatal("manual write failure did not set in-memory backoff")
	}

	// 一秒后（10:02:00）后台调度到期，以及随后几秒：零新增模型调用。
	for sec := 1; sec <= 4; sec++ {
		if err := p.RunBackground(context.Background(), env.m.Now().Add(time.Duration(sec)*time.Second)); err != nil {
			t.Fatalf("background tick after manual failure sec=%d returned err: %v", sec, err)
		}
	}
	if calls != manualCalls {
		t.Fatalf("background called model after manual failure backoff: %d -> %d", manualCalls, calls)
	}

	// 故障排除后手动重试成功会顺手清掉内存退避。
	writeCaptionState = save
	_ = p.StartAction(context.Background(), captionNow)
	st2 := waitAlbumAction(t, p, captionNow)
	if st2.Status != plugin.ActionDone {
		t.Fatalf("manual retry after fixing writes failed: %+v", st2)
	}
	if _, active := p.captionBackoffActive(env.m.Now()); active {
		t.Fatal("successful batch did not clear backoff")
	}
}

// 复审问题 2：第一张是坏图、进度文件只读，坏图进度标记写入失败即停批，第二张好图不送给模型。
func TestBadImageProgressWriteFailureStopsBatch(t *testing.T) {
	calls := 0
	env := setupWithSession(t, map[string]any{"auto_caption": true}, func(_ context.Context, _ string, _ []llm.ImagePart) (string, error) {
		calls++
		return "好图的说明", nil
	})
	p, s := env.p, env.p.settings()
	put(t, s.root, "a-bad.png", []byte("corrupted image bytes"))
	put(t, s.root, "b-good.png", pngData)
	check(t, save(s.captionState, captionBook{Done: map[string]string{}}))
	withBlockedWrites(t, s, false, true)

	now := env.m.Now()
	err := p.RunBackground(context.Background(), now)
	if err == nil || !errors.Is(err, errCaptionWrite) {
		t.Fatalf("bad image mark write failure should return errCaptionWrite, got %v", err)
	}
	if calls != 0 {
		t.Fatalf("model called %d times after first bad-image progress write failed", calls)
	}
	book, bErr := p.readCaptionBook(s)
	check(t, bErr)
	if len(book.Done) != 0 {
		t.Fatalf("failed mark write left Done on disk: %+v", book.Done)
	}
	for sec := 1; sec <= 3; sec++ {
		_ = p.RunBackground(context.Background(), now.Add(time.Duration(sec)*time.Second))
	}
	if calls != 0 {
		t.Fatalf("calls grew during backoff: %d", calls)
	}
}

// 复审问题 3：预算耗尽与进度写失败同时发生时 errors.Is 两个都为真（BackgroundWorker 契约不破坏），
// 且界面文案按优先级同时说明预算与写盘两件事。
func TestBudgetAndWriteFailureBothPreserved(t *testing.T) {
	env := setupWithSession(t, map[string]any{"auto_caption": true}, func(_ context.Context, _ string, _ []llm.ImagePart) (string, error) {
		return "", fmt.Errorf("provider quota: %w", plugin.ErrBudgetExceeded)
	})
	p, s := env.p, env.p.settings()
	put(t, s.root, "a.png", pngData)
	check(t, save(s.captionState, captionBook{Done: map[string]string{}}))
	withBlockedWrites(t, s, false, true)

	err := p.RunBackground(context.Background(), env.m.Now())
	if !errors.Is(err, plugin.ErrBudgetExceeded) || !errors.Is(err, errCaptionWrite) {
		t.Fatalf("want both ErrBudgetExceeded and errCaptionWrite in joined error, got %v", err)
	}
	st := p.captionResult("zh", 0, 0, err)
	if st.Status != plugin.ActionError || !strings.Contains(st.Message, "预算") || !strings.Contains(st.Message, "写入失败") {
		t.Fatalf("combined message must state budget and write failure: %+v", st)
	}

	// 纯预算到限仍是单纯预算文案；手动按钮走同一 captionResult 优先级。
	pureBudget := p.captionResult("zh", 0, 0, plugin.ErrBudgetExceeded)
	if strings.Contains(pureBudget.Message, "写入失败") || !strings.Contains(pureBudget.Message, "预算") {
		t.Fatalf("pure budget message polluted: %+v", pureBudget)
	}
	_ = p.StartAction(context.Background(), captionNow)
	manualSt := waitAlbumAction(t, p, captionNow)
	if manualSt.Status != plugin.ActionError || !strings.Contains(manualSt.Message, "预算") || !strings.Contains(manualSt.Message, "写入失败") {
		t.Fatalf("manual combined error message missing priority content: %+v", manualSt)
	}
}
