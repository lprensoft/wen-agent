package album

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"wen/internal/llm"
	"wen/internal/plugin"
)

// 回归问题 3a：模型生成说明期间用户清空说明（写入 Done 标记），模型返回后不能补回去。
func TestAutoCaptionSkipsWhenUserClearedDuringCall(t *testing.T) {
	var env *albumSessionEnv
	env = setupWithSession(t, map[string]any{"auto_caption": true}, func(_ context.Context, _ string, _ []llm.ImagePart) (string, error) {
		if err := env.p.EditState(plugin.StateEditRequest{Section: stateSection, Domain: "", Row: "a.png",
			Op: "caption", Values: map[string]string{"caption": "用户先写一句"}}); err != nil {
			return "", err
		}
		if err := env.p.EditState(plugin.StateEditRequest{Section: stateSection, Domain: "", Row: "a.png",
			Op: "caption", Values: map[string]string{"caption": ""}}); err != nil {
			return "", err
		}
		return "模型迟到的说明", nil
	})
	put(t, env.p.settings().root, "a.png", pngData)
	s := env.p.settings()

	okN, _, err := env.p.runCaptionBatch(context.Background(), s, env.m.Now(), 5, false)
	if err != nil || okN != 0 {
		t.Fatalf("batch result ok=%d err=%v (want 0 saved)", okN, err)
	}
	captions, err := load[map[string]string](s.captions)
	check(t, err)
	if strings.TrimSpace(captions["a.png"]) != "" {
		t.Fatalf("model overwrote user clear: %q", captions["a.png"])
	}
}

// 回归问题 3b：模型生成期间同名文件被替换，旧图说明不能写给新图，且新图未被标记 Done。
func TestAutoCaptionSkipsWhenFileReplacedDuringCall(t *testing.T) {
	oldBytes := distinctPNG(11)
	newBytes := distinctPNG(233)
	replaced := false
	var env *albumSessionEnv
	env = setupWithSession(t, map[string]any{"auto_caption": true}, func(_ context.Context, _ string, _ []llm.ImagePart) (string, error) {
		if !replaced {
			replaced = true
			path := filepath.Join(env.p.settings().root, "swap.png")
			if err := os.WriteFile(path, newBytes, 0600); err != nil {
				return "", err
			}
			future := time.Now().Add(2 * time.Minute)
			if err := os.Chtimes(path, future, future); err != nil {
				return "", err
			}
		}
		return "旧图的画面说明", nil
	})
	put(t, env.p.settings().root, "swap.png", oldBytes)
	s := env.p.settings()

	okN, _, err := env.p.runCaptionBatch(context.Background(), s, env.m.Now(), 5, false)
	if err != nil || okN != 0 {
		t.Fatalf("replaced file batch ok=%d err=%v (want 0 saved)", okN, err)
	}
	captions, err := load[map[string]string](s.captions)
	check(t, err)
	if captions["swap.png"] != "" {
		t.Fatalf("old caption written onto new file: %q", captions["swap.png"])
	}
	book, bookErr := env.p.readCaptionBook(s)
	check(t, bookErr)
	if stamp := book.Done["swap.png"]; stamp != "" {
		t.Fatalf("replaced file marked Done with stale stamp: %s", stamp)
	}

	// 新文件没被标 Done，下一轮重新扫描后能拿到属于新图的说明。
	s2 := env.p.settings()
	s2.completeImages = func(_ context.Context, _ string, imgs []llm.ImagePart) (string, error) {
		if string(imgs[0].Data) != string(newBytes) {
			return "", errors.New("read old image bytes instead of new")
		}
		return "新图的说明", nil
	}
	ok2, _, err := env.p.runCaptionBatch(context.Background(), s2, env.m.Now().Add(time.Minute), 5, false)
	if err != nil || ok2 != 1 {
		t.Fatalf("second batch for new file: ok=%d err=%v", ok2, err)
	}
	captions, err = load[map[string]string](s2.captions)
	check(t, err)
	if captions["swap.png"] != "新图的说明" {
		t.Fatalf("new photo caption = %q", captions["swap.png"])
	}
}

// 回归问题 4：前几张候选持续失败时按游标轮转候选，不能每批都重复同前 4 张导致后面永远轮不到。
func TestAutoCaptionRotatesPastFailingCandidates(t *testing.T) {
	var tried []string
	env := setupWithSession(t, map[string]any{"auto_caption": true}, func(_ context.Context, pr string, _ []llm.ImagePart) (string, error) {
		idx := strings.LastIndex(pr, "：")
		title := strings.TrimSpace(pr[idx+len("："):])
		tried = append(tried, title)
		return "", errors.New("model cannot read this image")
	})
	s := env.p.settings()
	for i := 0; i < 10; i++ {
		put(t, s.root, fmt.Sprintf("p%02d.png", i), pngData)
	}
	for round := 0; round < 3; round++ {
		_, _, err := env.p.runCaptionBatch(context.Background(), s, env.m.Now().Add(time.Duration(round)*time.Hour), captionBatchSize, false)
		if err != nil {
			t.Fatal(err)
		}
	}
	wantOrder := []string{"p00", "p01", "p02", "p03", "p04", "p05", "p06", "p07", "p08", "p09", "p00", "p01"}
	if strings.Join(tried, ",") != strings.Join(wantOrder, ",") {
		t.Fatalf("tried order = %v, want %v", tried, wantOrder)
	}
}

