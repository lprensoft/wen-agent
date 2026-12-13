package session

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"wen/internal/llm"
)

func newTestStore(t *testing.T) *Store {
	t.Helper()
	s, err := NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestCreateAppendGet(t *testing.T) {
	s := newTestStore(t)
	meta, err := s.Create()
	if err != nil {
		t.Fatal(err)
	}
	if meta.ID == "" || meta.Type != "meta" {
		t.Fatalf("bad meta: %+v", meta)
	}

	msgs := []StoredMessage{
		{Message: llm.Message{Role: "user", Content: "你好"}, TS: time.Now()},
		{Message: llm.Message{Role: "assistant", Content: "你好！\n有什么可以帮你？"}, TS: time.Now()},
	}
	for _, m := range msgs {
		if err := s.Append(meta.ID, m); err != nil {
			t.Fatal(err)
		}
	}

	gotMeta, gotMsgs, err := s.Get(meta.ID)
	if err != nil {
		t.Fatal(err)
	}
	if gotMeta.ID != meta.ID {
		t.Errorf("meta id = %q, want %q", gotMeta.ID, meta.ID)
	}
	if len(gotMsgs) != 2 {
		t.Fatalf("got %d messages, want 2", len(gotMsgs))
	}
	if gotMsgs[1].Content != "你好！\n有什么可以帮你？" {
		t.Errorf("content mismatch: %q", gotMsgs[1].Content)
	}
}

// 会话正文是私密内容，和同目录的附件同一档；升级前留下的 0755 目录与 0644 文件
// 在启动打开会话目录时收紧。只认会话 ID 形状的文件与 images/files 子目录：会话
// 目录允许指向用户已有的项目目录，旁边的脚本不能跟着变成 0600。
func TestSessionFileModeIsPrivate(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows 不区分权限位")
	}
	dir := filepath.Join(t.TempDir(), "sessions")
	oldID := "20200101-000000-abcdef"
	oldDir := filepath.Join(dir, oldID)
	oldImageDir := filepath.Join(oldDir, "images")
	oldFileDir := filepath.Join(oldDir, "files")
	for _, d := range []string{oldImageDir, oldFileDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	oldSession := filepath.Join(dir, oldID+".jsonl")
	oldImage := filepath.Join(oldImageDir, "a.png")
	oldFile := filepath.Join(oldFileDir, "b.txt")
	for _, f := range []string{oldSession, oldImage, oldFile} {
		if err := os.WriteFile(f, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	// 会话目录里的普通项目文件：不匹配会话 ID，必须原样保留。
	script := filepath.Join(dir, "script.sh")
	if err := os.WriteFile(script, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	srcDir := filepath.Join(dir, "src")
	srcFile := filepath.Join(srcDir, "main.go")
	if err := os.MkdirAll(srcDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(srcFile, []byte("package main\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	// 显式设权，避免测试进程的 umask 让初始权限不一致。
	for path, mode := range map[string]os.FileMode{
		dir: 0o755, oldDir: 0o755, oldImageDir: 0o755, oldFileDir: 0o755,
		oldSession: 0o644, oldImage: 0o644, oldFile: 0o644,
		script: 0o755, srcDir: 0o755, srcFile: 0o644,
	} {
		if err := os.Chmod(path, mode); err != nil {
			t.Fatal(err)
		}
	}

	s, err := NewStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	checkPath := func(path string, want os.FileMode) {
		t.Helper()
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if got := info.Mode().Perm(); got != want {
			t.Fatalf("%s 权限 = %o，want %o", path, got, want)
		}
	}
	checkPath(oldSession, 0o600)
	checkPath(oldDir, 0o700)
	checkPath(oldImageDir, 0o700)
	checkPath(oldFileDir, 0o700)
	checkPath(oldImage, 0o600)
	checkPath(oldFile, 0o600)
	// 用户自己的东西不能被动。
	checkPath(dir, 0o755)
	checkPath(script, 0o755)
	checkPath(srcDir, 0o755)
	checkPath(srcFile, 0o644)

	meta, err := s.Create()
	if err != nil {
		t.Fatal(err)
	}
	p, err := s.path(meta.ID)
	if err != nil {
		t.Fatal(err)
	}
	checkPath(p, 0o600)
	if err := os.Chmod(p, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := s.Append(meta.ID, StoredMessage{Message: llm.Message{Role: "user", Content: "x"}}); err != nil {
		t.Fatal(err)
	}
	checkPath(p, 0o600)
}

// 根目录本身是符号链接时整棵树都不碰：它可能指向共享的会话目录。
func TestSessionDirSymlinkRootIsNotFollowed(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows 不区分权限位")
	}
	target := filepath.Join(t.TempDir(), "shared")
	if err := os.MkdirAll(target, 0o755); err != nil {
		t.Fatal(err)
	}
	id := "20200101-000000-abcdef"
	file := filepath.Join(target, id+".jsonl")
	if err := os.WriteFile(file, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(target, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(file, 0o644); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(t.TempDir(), "sessions")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}

	for _, dir := range []string{link, link + string(filepath.Separator)} {
		if _, err := NewStore(dir); err != nil {
			t.Fatal(err)
		}
	}
	for _, c := range []struct {
		path string
		want os.FileMode
	}{{target, 0o755}, {file, 0o644}} {
		info, err := os.Stat(c.path)
		if err != nil {
			t.Fatal(err)
		}
		if got := info.Mode().Perm(); got != c.want {
			t.Errorf("%s 权限 = %o，want %o", c.path, got, c.want)
		}
	}
}

// Clean 是字面计算；link/../ 这类路径在内核里解析到的是另一个目录。
// 两边都存在时，身份不一致必须跳过，不能改到清理后那套会话。
func TestSessionDirLinkDotDotMismatchIsSkipped(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows 不区分权限位")
	}
	base := t.TempDir()
	sep := string(filepath.Separator)
	linkTarget := filepath.Join(base, "b", "sub")
	if err := os.MkdirAll(linkTarget, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(linkTarget, base+sep+"link"); err != nil {
		t.Fatal(err)
	}
	id := "20200101-000000-abcdef"
	actualDir := filepath.Join(base, "b", "sessions")
	cleanDir := filepath.Join(base, "sessions")
	actualFile := filepath.Join(actualDir, id+".jsonl")
	cleanFile := filepath.Join(cleanDir, id+".jsonl")
	for _, d := range []string{actualDir, cleanDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, f := range []string{actualFile, cleanFile} {
		if err := os.WriteFile(f, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for path, mode := range map[string]os.FileMode{
		actualDir: 0o755, cleanDir: 0o755, actualFile: 0o644, cleanFile: 0o644,
	} {
		if err := os.Chmod(path, mode); err != nil {
			t.Fatal(err)
		}
	}

	original := base + sep + "link" + sep + ".." + sep + "sessions"
	if _, err := NewStore(original); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		path string
		want os.FileMode
	}{
		{actualDir, 0o755}, {actualFile, 0o644},
		{cleanDir, 0o755}, {cleanFile, 0o644},
	} {
		info, err := os.Stat(c.path)
		if err != nil {
			t.Fatal(err)
		}
		if got := info.Mode().Perm(); got != c.want {
			t.Errorf("%s 权限 = %o，want %o", c.path, got, c.want)
		}
	}
}

// 普通项目里的 export.jsonl.tmp 不是会话临时文件：不改它，也不因此收紧根目录。
func TestTempFileDoesNotTriggerSessionDirHarden(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows 不区分权限位")
	}
	dir := filepath.Join(t.TempDir(), "project")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	tmp := filepath.Join(dir, "export.jsonl.tmp")
	if err := os.WriteFile(tmp, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(tmp, 0o644); err != nil {
		t.Fatal(err)
	}

	if _, err := NewStore(dir); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		path string
		want os.FileMode
	}{{dir, 0o755}, {tmp, 0o644}} {
		info, err := os.Stat(c.path)
		if err != nil {
			t.Fatal(err)
		}
		if got := info.Mode().Perm(); got != c.want {
			t.Errorf("%s 权限 = %o，want %o", c.path, got, c.want)
		}
	}
}

// 只含会话文件的目录是应用自管的，根目录也收紧到 0700。
func TestSessionDirHardenedWhenOnlySessions(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows 不区分权限位")
	}
	dir := filepath.Join(t.TempDir(), "sessions")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	id := "20200101-000000-abcdef"
	file := filepath.Join(dir, id+".jsonl")
	tmp := filepath.Join(dir, id+".jsonl.tmp")
	for _, f := range []string{file, tmp} {
		if err := os.WriteFile(f, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Chmod(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(file, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(tmp, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := NewStore(dir); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		path string
		want os.FileMode
	}{{dir, 0o700}, {file, 0o600}, {tmp, 0o600}} {
		info, err := os.Stat(c.path)
		if err != nil {
			t.Fatal(err)
		}
		if got := info.Mode().Perm(); got != c.want {
			t.Errorf("%s 权限 = %o，want %o", c.path, got, c.want)
		}
	}
}

// Windows 上 os.Chmod 会按 Unix 位清掉只读属性；启动迁移不能碰历史会话。
func TestSessionHardenKeepsWindowsReadonly(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("仅验证 Windows 的只读属性")
	}
	dir := filepath.Join(t.TempDir(), "sessions")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	id := "20200101-000000-abcdef"
	file := filepath.Join(dir, id+".jsonl")
	if err := os.WriteFile(file, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(file, 0o444); err != nil {
		t.Fatal(err)
	}
	if _, err := NewStore(dir); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(file)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm()&0o200 != 0 {
		t.Error("启动迁移清掉了历史会话的只读属性")
	}
}

func TestTagRoundTrip(t *testing.T) {
	s := newTestStore(t)
	meta, _ := s.Create()

	if err := s.Append(meta.ID, StoredMessage{
		Message: llm.Message{Role: "user", Content: "带标签"}, Tag: "inner", TS: time.Now(),
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.Append(meta.ID, StoredMessage{
		Message: llm.Message{Role: "user", Content: "无标签"}, TS: time.Now(),
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.SetTitleTagged(meta.ID, "标题", "inner"); err != nil {
		t.Fatal(err)
	}

	gotMeta, msgs, err := s.Get(meta.ID)
	if err != nil {
		t.Fatal(err)
	}
	if gotMeta.Title != "标题" || gotMeta.Tag != "inner" {
		t.Errorf("meta = %+v", gotMeta)
	}
	if msgs[0].Tag != "inner" || msgs[1].Tag != "" {
		t.Errorf("消息标签未正确落盘: %q %q", msgs[0].Tag, msgs[1].Tag)
	}

	// SetUsage 等其它 meta 改动不应把标签抹掉（updateMeta 是整行重写的）
	if err := s.SetUsage(meta.ID, &Usage{PromptTokens: 1}); err != nil {
		t.Fatal(err)
	}
	if gotMeta, _, _ = s.Get(meta.ID); gotMeta.Tag != "inner" {
		t.Errorf("其它 meta 改动把标签抹掉了: %+v", gotMeta)
	}

	// Replace 保留 meta 行，也就保留标签
	if err := s.Replace(meta.ID, []StoredMessage{
		{Message: llm.Message{Role: "user", Content: "摘要"}, Kind: KindSummary, Tag: "inner", TS: time.Now()},
	}); err != nil {
		t.Fatal(err)
	}
	gotMeta, msgs, _ = s.Get(meta.ID)
	if gotMeta.Tag != "inner" || len(msgs) != 1 || msgs[0].Tag != "inner" || msgs[0].Kind != KindSummary {
		t.Errorf("Replace 后: meta=%+v msgs=%+v", gotMeta, msgs)
	}
}

func TestSetCreatedByOnlyFirstWins(t *testing.T) {
	s := newTestStore(t)
	m, _ := s.Create()
	if err := s.SetCreatedBy(m.ID, "heartbeat"); err != nil {
		t.Fatal(err)
	}
	// 第二次不改写：会话一旦有了主人，后到的包装不能把它改标成别人。
	if err := s.SetCreatedBy(m.ID, "scheduler"); err != nil {
		t.Fatal(err)
	}
	got, _, err := s.Get(m.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.CreatedBy != "heartbeat" {
		t.Errorf("created_by = %q，want heartbeat", got.CreatedBy)
	}
}

func TestSetTitleAndList(t *testing.T) {
	s := newTestStore(t)
	m1, _ := s.Create()
	time.Sleep(1100 * time.Millisecond) // ID 精度到秒，确保排序可区分
	m2, _ := s.Create()

	if err := s.SetTitle(m1.ID, "第一个会话"); err != nil {
		t.Fatal(err)
	}
	s.Append(m1.ID, StoredMessage{Message: llm.Message{Role: "user", Content: "hi"}, TS: time.Now()})

	metas, err := s.List()
	if err != nil {
		t.Fatal(err)
	}
	if len(metas) != 2 {
		t.Fatalf("got %d sessions, want 2", len(metas))
	}
	// 新的在前
	if metas[0].ID != m2.ID {
		t.Errorf("list order wrong: %v", metas)
	}
	if metas[1].Title != "第一个会话" {
		t.Errorf("title = %q", metas[1].Title)
	}
	// SetTitle 不应破坏已有消息
	_, msgs, _ := s.Get(m1.ID)
	if len(msgs) != 1 {
		t.Errorf("messages lost after SetTitle: %d", len(msgs))
	}
}

func TestDelete(t *testing.T) {
	s := newTestStore(t)
	m, _ := s.Create()
	if err := s.Delete(m.ID); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.Get(m.ID); err == nil {
		t.Fatal("expected error after delete")
	}
	metas, _ := s.List()
	if len(metas) != 0 {
		t.Errorf("list should be empty, got %d", len(metas))
	}
}

func TestSetUsage(t *testing.T) {
	s := newTestStore(t)
	m, _ := s.Create()
	s.Append(m.ID, StoredMessage{Message: llm.Message{Role: "user", Content: "hi"}, TS: time.Now()})

	if err := s.SetUsage(m.ID, &Usage{PromptTokens: 100, CompletionTokens: 20}); err != nil {
		t.Fatal(err)
	}
	meta, msgs, _ := s.Get(m.ID)
	if meta.LastUsage == nil || meta.LastUsage.PromptTokens != 100 {
		t.Errorf("usage = %+v", meta.LastUsage)
	}
	if len(msgs) != 1 {
		t.Errorf("messages affected by SetUsage: %d", len(msgs))
	}

	// 清除
	if err := s.SetUsage(m.ID, nil); err != nil {
		t.Fatal(err)
	}
	meta, _, _ = s.Get(m.ID)
	if meta.LastUsage != nil {
		t.Errorf("usage not cleared: %+v", meta.LastUsage)
	}
}

func TestReplace(t *testing.T) {
	s := newTestStore(t)
	m, _ := s.Create()
	s.SetTitle(m.ID, "标题")
	for i := 0; i < 3; i++ {
		s.Append(m.ID, StoredMessage{Message: llm.Message{Role: "user", Content: "旧消息"}, TS: time.Now()})
	}

	err := s.Replace(m.ID, []StoredMessage{
		{Message: llm.Message{Role: "user", Content: "摘要"}, Kind: "summary", TS: time.Now()},
	})
	if err != nil {
		t.Fatal(err)
	}

	meta, msgs, err := s.Get(m.ID)
	if err != nil {
		t.Fatal(err)
	}
	if meta.Title != "标题" {
		t.Errorf("meta title lost: %q", meta.Title)
	}
	if len(msgs) != 1 || msgs[0].Kind != "summary" || msgs[0].Content != "摘要" {
		t.Errorf("replaced messages = %+v", msgs)
	}
}

func TestInvalidID(t *testing.T) {
	s := newTestStore(t)
	for _, id := range []string{"", "../evil", `a\b`, "a/b"} {
		if _, _, err := s.Get(id); err == nil {
			t.Errorf("id %q should be rejected", id)
		}
	}
}

func TestListOrdersByActivity(t *testing.T) {
	s := newTestStore(t)
	old, _ := s.Create()
	time.Sleep(1100 * time.Millisecond) // ID 精度到秒，确保创建时间可区分
	fresh, _ := s.Create()

	// 旧会话后来有人来过：它该排到刚创建但没人交互的会话前面
	if err := s.SetLastActive(old.ID, time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	metas, err := s.List()
	if err != nil {
		t.Fatal(err)
	}
	if len(metas) != 2 || metas[0].ID != old.ID || metas[1].ID != fresh.ID {
		t.Fatalf("list order: got %v, want [%s %s]", ids(metas), old.ID, fresh.ID)
	}
	// LastActive 与 List 用同一条规则
	id, _, err := s.LastActive()
	if err != nil || id != old.ID {
		t.Errorf("LastActive = %q, %v; want %q", id, err, old.ID)
	}
}

func ids(metas []Meta) []string {
	out := make([]string, len(metas))
	for i, m := range metas {
		out[i] = m.ID
	}
	return out
}

func TestSessionImagesLifecycle(t *testing.T) {
	s, err := NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	meta, err := s.Create()
	if err != nil {
		t.Fatal(err)
	}
	data := []byte("\x89PNG\r\n\x1a\nfake")
	name, err := s.PutImage(meta.ID, "image/png", data)
	if err != nil {
		t.Fatalf("PutImage: %v", err)
	}
	got, err := s.ReadImage(meta.ID, name)
	if err != nil || string(got) != string(data) {
		t.Fatalf("ReadImage = %q, %v", got, err)
	}
	if _, err := s.PutImage(meta.ID, "image/tiff", data); err == nil {
		t.Fatal("unsupported media type should be rejected")
	}
	if _, err := s.ImagePath(meta.ID, "../escape"); err == nil {
		t.Fatal("path traversal should be rejected")
	}
	if err := s.Delete(meta.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ReadImage(meta.ID, name); err == nil {
		t.Fatal("image should be removed together with its session")
	}
}

func TestPutFileAndFilePath(t *testing.T) {
	s := newTestStore(t)
	meta, err := s.Create()
	if err != nil {
		t.Fatal(err)
	}
	data := []byte("hello")
	name, err := s.PutFile(meta.ID, "报告.txt", data)
	if err != nil {
		t.Fatalf("PutFile: %v", err)
	}
	if name == "" || filepath.IsAbs(name) {
		t.Fatalf("落盘名不合法: %q", name)
	}
	path, err := s.FilePath(meta.ID, name)
	if err != nil || !filepath.IsAbs(path) {
		t.Fatalf("FilePath = %q, %v", path, err)
	}
	got, err := os.ReadFile(path)
	if err != nil || string(got) != string(data) {
		t.Fatalf("读回文件 = %q, %v", got, err)
	}
	if _, err := s.FilePath(meta.ID, "../escape"); err == nil {
		t.Fatal("path traversal should be rejected")
	}
	if _, err := s.PutFile(meta.ID, "a.txt", data); err != nil {
		t.Fatalf("PutFile second: %v", err)
	}
}

// 最近消息时间要真的落进 meta 行：界面靠它判断会话有没有新内容。
func TestSetLastMessage(t *testing.T) {
	s, err := NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	meta, err := s.Create()
	if err != nil {
		t.Fatal(err)
	}
	if meta.LastMessageAt != nil {
		t.Fatalf("新会话不该有最近消息时间: %v", meta.LastMessageAt)
	}

	ts := time.Now().Add(-time.Minute).Truncate(time.Second)
	if err := s.SetLastMessage(meta.ID, ts); err != nil {
		t.Fatal(err)
	}
	got, _, err := s.Get(meta.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.LastMessageAt == nil || !got.LastMessageAt.Equal(ts) {
		t.Fatalf("LastMessageAt = %v，期望 %v", got.LastMessageAt, ts)
	}
	// 最近消息不等于最近真人交互：前者含机器轮次，后者只记真人。
	if got.LastActiveAt != nil {
		t.Errorf("SetLastMessage 不该改动 LastActiveAt: %v", got.LastActiveAt)
	}

	list, err := s.List()
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 || list[0].LastMessageAt == nil {
		t.Fatalf("列表里的 meta 没带上最近消息时间: %+v", list)
	}
}
