package album

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

	"wen/internal/llm"
	"wen/internal/plugin"
)

func withBlockedWrites(t *testing.T, s settings, blockCaptions, blockBook bool) {
	t.Helper()
	orig := writeCaptionState
	writeCaptionState = func(path string, data any) error {
		if (blockCaptions && path == s.captions) || (blockBook && path == s.captionState) {
			return errors.New("simulated read-only or disk full")
		}
		return orig(path, data)
	}
	t.Cleanup(func() { writeCaptionState = orig })
}

// 场景一：进度文件可读但写不进，模型返回错误。连续三个模拟秒内调用次数不再增长。
func TestProgressWriteFailureWithModelErrorBacksOff(t *testing.T) {
	calls := 0
	env := setupWithSession(t, map[string]any{"auto_caption": true}, func(_ context.Context, _ string, _ []llm.ImagePart) (string, error) {
		calls++
		return "", errors.New("provider unavailable")
	})
	s := env.p.settings()
	put(t, s.root, "hot.png", pngData)
	check(t, save(s.captionState, captionBook{Done: map[string]string{}}))
	withBlockedWrites(t, s, false, true)

	now := env.m.Now()
	err := env.p.RunBackground(context.Background(), now)
	if err == nil || !errors.Is(err, errCaptionWrite) {
		t.Fatalf("want errCaptionWrite from batch-end LastRun save, got %v", err)
	}
	firstCalls := calls
	if firstCalls != 1 {
		t.Fatalf("expected 1 model call in first batch, got %d", firstCalls)
	}
	for sec := 1; sec <= 3; sec++ {
		if err := env.p.RunBackground(context.Background(), now.Add(time.Duration(sec)*time.Second)); err != nil {
			t.Fatalf("backoff RunBackground sec=%d err=%v", sec, err)
		}
	}
	if calls != firstCalls {
		t.Fatalf("model calls grew during write-failure backoff: %d -> %d", firstCalls, calls)
	}
}

// 场景二：说明与进度文件均不可写，模型正常返回。第一张写失败即停批，不继续白调用后面四张，
// 且后续三个模拟秒零新增调用。
func TestBothReadOnlyWithModelSuccessStopsBatchAndBacksOff(t *testing.T) {
	calls := 0
	env := setupWithSession(t, map[string]any{"auto_caption": true}, func(_ context.Context, _ string, _ []llm.ImagePart) (string, error) {
		calls++
		return "正常画面说明", nil
	})
	s := env.p.settings()
	for _, name := range []string{"1.png", "2.png", "3.png", "4.png", "5.png"} {
		put(t, s.root, name, pngData)
	}
	check(t, save(s.captionState, captionBook{Done: map[string]string{}}))
	withBlockedWrites(t, s, true, true)

	now := env.m.Now()
	err := env.p.RunBackground(context.Background(), now)
	if err == nil || !errors.Is(err, errCaptionWrite) {
		t.Fatalf("want errCaptionWrite, got %v", err)
	}
	if calls != 1 {
		t.Fatalf("expected batch to abort after first failed save (1 call), got %d", calls)
	}
	for sec := 1; sec <= 3; sec++ {
		if err := env.p.RunBackground(context.Background(), now.Add(time.Duration(sec)*time.Second)); err != nil {
			t.Fatalf("backoff RunBackground sec=%d err=%v", sec, err)
		}
	}
	if calls != 1 {
		t.Fatalf("model calls grew across simulated seconds: %d", calls)
	}

	// Done 未被写入；恢复写入能力并等退避结束后能正常成功并推进 LastRun。
	book, bErr := env.p.readCaptionBook(s)
	check(t, bErr)
	if len(book.Done) != 0 {
		t.Fatalf("failed saves marked Done: %+v", book.Done)
	}
	// 恢复写权限（t.Cleanup 还会兜底恢复一次，不重复操作）：
	// 直接把 writeCaptionState 换回真实实现并跳过退避等恢复验证。
	writeCaptionState = save
	after := now.Add(captionFailureBackoff + time.Second)
	if err := env.p.RunBackground(context.Background(), after); err != nil {
		t.Fatalf("recovery RunBackground failed: %v", err)
	}
	captions, err := load[map[string]string](s.captions)
	check(t, err)
	if len(captions) == 0 {
		t.Fatal("no captions written after recovery")
	}
}

