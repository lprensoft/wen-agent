package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"wen/internal/agent"
	"wen/internal/llm"
	"wen/internal/plugin"
	"wen/internal/session"
)

func newStoreServer(t *testing.T) (*Server, *session.Store, string) {
	t.Helper()
	store, err := session.NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	meta, err := store.Create()
	if err != nil {
		t.Fatal(err)
	}
	return &Server{store: store}, store, meta.ID
}

func TestNormalizeChatFiles(t *testing.T) {
	out, msg := normalizeChatFiles("", []chatFile{{Name: "../报告.txt", MediaType: "text/plain", Data: []byte("hello")}})
	if msg != "" || len(out) != 1 {
		t.Fatalf("有效文件被拒: %q %+v", msg, out)
	}
	if out[0].Name != "报告.txt" || out[0].MediaType != "text/plain" || out[0].Size != 5 {
		t.Fatalf("归一化结果不对: %+v", out[0])
	}
	if len(out[0].Data) != 5 {
		t.Fatal("Data 应保留给本轮落盘使用")
	}

	// 未声明类型时按扩展名推断。
	out, msg = normalizeChatFiles("", []chatFile{{Name: "note.txt", Data: []byte("abc")}})
	if msg != "" || !strings.HasPrefix(out[0].MediaType, "text/plain") {
		t.Fatalf("扩展名推断失败: %q %+v", msg, out)
	}
	// 扩展名也认不出时嗅探内容。
	out, msg = normalizeChatFiles("", []chatFile{{Name: "blob", Data: []byte("%PDF-1.4 fake")}})
	if msg != "" || !strings.HasPrefix(out[0].MediaType, "application/pdf") {
		t.Fatalf("内容嗅探失败: %q %+v", msg, out)
	}

	if _, msg := normalizeChatFiles("", []chatFile{{Name: "empty.txt"}}); msg == "" {
		t.Fatal("空文件应被拒绝")
	}
	many := make([]chatFile, maxChatFiles+1)
	for i := range many {
		many[i] = chatFile{Name: "a.txt", Data: []byte("x")}
	}
	if _, msg := normalizeChatFiles("", many); msg == "" {
		t.Fatal("超过数量上限应被拒绝")
	}
	if _, msg := normalizeChatFiles("", []chatFile{{Name: "big.bin", Data: make([]byte, maxChatFileBytes+1)}}); msg == "" {
		t.Fatal("超过单文件上限应被拒绝")
	}
	chunk := make([]byte, 14<<20) // 三份共 42 MB，超过总上限 40 MB
	total := []chatFile{
		{Name: "a.bin", Data: chunk},
		{Name: "b.bin", Data: chunk},
		{Name: "c.bin", Data: chunk},
	}
	if _, msg := normalizeChatFiles("", total); msg == "" {
		t.Fatal("超过总大小上限应被拒绝")
	}
}

