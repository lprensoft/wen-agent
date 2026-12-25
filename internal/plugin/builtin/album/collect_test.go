package album

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"wen/internal/clock"
	"wen/internal/imbot"
	"wen/internal/llm"
	"wen/internal/plugin"
	"wen/internal/session"
)

func distinctPNG(seed byte) []byte {
	img := image.NewRGBA(image.Rect(0, 0, 4, 4))
	for y := 0; y < 4; y++ {
		for x := 0; x < 4; x++ {
			img.SetRGBA(x, y, color.RGBA{R: seed, G: byte(x*40 + int(seed)%30), B: byte(y * 30), A: 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		panic(err)
	}
	return buf.Bytes()
}

var testStart = time.Date(2026, 6, 20, 10, 0, 0, 0, time.FixedZone("local", 8*3600))

type albumSessionEnv struct {
	p   *Plugin
	m   *clock.Manual
	st  *session.Store
	sid string
}

func setupWithSession(t *testing.T, cfg map[string]any, completeImages plugin.CompleteImagesFunc) *albumSessionEnv {
	t.Helper()
	dir := t.TempDir()
	st, err := session.NewStore(filepath.Join(dir, "sessions"))
	check(t, err)
	meta, err := st.Create()
	check(t, err)
	p := New()
	m := clock.NewManual(testStart)
	check(t, p.Init(plugin.InitContext{
		StateDir:       filepath.Join(dir, "plugin"),
		Lang:           "zh",
		SessionDir:     filepath.Join(dir, "sessions"),
		Clock:          m,
		ManualTime:     true,
		CompleteImages: completeImages,
	}, cfg))
	t.Cleanup(p.Stop)
	return &albumSessionEnv{p: p, m: m, st: st, sid: meta.ID}
}

func (e *albumSessionEnv) putUserImage(t *testing.T, tag string, data []byte) string {
	t.Helper()
	name, err := e.st.PutImage(e.sid, "image/png", data)
	check(t, err)
	check(t, e.st.Append(e.sid, session.StoredMessage{
		Message: llm.Message{Role: llm.RoleUser, Content: "给你看张照片", Images: []llm.ImagePart{{Name: name, MediaType: "image/png"}}},
		Tag:     tag,
		TS:      e.m.Now(),
	}))
	return name
}

func scopedCtx(tag string, read []string, sid string) context.Context {
	ctx := plugin.WithScope(context.Background(), plugin.Scope{Write: tag, Read: read})
	ctx = plugin.WithSessionID(ctx, sid)
	return plugin.WithReplyMedia(ctx, func(llm.ImagePart) error { return nil })
}

func collectExec(t *testing.T, p *Plugin, ctx context.Context, args string) (string, error) {
	t.Helper()
	return p.Tools()[2].Execute(ctx, []byte(args))
}

func findRow(secs []plugin.StateSection, domain, id string) (plugin.StateRow, bool) {
	for _, sec := range secs {
		if sec.Domain != domain {
			continue
		}
		for _, r := range sec.Rows {
			if r.ID == id {
				return r, true
			}
		}
	}
	return plugin.StateRow{}, false
}

func TestCollectPhotoScopeAndIsolation(t *testing.T) {
	env := setupWithSession(t, nil, nil)
	p := env.p
	s := p.settings()
	sid := env.sid
	sharedImg := env.putUserImage(t, "", distinctPNG(10))
	outerImg := env.putUserImage(t, "outer", distinctPNG(120))
	innerImg := env.putUserImage(t, "inner", distinctPNG(220))
	// 助手发出去的图片放在 Media 字段，不能被当成对方发来的图片收进来。
	_, err := s.sessions.ReadImage(sid, sharedImg)
	check(t, err)
	mediaName, err := stPutMedia(env, pngData)
	check(t, err)
	check(t, env.st.Append(sid, session.StoredMessage{
		Message: llm.Message{Role: llm.RoleAssistant, Content: "这是我发的"},
		Media:   []llm.ImagePart{{Name: mediaName, MediaType: "image/png"}},
		TS:      env.m.Now(),
	}))

	outerCtx := scopedCtx("outer", []string{"outer"}, sid)
	innerCtx := scopedCtx("inner", []string{"outer", "inner"}, sid)
	shareCtx := scopedCtx("", nil, sid)

	// 表人格收「最近一张」时拿到的是 outer 消息里的图，不是 inner 的。
	msg, err := collectExec(t, p, outerCtx, `{}`)
	check(t, err)
	files, err := os.ReadDir(plugin.DomainDir(s.collect, "outer"))
	check(t, err)
	if len(files) != 1 || !strings.Contains(msg, files[0].Name()) {
		t.Fatalf("outer collect: %s %v", msg, files)
	}
	if strings.HasPrefix(files[0].Name(), innerImg[:8]) {
		t.Fatal("collected inner image into outer")
	}

	// 里人格收最近一张拿到 inner 的图；存放在 inner 收藏目录。
	msg, err = collectExec(t, p, innerCtx, `{"caption":"他拍给我的晚霞"}`)
	check(t, err)
	innerFiles, err := os.ReadDir(plugin.DomainDir(s.collect, "inner"))
	check(t, err)
	if len(innerFiles) != 1 {
		t.Fatal(innerFiles)
	}
	innerCollectedFile := innerFiles[0].Name()
	innerCollectedID := collectedID("inner", innerCollectedFile)

	// 表人格看不到里也收不到里人格收藏的照片。
	for _, probe := range []string{innerCollectedID, innerCollectedFile} {
		msg, err := p.Tools()[1].Execute(outerCtx, []byte(fmt.Sprintf(`{"photo":%q}`, probe)))
		if err == nil || !strings.Contains(err.Error(), "找不到") {
			t.Fatalf("outer sent inner collected photo: %s %v", msg, err)
		}
	}
	listMsg, err := p.Tools()[0].Execute(outerCtx, []byte(`{"include_cooldown":true}`))
	check(t, err)
	if strings.Contains(listMsg, innerCollectedFile) {
		t.Fatalf("outer list leaked inner collected file: %s", listMsg)
	}
	innerList, err := p.Tools()[0].Execute(innerCtx, []byte(`{"include_cooldown":true}`))
	check(t, err)
	if !strings.Contains(innerList, innerCollectedFile) || !strings.Contains(innerList, "他拍给我的晚霞") {
		t.Fatalf("inner list missing collected: %s", innerList)
	}
	if tp, err := p.TurnPrompt(outerCtx, plugin.TurnEvent{SessionID: sid}); err != nil || strings.Contains(tp, innerCollectedFile) {
		t.Fatalf("outer TurnPrompt leaked: %s %v", tp, err)
	}

	// 表人格按文件名直接指定 inner 用户消息里的图也不行（存在性不泄漏）。
	before, err := os.ReadDir(plugin.DomainDir(s.collect, "outer"))
	check(t, err)
	if _, err := collectExec(t, p, outerCtx, fmt.Sprintf(`{"image":%q}`, innerImg)); err == nil {
		t.Fatal("outer collected inner-only image by name")
	}
	after, err := os.ReadDir(plugin.DomainDir(s.collect, "outer"))
	check(t, err)
	if len(before) != len(after) {
		t.Fatal("failed collect left files")
	}

	// 共享域收藏的照片落在共享目录，里外都能读到。
	msg, err = collectExec(t, p, shareCtx, fmt.Sprintf(`{"image":%q}`, sharedImg))
	check(t, err)
	sharedCollectedDir := s.collect
	sharedFiles, err := os.ReadDir(sharedCollectedDir)
	check(t, err)
	if len(sharedFiles) != 1 || !strings.Contains(msg, sharedFiles[0].Name()) {
		t.Fatalf("shared collect: %s", msg)
	}
	send(t, p, scopedCtx("inner", []string{"outer", "inner"}, "turn-s1"), sharedFiles[0].Name(), "")
	send(t, p, outerCtx, innerCollectedFile, "找不到")
	send(t, p, outerCtx, innerCollectedID, "找不到")
	send(t, p, scopedCtx("inner", []string{"outer", "inner"}, "turn-s2"), innerCollectedFile, "")
	innerTurn2 := scopedCtx("inner", []string{"outer", "inner"}, "turn-s3")
	send(t, p, innerTurn2, innerCollectedFile, "冷却")

	// 同一张图重复收藏自动去重。
	nBefore, err := os.ReadDir(plugin.DomainDir(s.collect, "inner"))
	check(t, err)
	msg, err = collectExec(t, p, innerCtx, `{"image":"`+innerImg+`"}`)
	check(t, err)
	nAfter, err := os.ReadDir(plugin.DomainDir(s.collect, "inner"))
	check(t, err)
	if len(nBefore) != len(nAfter) || !strings.Contains(msg, "已经在相册里") {
		t.Fatalf("dedup failed: %s (%d -> %d)", msg, len(nBefore), len(nAfter))
	}

	// 角色状态页按域展示收藏照片，支持改说明与移出相册，内人格的收藏不进表人格区块。
	q := plugin.NewStateQuery("zh", false, env.m.Now())
	if _, ok := findRow(p.State(q), "outer", innerCollectedID); ok {
		t.Fatal("state leaked inner collected row to outer domain")
	}
	row, ok := findRow(p.State(q), "inner", innerCollectedID)
	if !ok || row.ID != innerCollectedID {
		t.Fatal("inner state missing collected row")
	}
	check(t, p.EditState(plugin.StateEditRequest{Section: stateSection, Domain: "inner", Row: innerCollectedID,
		Op: "caption", Values: map[string]string{"caption": "一起看夕阳"}}))
	edited, _ := findRow(p.State(q), "inner", innerCollectedID)
	if edited.Value != "一起看夕阳" {
		t.Fatal(edited.Value)
	}
	if err := p.EditState(plugin.StateEditRequest{Section: stateSection, Domain: "inner", Row: innerCollectedID, Op: "remove"}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(s.collect, "inner", innerCollectedFile)); !os.IsNotExist(err) {
		t.Fatalf("removed file still exists: %v", err)
	}
	if _, ok := findRow(p.State(q), "inner", innerCollectedID); ok {
		t.Fatal("removed row still in state")
	}
	_ = outerImg
}

func stPutMedia(e *albumSessionEnv, data []byte) (string, error) {
	return e.st.PutImage(e.sid, "image/png", data)
}

func TestCollectPhotoRejectsInvalidAndOversize(t *testing.T) {
	env := setupWithSession(t, nil, nil)
	bad, err := env.st.PutImage(env.sid, "image/png", []byte("not an image"))
	check(t, err)
	check(t, env.st.Append(env.sid, session.StoredMessage{
		Message: llm.Message{Role: llm.RoleUser, Images: []llm.ImagePart{{Name: bad}}}, TS: env.m.Now(),
	}))
	ctx := scopedCtx("", nil, env.sid)
	if _, err := collectExec(t, env.p, ctx, `{"image":"`+bad+`"}`); err == nil || !strings.Contains(err.Error(), "格式不支持") {
		t.Fatalf("bad image collect: %v", err)
	}

	big := make([]byte, imbot.MaxImageBytes+1)
	copy(big, pngData)
	bigName, err := env.st.PutImage(env.sid, "image/png", big)
	check(t, err)
	check(t, env.st.Append(env.sid, session.StoredMessage{
		Message: llm.Message{Role: llm.RoleUser, Images: []llm.ImagePart{{Name: bigName}}}, TS: env.m.Now(),
	}))
	if _, err := collectExec(t, env.p, ctx, `{"image":"`+bigName+`"}`); err == nil || !strings.Contains(err.Error(), "5 MB") {
		t.Fatalf("oversize image collect: %v", err)
	}
	if _, err := collectExec(t, env.p, context.Background(), `{}`); err == nil {
		t.Fatal("collect outside session should fail")
	}
}

type captionCall struct {
	prompt string
	images []llm.ImagePart
}

func TestAutoCaptionBatchAndClearGuard(t *testing.T) {
	var mu sync.Mutex
	var calls []captionCall
	env := setupWithSession(t, map[string]any{"auto_caption": true}, func(_ context.Context, pr string, imgs []llm.ImagePart) (string, error) {
		mu.Lock()
		calls = append(calls, captionCall{prompt: pr, images: imgs})
		mu.Unlock()
		return ` “窗边的热咖啡，冒着热气。” `, nil
	})
	p := env.p
	s := p.settings()
	put(t, s.root, "coffee.png", pngData)
	put(t, s.root, "named.png", pngData)
	check(t, save(s.captions, map[string]string{"named.png": "用户写好的说明"}))

	next, ok := p.NextBackgroundAt(env.m.Now())
	if !ok || next != testStart.Add(captionStartupGrace) {
		t.Fatalf("NextBackgroundAt = %v %v", next, ok)
	}
	if err := p.RunBackground(context.Background(), next); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	gotCalls := len(calls)
	mu.Unlock()
	if gotCalls != 1 {
		t.Fatalf("expected 1 caption call, got %d", gotCalls)
	}
	captions, err := load[map[string]string](s.captions)
	check(t, err)
	if captions["coffee.png"] != "窗边的热咖啡，冒着热气。" || captions["named.png"] != "用户写好的说明" {
		t.Fatalf("captions = %+v", captions)
	}

	// 间隔内重复 RunBackground 不重复调用。
	check(t, p.RunBackground(context.Background(), next.Add(time.Minute)))
	mu.Lock()
	if len(calls) != gotCalls {
		t.Fatalf("ran before interval: %d", len(calls))
	}
	mu.Unlock()

	// 用户清空说明后回到文件名展示，后台不再自动补回。
	check(t, p.EditState(plugin.StateEditRequest{Section: stateSection, Domain: "", Row: "coffee.png",
		Op: "caption", Values: map[string]string{"caption": ""}}))
	env.m.Advance(2 * time.Hour)
	check(t, p.RunBackground(context.Background(), env.m.Now()))
	mu.Lock()
	if len(calls) != gotCalls {
		t.Fatalf("cleared caption regenerated: %d", len(calls))
	}
	mu.Unlock()

	// 收藏的照片没写说明时也会被自动标注。
	innerName := env.putUserImage(t, "inner", pngData)
	_, err = collectExec(t, p, scopedCtx("inner", []string{"inner"}, env.sid), `{}`)
	check(t, err)
	innerFiles, err := os.ReadDir(plugin.DomainDir(s.collect, "inner"))
	check(t, err)
	if len(innerFiles) != 1 {
		t.Fatal(len(innerFiles))
	}
	_ = innerName
	colID := collectedID("inner", innerFiles[0].Name())
	check(t, p.RunBackground(context.Background(), env.m.Now().Add(time.Hour)))
	captions, err = load[map[string]string](s.captions)
	check(t, err)
	if captions[colID] == "" {
		t.Fatalf("collected photo caption missing: %+v", captions)
	}
}

func TestAutoCaptionErrorBranches(t *testing.T) {
	// ErrTurnNotStarted：不推进 LastRun，错误原样返回。
	turnNotStarted := true
	env := setupWithSession(t, map[string]any{"auto_caption": true}, func(_ context.Context, _ string, _ []llm.ImagePart) (string, error) {
		if turnNotStarted {
			return "", plugin.ErrTurnNotStarted
		}
		return "", fmt.Errorf("wrapped: %w", plugin.ErrBudgetExceeded)
	})
	put(t, env.p.settings().root, "a.png", pngData)
	next, ok := env.p.NextBackgroundAt(env.m.Now())
	if !ok {
		t.Fatal("expected background schedule")
	}
	if err := env.p.RunBackground(context.Background(), next); !errors.Is(err, plugin.ErrTurnNotStarted) {
		t.Fatalf("want ErrTurnNotStarted, got %v", err)
	}
	b0, bErr := env.p.readCaptionBook(env.p.settings())
	check(t, bErr)
	if !b0.LastRun.IsZero() {
		t.Fatal("LastRun advanced on ErrTurnNotStarted")
	}

	// ErrBudgetExceeded：推进 LastRun，错误原样返回，不写说明。
	turnNotStarted = false
	if err := env.p.RunBackground(context.Background(), next); !errors.Is(err, plugin.ErrBudgetExceeded) {
		t.Fatalf("want ErrBudgetExceeded, got %v", err)
	}
	book, bookErr := env.p.readCaptionBook(env.p.settings())
	check(t, bookErr)
	if !book.LastRun.Equal(next) {
		t.Fatalf("LastRun = %v, want %v", book.LastRun, next)
	}
	if nextAfter, _ := env.p.NextBackgroundAt(next); !nextAfter.Equal(next.Add(captionInterval)) {
		t.Fatalf("next after budget = %v", nextAfter)
	}

	// 普通模型错误（如辅助模型不支持看图）：本轮记失败、LastRun 照常推进。
	env2 := setupWithSession(t, map[string]any{"auto_caption": true}, func(_ context.Context, _ string, _ []llm.ImagePart) (string, error) {
		return "", errors.New("model does not support image input")
	})
	put(t, env2.p.settings().root, "b.png", pngData)
	okN, failN, err := env2.p.runCaptionBatch(context.Background(), env2.p.settings(), env2.m.Now(), 5, false)
	if err != nil || okN != 0 || failN != 1 {
		t.Fatalf("failed batch: %d %d %v", okN, failN, err)
	}
}

func TestCaptionManualActionAndUnavailable(t *testing.T) {
	env := setupWithSession(t, nil, nil)
	put(t, env.p.settings().root, "a.png", pngData)
	if _, ok := env.p.NextBackgroundAt(env.m.Now()); ok {
		t.Fatal("auto_caption default off should not schedule")
	}
	if err := env.p.StartAction(context.Background(), captionNow); err == nil {
		t.Fatal("caption action without CompleteImages should fail")
	}
	st, err := env.p.ActionState(captionNow)
	check(t, err)
	if st.Status != plugin.ActionError {
		t.Fatalf("state = %+v", st)
	}

	// 打开 CompleteImages 后手动按钮可用。
	p := New()
	dir := t.TempDir()
	m := clock.NewManual(testStart)
	check(t, p.Init(plugin.InitContext{StateDir: dir, Lang: "zh", Clock: m, ManualTime: true,
		CompleteImages: func(_ context.Context, _ string, imgs []llm.ImagePart) (string, error) {
			if len(imgs) != 1 || len(imgs[0].Data) == 0 {
				return "", errors.New("missing image bytes")
			}
			return "一张测试照片", nil
		}}, nil))
	put(t, p.settings().root, "x.png", pngData)
	check(t, p.StartAction(context.Background(), captionNow))
	deadline := time.Now().Add(3 * time.Second)
	for {
		st, err = p.ActionState(captionNow)
		check(t, err)
		if st.Status != plugin.ActionPending {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("caption action timed out")
		}
		time.Sleep(10 * time.Millisecond)
	}
	p.Stop()
	if st.Status != plugin.ActionDone || !strings.Contains(st.Message, "1 张") {
		t.Fatalf("manual caption action state: %+v", st)
	}
	captions, err := load[map[string]string](p.settings().captions)
	check(t, err)
	if captions["x.png"] != "一张测试照片" {
		t.Fatalf("captions = %+v", captions)
	}

	// Stop 取消正在进行的标注请求且有界返回。
	started := make(chan struct{})
	p2 := New()
	check(t, p2.Init(plugin.InitContext{StateDir: t.TempDir(), Lang: "zh",
		CompleteImages: func(ctx context.Context, _ string, _ []llm.ImagePart) (string, error) {
			close(started)
			<-ctx.Done()
			return "", ctx.Err()
		}}, nil))
	put(t, p2.settings().root, "y.png", pngData)
	check(t, p2.StartAction(context.Background(), captionNow))
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("caption worker never started")
	}
	t0 := time.Now()
	p2.Stop()
	if elapsed := time.Since(t0); elapsed > 1500*time.Millisecond {
		t.Fatalf("Stop blocked too long: %v", elapsed)
	}
}