// 复审问题 2：caption_auto.json 已损坏时，清空另一张照片说明必须在任何写入前报错退出，
// 不覆盖损坏的进度文件，也不改动 captions.json；备份恢复后 B 的清空标记仍在且不会再触发模型调用。
func TestClearCaptionDoesNotOverwriteCorruptBook(t *testing.T) {
	calls := 0
	env := setupWithSession(t, map[string]any{"auto_caption": true}, func(_ context.Context, _ string, _ []llm.ImagePart) (string, error) {
		calls++
		return "不应生成的说明", nil
	})
	p, s := env.p, env.p.settings()
	put(t, s.root, "a.png", pngData)
	put(t, s.root, "b.png", pngData)

	// 先给 B 留一条真实的清空记录（并给 A 写一句初始说明）。
	check(t, p.EditState(plugin.StateEditRequest{Section: stateSection, Domain: "", Row: "b.png",
		Op: "caption", Values: map[string]string{"caption": ""}}))
	check(t, p.EditState(plugin.StateEditRequest{Section: stateSection, Domain: "", Row: "a.png",
		Op: "caption", Values: map[string]string{"caption": "A 的说明"}}))
	// 取出 B 的 Done 标记，稍后用合法备份恢复模拟「修好进度文件后记录还在」。
	goodBook, err := p.readCaptionBook(s)
	check(t, err)
	bStamp := goodBook.Done["b.png"]
	if bStamp == "" {
		t.Fatal("expected Done marker for cleared B")
	}

	// 进度文件被截断损坏；此时清空 A 必须报错且不覆盖原文件、不改动说明文件。
	corrupt := []byte(`{"last_run": `)
	if err := os.WriteFile(s.captionState, corrupt, 0600); err != nil {
		t.Fatal(err)
	}
	err = p.EditState(plugin.StateEditRequest{Section: stateSection, Domain: "", Row: "a.png",
		Op: "caption", Values: map[string]string{"caption": ""}})
	if err == nil {
		t.Fatal("clearing A while caption_auto.json corrupt must fail")
	}
	afterRaw, rErr := os.ReadFile(s.captionState)
	check(t, rErr)
	if string(afterRaw) != string(corrupt) {
		t.Fatalf("corrupt book file was overwritten: %s", afterRaw)
	}
	captions, cErr := load[map[string]string](s.captions)
	check(t, cErr)
	if captions["a.png"] != "A 的说明" {
		t.Fatalf("caption A changed despite aborted clear: %q", captions["a.png"])
	}

	// 用备份恢复合法进度（B 的清空标记保留）：再清空 A 成功，两者 Done 都在，自动标注不再调用模型。
	restored := captionBook{LastRun: time.Now(), Done: map[string]string{"b.png": bStamp}}
	check(t, save(s.captionState, restored))
	check(t, p.EditState(plugin.StateEditRequest{Section: stateSection, Domain: "", Row: "a.png",
		Op: "caption", Values: map[string]string{"caption": ""}}))
	finalBook, fErr := p.readCaptionBook(s)
	check(t, fErr)
	if finalBook.Done["b.png"] != bStamp || finalBook.Done["a.png"] == "" {
		t.Fatalf("Done markers incomplete: %+v", finalBook.Done)
	}
	if _, _, err := p.runCaptionBatch(context.Background(), s, env.m.Now(), 5, false); err != nil {
		t.Fatal(err)
	}
	if calls != 0 {
		t.Fatalf("B was sent to model again despite preserved Done marker: calls=%d", calls)
	}
}