// 回归问题 5：说明写盘失败不能写 Done 标记；故障消除后同一批还能自动重试成功。
func TestAutoCaptionSaveFailureNotMarkedDone(t *testing.T) {
	var s settings
	blockedOnce := false
	env := setupWithSession(t, map[string]any{"auto_caption": true}, func(_ context.Context, _ string, _ []llm.ImagePart) (string, error) {
		// 扫描已经完成、正在模型生成期间让 captions.json 路径变坏，专测落盘分支。
		if !blockedOnce {
			blockedOnce = true
			if err := os.Mkdir(s.captions, 0700); err != nil {
				return "", err
			}
		}
		return "修复后的说明", nil
	})
	s = env.p.settings()
	put(t, s.root, "save.png", pngData)

	okN, failN, err := env.p.runCaptionBatch(context.Background(), s, env.m.Now(), 5, false)
	if err == nil || okN != 0 || failN != 1 {
		t.Fatalf("failing save batch should abort with error: ok=%d fail=%d err=%v", okN, failN, err)
	}
	book, bookErr := env.p.readCaptionBook(s)
	check(t, bookErr)
	if stamp := book.Done["save.png"]; stamp != "" {
		t.Fatalf("failed save marked Done: %s", stamp)
	}

	check(t, os.Remove(s.captions))
	ok2, _, err := env.p.runCaptionBatch(context.Background(), s, env.m.Now(), 5, false)
	if err != nil || ok2 != 1 {
		t.Fatalf("retry after recovery: ok=%d err=%v", ok2, err)
	}
	captions, err := load[map[string]string](s.captions)
	check(t, err)
	if captions["save.png"] != "修复后的说明" {
		t.Fatalf("caption after recovery = %q", captions["save.png"])
	}
}

// 回归问题 6：「看看相册」统计收藏照片并按各域可读范围计入可发/冷却，同时验出损坏收藏图。
func TestInspectIncludesCollectedPhotos(t *testing.T) {
	env := setupWithSession(t, nil, nil)
	p, s := env.p, env.p.settings()
	env.putUserImage(t, "", distinctPNG(31))
	env.putUserImage(t, "inner", distinctPNG(197))

	shareCtx := scopedCtx("", nil, env.sid)
	innerCtx := scopedCtx("inner", []string{"inner"}, env.sid)
	_, err := collectExec(t, p, shareCtx, `{}`)
	check(t, err)
	_, err = collectExec(t, p, innerCtx, `{}`)
	check(t, err)
	put(t, s.collect, "corrupt-collected.png", []byte("not a real png"))

	msg, err := p.inspect(context.Background(), s)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"相册：共 2 张",
		"共享域：可发 1 张，冷却中 0 张。",
		"inner：可发 2 张，冷却中 0 张。",
		"corrupt-collected.png",
		s.collect,
	} {
		if !strings.Contains(msg, want) {
			t.Fatalf("inspect missing %q:\n%s", want, msg)
		}
	}
}

// 回归问题 7：共享收藏只在共享域区块显示「移出相册」，其它域区块只读可用项，不出现一点就报错的按钮。
func TestSharedCollectedRemoveOnlyInOwningDomain(t *testing.T) {
	env := setupWithSession(t, nil, nil)
	p, s := env.p, env.p.settings()
	env.putUserImage(t, "", distinctPNG(44))
	_, err := collectExec(t, p, scopedCtx("", nil, env.sid), `{}`)
	check(t, err)
	sharedFiles, err := os.ReadDir(s.collect)
	check(t, err)
	if len(sharedFiles) != 1 {
		t.Fatal(len(sharedFiles))
	}
	sharedID := collectedID("", sharedFiles[0].Name())

	q := plugin.NewStateQuery("zh", false, env.m.Now())
	secs := p.State(q)
	// 在 inner 域放入一张 inner 专属收藏，确保存在 inner 区块
	env.putUserImage(t, "inner", distinctPNG(209))
	_, err = collectExec(t, p, scopedCtx("inner", []string{"inner"}, env.sid), `{}`)
	check(t, err)
	secs = p.State(q)

	sharedSeenInShared, sharedSeenInInner := false, false
	for _, sec := range secs {
		for _, r := range sec.Rows {
			if !strings.HasPrefix(r.ID, "@") {
				continue
			}
			hasRemove := false
			for _, e := range r.Edits {
				if e.Op == "remove" {
					hasRemove = true
				}
			}
			owner := ""
			if !strings.HasPrefix(r.ID, "@/") {
				owner = strings.SplitN(strings.TrimPrefix(r.ID, "@"), "/", 2)[0]
			}
			wantRemove := owner == sec.Domain
			if hasRemove != wantRemove {
				t.Fatalf("row %s in domain %q remove=%v, want %v", r.ID, sec.Domain, hasRemove, wantRemove)
			}
			if r.ID == sharedID {
				if sec.Domain == "" && hasRemove {
					sharedSeenInShared = true
				}
				if sec.Domain == "inner" {
					sharedSeenInInner = true
				}
			}
		}
	}
	if !sharedSeenInShared || !sharedSeenInInner {
		t.Fatalf("shared row visibility wrong: inShared=%v inInner=%v (secs=%d)", sharedSeenInShared, sharedSeenInInner, len(secs))
	}

	if err := p.EditState(plugin.StateEditRequest{Section: stateSection, Domain: "inner", Row: sharedID, Op: "remove"}); err == nil {
		t.Fatal("backend must reject removing shared-collected from non-owning domain")
	}
}