func TestUpdateSessionFields(t *testing.T) {
	srv, store, id := newStoreServer(t)
	if err := store.Append(id, session.StoredMessage{Message: llm.Message{Role: llm.RoleUser, Content: "历史"}, TS: time.Now()}); err != nil {
		t.Fatal(err)
	}
	do := func(target, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPut, "/api/sessions/"+target, strings.NewReader(body))
		req.SetPathValue("id", target)
		rec := httptest.NewRecorder()
		srv.updateSession(rec, req)
		return rec
	}

	rec := do(id, `{"title":"  新标题  "}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("重命名失败: %d %s", rec.Code, rec.Body.String())
	}
	var meta session.Meta
	if err := json.Unmarshal(rec.Body.Bytes(), &meta); err != nil {
		t.Fatal(err)
	}
	if meta.Title != "新标题" {
		t.Fatalf("title = %q, want 新标题", meta.Title)
	}

	if rec := do(id, `{"pinned":true}`); rec.Code != http.StatusOK {
		t.Fatalf("置顶失败: %d %s", rec.Code, rec.Body.String())
	}
	if rec := do(id, `{"archived":true}`); rec.Code != http.StatusOK {
		t.Fatalf("归档失败: %d %s", rec.Code, rec.Body.String())
	}
	got, msgs, err := store.Get(id)
	if err != nil {
		t.Fatal(err)
	}
	if got.Title != "新标题" || got.PinnedAt == nil || got.ArchivedAt == nil {
		t.Fatalf("meta 未保留全部改动: %+v", got)
	}
	if len(msgs) != 1 || msgs[0].Content != "历史" {
		t.Fatalf("会话消息不应被改动: %+v", msgs)
	}

	if rec := do(id, `{"pinned":false}`); rec.Code != http.StatusOK {
		t.Fatalf("取消置顶失败: %d %s", rec.Code, rec.Body.String())
	}
	got, _, err = store.Get(id)
	if err != nil {
		t.Fatal(err)
	}
	if got.PinnedAt != nil || got.ArchivedAt == nil {
		t.Fatalf("取消置顶不应影响归档: %+v", got)
	}

	// 边界：80 字的标题允许，81 字拒绝。
	limit := strings.Repeat("字", maxSessionTitleRunes)
	if rec := do(id, `{"title":"`+limit+`"}`); rec.Code != http.StatusOK {
		t.Fatalf("80 字标题应允许: %d %s", rec.Code, rec.Body.String())
	}
	for _, tc := range []struct {
		name string
		body string
	}{
		{"空标题", `{"title":"   "}`},
		{"超长标题", `{"title":"` + limit + `字"}`},
		{"没有任何字段", `{}`},
		{"非法 JSON", `{`},
	} {
		if rec := do(id, tc.body); rec.Code != http.StatusBadRequest {
			t.Errorf("%s: status = %d, want 400 (%s)", tc.name, rec.Code, rec.Body.String())
		}
	}
	if rec := do("20200101-000000-abcdef", `{"pinned":true}`); rec.Code != http.StatusNotFound {
		t.Errorf("不存在的会话: status = %d, want 404", rec.Code)
	}
}

func TestCleanupBackgroundSessions(t *testing.T) {
	dir := t.TempDir()
	store, err := session.NewStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	create := func() session.Meta {
		t.Helper()
		meta, err := store.Create()
		if err != nil {
			t.Fatal(err)
		}
		return meta
	}
	foreground := create()
	bg := create()
	if err := store.SetCreatedBy(bg.ID, "heartbeat"); err != nil {
		t.Fatal(err)
	}
	if _, err := store.PutFile(bg.ID, "a.txt", []byte("x")); err != nil {
		t.Fatal(err)
	}
	active := create()
	if err := store.SetCreatedBy(active.ID, "heartbeat"); err != nil {
		t.Fatal(err)
	}
	if err := store.SetLastActive(active.ID, time.Now()); err != nil {
		t.Fatal(err)
	}
	archived := create()
	if err := store.SetCreatedBy(archived.ID, "heartbeat"); err != nil {
		t.Fatal(err)
	}
	if err := store.SetArchived(archived.ID, true); err != nil {
		t.Fatal(err)
	}

	pm := plugin.NewManager(plugin.InitContext{}, "")
	ag := agent.New(nil, pm, store, agent.Options{})
	srv := &Server{store: store, agent: ag}
	rec := httptest.NewRecorder()
	// 把全部会话 id 都提交上去：服务端仍须按条件只删那个后台候选。
	body := `{"ids":["` + foreground.ID + `","` + bg.ID + `","` + active.ID + `","` + archived.ID + `","20200101-000000-abcdef"]}`
	req := httptest.NewRequest(http.MethodPost, "/api/sessions/cleanup-background", strings.NewReader(body))
	srv.cleanupBackground(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("清理失败: %d %s", rec.Code, rec.Body.String())
	}
	var resp struct {
		Deleted []string `json:"deleted"`
		Failed  int      `json:"failed"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if resp.Failed != 0 || len(resp.Deleted) != 1 || resp.Deleted[0] != bg.ID {
		t.Fatalf("只应删除那个后台候选会话: %+v", resp)
	}
	if _, _, err := store.Get(bg.ID); err == nil {
		t.Error("后台候选会话应已删除")
	}
	if _, err := os.Stat(filepath.Join(dir, bg.ID)); !os.IsNotExist(err) {
		t.Errorf("后台候选会话的附件目录应一并删除（err=%v）", err)
	}
	for _, id := range []string{foreground.ID, active.ID, archived.ID} {
		if _, _, err := store.Get(id); err != nil {
			t.Errorf("会话 %s 不应被清理: %v", id, err)
		}
	}
}

func TestSessionFileDownload(t *testing.T) {
	srv, store, id := newStoreServer(t)
	stored, err := store.PutFile(id, "报告.txt", []byte("hello 文件"))
	if err != nil {
		t.Fatal(err)
	}
	get := func(name string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, "/api/sessions/"+id+"/files/"+name, nil)
		req.SetPathValue("id", id)
		req.SetPathValue("name", name)
		rec := httptest.NewRecorder()
		srv.sessionFile(rec, req)
		return rec
	}
	rec := get(stored)
	if rec.Code != http.StatusOK {
		t.Fatalf("下载失败: %d %s", rec.Code, rec.Body.String())
	}
	if rec.Body.String() != "hello 文件" {
		t.Fatalf("正文 = %q", rec.Body.String())
	}
	if got := rec.Header().Get("Content-Disposition"); got != "attachment" {
		t.Errorf("Content-Disposition = %q", got)
	}
	if got := rec.Header().Get("X-Content-Type-Options"); got != "nosniff" {
		t.Errorf("X-Content-Type-Options = %q", got)
	}
	if got := rec.Header().Get("Content-Type"); !strings.HasPrefix(got, "text/plain") {
		t.Errorf("Content-Type = %q", got)
	}
	if rec := get("deadbeef.txt"); rec.Code != http.StatusNotFound {
		t.Errorf("不存在的文件: status = %d, want 404", rec.Code)
	}
}
