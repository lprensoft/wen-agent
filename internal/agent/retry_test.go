package agent

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"wen/internal/llm"
	"wen/internal/plugin"
	"wen/internal/session"
	"wen/internal/usage"
)

type providerStep struct {
	events []llm.StreamEvent
	err    error
}

// scriptedProvider 按步骤返回每次模型调用的结果，用来构造「先失败、重试成功」这类场景。
type scriptedProvider struct {
	steps []providerStep
	calls int
	reqs  []llm.ChatRequest
}

func (p *scriptedProvider) ChatStream(_ context.Context, req llm.ChatRequest) (<-chan llm.StreamEvent, error) {
	if p.calls >= len(p.steps) {
		return nil, errors.New("unexpected model call")
	}
	step := p.steps[p.calls]
	p.calls++
	p.reqs = append(p.reqs, req)
	if step.err != nil {
		return nil, step.err
	}
	ch := make(chan llm.StreamEvent)
	go func() {
		defer close(ch)
		for _, ev := range step.events {
			ch <- ev
		}
	}()
	return ch, nil
}

func countDirEntries(t *testing.T, dir string) int {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return 0
		}
		t.Fatal(err)
	}
	return len(entries)
}

// removeSessionPlugin 在裁决可见域时删掉会话文件，用来模拟附件写完后、
// 用户消息落盘失败的场景。
type removeSessionPlugin struct {
	path string
	once sync.Once
}

func (p *removeSessionPlugin) Name() string                                  { return "remove_session_plugin" }
func (p *removeSessionPlugin) Description() string                           { return "测试：删除会话文件" }
func (p *removeSessionPlugin) Init(plugin.InitContext, map[string]any) error { return nil }
func (p *removeSessionPlugin) SystemPrompt() string                          { return "" }
func (p *removeSessionPlugin) Tools() []plugin.Tool                          { return nil }
func (p *removeSessionPlugin) DecideScope(context.Context, plugin.TurnEvent) (plugin.Scope, error) {
	p.once.Do(func() { _ = os.Remove(p.path) })
	return plugin.Scope{}, nil
}

func newRetryAgent(t *testing.T, p llm.Provider, ps ...plugin.Plugin) (*Agent, *session.Store, string, string) {
	t.Helper()
	dir := t.TempDir()
	store, err := session.NewStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	meta, err := store.Create()
	if err != nil {
		t.Fatal(err)
	}
	ag := New(p, newTestManager(t, ps...), store, Options{Model: "test", MaxTurns: 4})
	return ag, store, meta.ID, dir
}

func TestRunRetryReusesMessageAndAttachments(t *testing.T) {
	okEvents := append(contentEvents("重试成功"), llm.StreamEvent{Type: llm.EventDone})
	p := &scriptedProvider{steps: []providerStep{
		{events: []llm.StreamEvent{{Type: llm.EventError, Err: &llm.APIError{Status: 500, Body: "down"}}}},
		{events: okEvents},
	}}
	ag, store, id, dir := newRetryAgent(t, p)
	imgData := []byte("fake-png")
	fileData := []byte("hello-file")

	var fail, done Event
	ag.RunWithMedia(plugin.WithInteractive(context.Background()), id, "看附件",
		[]llm.ImagePart{{MediaType: "image/png", Data: imgData}},
		[]llm.FilePart{{Name: "报告.txt", MediaType: "text/plain", Data: fileData}},
		func(ev Event) {
			switch ev.Type {
			case EventError:
				fail = ev
			case EventDone:
				done = ev
			}
		})
	if fail.Type != EventError || !fail.Retryable || fail.RetryOf == "" {
		t.Fatalf("首次失败应可重试: %+v", fail)
	}
	if done.Type == EventDone {
		t.Fatal("失败轮次不应发 done")
	}
	_, hist, err := store.Get(id)
	if err != nil {
		t.Fatal(err)
	}
	if len(hist) != 1 {
		t.Fatalf("失败轮次应只留一条用户消息: %d 条", len(hist))
	}
	first := hist[0]
	if first.Role != llm.RoleUser || first.Content != "看附件" || len(first.Images) != 1 || len(first.Files) != 1 {
		t.Fatalf("首条用户消息不完整: %+v", first)
	}
	if first.Images[0].Name == "" || first.Files[0].Stored == "" || first.Files[0].Name != "报告.txt" {
		t.Fatalf("附件引用缺失: images=%+v files=%+v", first.Images, first.Files)
	}
	if first.TS.Format(time.RFC3339Nano) != fail.RetryOf {
		t.Fatalf("RetryOf = %q, want %q", fail.RetryOf, first.TS.Format(time.RFC3339Nano))
	}
	imgName, stored := first.Images[0].Name, first.Files[0].Stored
	assertCount := func(sub string, want int) {
		t.Helper()
		entries, err := os.ReadDir(filepath.Join(dir, id, sub))
		if err != nil {
			t.Fatal(err)
		}
		if len(entries) != want {
			t.Fatalf("%s 目录应有 %d 份附件，实际 %d 份", sub, want, len(entries))
		}
	}
	assertCount("images", 1)
	assertCount("files", 1)

	fail, done = Event{}, Event{}
	ag.RunRetry(plugin.WithInteractive(context.Background()), id, first.TS.Format(time.RFC3339Nano), func(ev Event) {
		switch ev.Type {
		case EventError:
			fail = ev
		case EventDone:
			done = ev
		}
	})
	if fail.Type == EventError {
		t.Fatalf("重试不应失败: %+v", fail)
	}
	if done.Type != EventDone {
		t.Fatal("重试成功应发 done")
	}
	_, hist2, err := store.Get(id)
	if err != nil {
		t.Fatal(err)
	}
	if len(hist2) != 2 {
		t.Fatalf("重试后应只有一条用户消息与一条回复: %d 条", len(hist2))
	}
	if hist2[0].Role != llm.RoleUser || hist2[0].Content != "看附件" || !hist2[0].TS.Equal(first.TS) {
		t.Fatalf("原用户消息应保持不变: %+v", hist2[0])
	}
	if len(hist2[0].Images) != 1 || hist2[0].Images[0].Name != imgName ||
		len(hist2[0].Files) != 1 || hist2[0].Files[0].Stored != stored {
		t.Fatalf("附件引用应原样复用: %+v", hist2[0])
	}
	if hist2[1].Role != llm.RoleAssistant || hist2[1].Content != "重试成功" {
		t.Fatalf("重试回复不对: %+v", hist2[1])
	}
	assertCount("images", 1)
	assertCount("files", 1)
	if got, err := store.ReadImage(id, imgName); err != nil || string(got) != string(imgData) {
		t.Fatalf("图片内容 = %q, %v", got, err)
	}
	filePath, err := store.FilePath(id, stored)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(filePath); err != nil || string(got) != string(fileData) {
		t.Fatalf("文件内容 = %q, %v", got, err)
	}

	if p.calls != 2 {
		t.Fatalf("模型调用次数 = %d, want 2", p.calls)
	}
	req := p.reqs[1]
	userCount := 0
	var hydrated []llm.ImagePart
	for _, m := range req.Messages {
		if m.Role != llm.RoleUser {
			continue
		}
		userCount++
		if strings.Contains(m.Content, "看附件") {
			hydrated = m.Images
		}
	}
	if userCount != 1 {
		t.Fatalf("重试请求应只有一条用户消息，实际 %d 条", userCount)
	}
	if len(hydrated) != 1 || string(hydrated[0].Data) != string(imgData) {
		t.Fatalf("重试请求应读回原图片字节: %+v", hydrated)
	}
}

func TestRunRetryRejectsChangedTail(t *testing.T) {
	p := &scriptedProvider{steps: []providerStep{
		{events: []llm.StreamEvent{{Type: llm.EventError, Err: &llm.APIError{Status: 500, Body: "down"}}}},
	}}
	ag, store, id, _ := newRetryAgent(t, p)
	var fail Event
	ag.Run(plugin.WithInteractive(context.Background()), id, "原始", func(ev Event) {
		if ev.Type == EventError {
			fail = ev
		}
	})
	if !fail.Retryable || fail.RetryOf == "" {
		t.Fatalf("首次失败应可重试: %+v", fail)
	}
	if err := store.Append(id, session.StoredMessage{
		Message: llm.Message{Role: llm.RoleAssistant, Content: "别处发生的事"},
		TS:      time.Now(),
	}); err != nil {
		t.Fatal(err)
	}
	_, before, err := store.Get(id)
	if err != nil {
		t.Fatal(err)
	}
	var got Event
	ag.RunRetry(plugin.WithInteractive(context.Background()), id, fail.RetryOf, func(ev Event) {
		if ev.Type == EventError {
			got = ev
		}
	})
	if got.Type != EventError || got.Retryable || got.RetryOf != "" {
		t.Fatalf("过期重试应被拒绝且不再提供重试: %+v", got)
	}
	if p.calls != 1 {
		t.Fatalf("过期重试不该调用模型，实际 %d 次", p.calls)
	}
	_, after, err := store.Get(id)
	if err != nil || len(after) != len(before) {
		t.Fatalf("过期重试不该改动历史: 前 %d 条，后 %d 条，err=%v", len(before), len(after), err)
	}
	got = Event{}
	ag.RunRetry(plugin.WithInteractive(context.Background()), id, "not-a-time", func(ev Event) {
		if ev.Type == EventError {
			got = ev
		}
	})
	if got.Type != EventError || got.Retryable {
		t.Fatalf("非法重试标识应被拒绝: %+v", got)
	}
	got = Event{}
	ag.RunRetry(plugin.WithInteractive(context.Background()), id, "", func(ev Event) {
		if ev.Type == EventError {
			got = ev
		}
	})
	if got.Type != EventError || got.Retryable {
		t.Fatalf("空重试标识应被拒绝: %+v", got)
	}
	if p.calls != 1 {
		t.Fatalf("被拒绝的重试不该调用模型，实际 %d 次", p.calls)
	}
}

func TestTryWithSessionIdleSkipsBusySession(t *testing.T) {
	ag, _, id, _ := newRetryAgent(t, &scriptedProvider{})
	ran := false
	ok, err := ag.TryWithSessionIdle(id, func() error {
		ran = true
		return nil
	})
	if err != nil || !ok || !ran {
		t.Fatalf("空闲会话应执行: ok=%v ran=%v err=%v", ok, ran, err)
	}
	ran = false
	l := ag.turnLock(id)
	l.Lock()
	ok, err = ag.TryWithSessionIdle(id, func() error {
		ran = true
		return nil
	})
	l.Unlock()
	if err != nil || ok || ran {
		t.Fatalf("忙碌会话应跳过: ok=%v ran=%v err=%v", ok, ran, err)
	}
}

func TestRunRetryRejectsMissingAttachment(t *testing.T) {
	p := &scriptedProvider{steps: []providerStep{
		{events: []llm.StreamEvent{{Type: llm.EventError, Err: &llm.APIError{Status: 500, Body: "down"}}}},
	}}
	ag, store, id, dir := newRetryAgent(t, p)
	var fail Event
	ag.RunWithMedia(plugin.WithInteractive(context.Background()), id, "看图",
		[]llm.ImagePart{{MediaType: "image/png", Data: []byte("fake-png")}},
		[]llm.FilePart{{Name: "报告.txt", MediaType: "text/plain", Data: []byte("hello")}},
		func(ev Event) {
			if ev.Type == EventError {
				fail = ev
			}
		})
	if !fail.Retryable || fail.RetryOf == "" {
		t.Fatalf("首次失败应可重试: %+v", fail)
	}
	_, hist, err := store.Get(id)
	if err != nil || len(hist) != 1 || len(hist[0].Images) != 1 || len(hist[0].Files) != 1 {
		t.Fatalf("首次失败应留下原用户消息: %+v, err=%v", hist, err)
	}
	// 移走原图与文件，重试必须明确报错而不是带着缺失附件请求模型。
	if err := os.Remove(filepath.Join(dir, id, "images", hist[0].Images[0].Name)); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(dir, id, "files", hist[0].Files[0].Stored)); err != nil {
		t.Fatal(err)
	}
	var got Event
	ag.RunRetry(plugin.WithInteractive(context.Background()), id, fail.RetryOf, func(ev Event) {
		if ev.Type == EventError {
			got = ev
		}
	})
	if got.Type != EventError || got.Retryable || got.RetryOf != "" {
		t.Fatalf("附件缺失应拒绝重试且不再给重试入口: %+v", got)
	}
	if !strings.Contains(got.Error, "附件") {
		t.Fatalf("错误提示应说明附件缺失: %q", got.Error)
	}
	if p.calls != 1 {
		t.Fatalf("附件缺失不该调用模型，实际 %d 次", p.calls)
	}
	_, after, err := store.Get(id)
	if err != nil || len(after) != 1 {
		t.Fatalf("拒绝重试不该改动历史: %d 条, err=%v", len(after), err)
	}
}

func TestRunRetryRejectsDamagedAttachment(t *testing.T) {
	type damageCase struct {
		name   string
		damage func(t *testing.T, dir, id string, hist []session.StoredMessage)
	}
	cases := []damageCase{
		{
			name: "图片被清空",
			damage: func(t *testing.T, dir, id string, hist []session.StoredMessage) {
				path := filepath.Join(dir, id, "images", hist[0].Images[0].Name)
				if err := os.WriteFile(path, nil, 0o600); err != nil {
					t.Fatal(err)
				}
			},
		},
		{
			name: "图片字节数与记录不符",
			damage: func(t *testing.T, dir, id string, hist []session.StoredMessage) {
				path := filepath.Join(dir, id, "images", hist[0].Images[0].Name)
				if err := os.WriteFile(path, []byte("fake-png-changed"), 0o600); err != nil {
					t.Fatal(err)
				}
			},
		},
		{
			name: "普通文件被清空",
			damage: func(t *testing.T, dir, id string, hist []session.StoredMessage) {
				path := filepath.Join(dir, id, "files", hist[0].Files[0].Stored)
				if err := os.WriteFile(path, nil, 0o600); err != nil {
					t.Fatal(err)
				}
			},
		},
		{
			name: "普通文件字节数与记录不符",
			damage: func(t *testing.T, dir, id string, hist []session.StoredMessage) {
				path := filepath.Join(dir, id, "files", hist[0].Files[0].Stored)
				if err := os.WriteFile(path, []byte("hello!"), 0o600); err != nil {
					t.Fatal(err)
				}
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := &scriptedProvider{steps: []providerStep{
				{events: []llm.StreamEvent{{Type: llm.EventError, Err: &llm.APIError{Status: 500, Body: "down"}}}},
			}}
			ag, store, id, dir := newRetryAgent(t, p)
			var fail Event
			ag.RunWithMedia(plugin.WithInteractive(context.Background()), id, "看附件",
				[]llm.ImagePart{{MediaType: "image/png", Data: []byte("fake-png")}},
				[]llm.FilePart{{Name: "报告.txt", MediaType: "text/plain", Data: []byte("hello")}},
				func(ev Event) {
					if ev.Type == EventError {
						fail = ev
					}
				})
			if !fail.Retryable || fail.RetryOf == "" {
				t.Fatalf("首次失败应可重试: %+v", fail)
			}
			_, hist, err := store.Get(id)
			if err != nil || len(hist) != 1 || len(hist[0].Images) != 1 || len(hist[0].Files) != 1 {
				t.Fatalf("首次失败应留下原用户消息: %+v, err=%v", hist, err)
			}
			if hist[0].Images[0].Size != len("fake-png") || hist[0].Files[0].Size != len("hello") {
				t.Fatalf("附件大小应已记录: images=%+v files=%+v", hist[0].Images, hist[0].Files)
			}
			tc.damage(t, dir, id, hist)
			var got Event
			ag.RunRetry(plugin.WithInteractive(context.Background()), id, fail.RetryOf, func(ev Event) {
				if ev.Type == EventError {
					got = ev
				}
			})
			if got.Type != EventError || got.Retryable || got.RetryOf != "" {
				t.Fatalf("损坏附件应拒绝重试: %+v", got)
			}
			if !strings.Contains(got.Error, "附件") {
				t.Fatalf("错误提示应说明附件问题: %q", got.Error)
			}
			if p.calls != 1 {
				t.Fatalf("损坏附件不该调用模型，实际 %d 次", p.calls)
			}
			_, after, err := store.Get(id)
			if err != nil || len(after) != 1 {
				t.Fatalf("拒绝重试不该改动历史: %d 条, err=%v", len(after), err)
			}
		})
	}
}

func TestAttachmentRollbackOnFailure(t *testing.T) {
	t.Run("图片保存中途失败", func(t *testing.T) {
		p := &scriptedProvider{}
		ag, store, id, dir := newRetryAgent(t, p)
		var got Event
		ag.RunWithMedia(plugin.WithInteractive(context.Background()), id, "两图",
			[]llm.ImagePart{
				{MediaType: "image/png", Data: []byte("first")},
				{MediaType: "unsupported", Data: []byte("second")},
			},
			nil,
			func(ev Event) {
				if ev.Type == EventError {
					got = ev
				}
			})
		if got.Type != EventError {
			t.Fatalf("第二张图片保存失败应报错: %+v", got)
		}
		if n := countDirEntries(t, filepath.Join(dir, id, "images")); n != 0 {
			t.Fatalf("已保存的图片应回滚，实际残留 %d 份", n)
		}
		if _, hist, err := store.Get(id); err != nil || len(hist) != 0 {
			t.Fatalf("消息不应落盘: %d 条, err=%v", len(hist), err)
		}
		if p.calls != 0 {
			t.Fatalf("失败轮次不该调用模型: %d 次", p.calls)
		}
	})

	t.Run("用户消息追加失败", func(t *testing.T) {
		dir := t.TempDir()
		store, err := session.NewStore(dir)
		if err != nil {
			t.Fatal(err)
		}
		meta, err := store.Create()
		if err != nil {
			t.Fatal(err)
		}
		plug := &removeSessionPlugin{path: filepath.Join(dir, meta.ID+".jsonl")}
		p := &scriptedProvider{}
		ag := New(p, newTestManager(t, plug), store, Options{Model: "test", MaxTurns: 4})
		var got Event
		ag.RunWithMedia(plugin.WithInteractive(context.Background()), meta.ID, "带附件",
			[]llm.ImagePart{{MediaType: "image/png", Data: []byte("png")}},
			[]llm.FilePart{{Name: "a.txt", MediaType: "text/plain", Data: []byte("file")}},
			func(ev Event) {
				if ev.Type == EventError {
					got = ev
				}
			})
		if got.Type != EventError {
			t.Fatalf("用户消息追加失败应报错: %+v", got)
		}
		if n := countDirEntries(t, filepath.Join(dir, meta.ID, "images")); n != 0 {
			t.Fatalf("图片应回滚，实际残留 %d 份", n)
		}
		if n := countDirEntries(t, filepath.Join(dir, meta.ID, "files")); n != 0 {
			t.Fatalf("文件应回滚，实际残留 %d 份", n)
		}
		if p.calls != 0 {
			t.Fatalf("失败轮次不该调用模型: %d 次", p.calls)
		}
	})
}

func TestRunFailureNotRetryableAfterToolRan(t *testing.T) {
	runs := 0
	toolEvents := []llm.StreamEvent{
		{Type: llm.EventToolCalls, ToolCalls: []llm.ToolCall{{
			ID: "c1", Name: "echo", Arguments: json.RawMessage(`{"text":"hi"}`),
		}}},
		{Type: llm.EventDone},
	}
	p := &scriptedProvider{steps: []providerStep{
		{events: toolEvents},
		{events: []llm.StreamEvent{{Type: llm.EventError, Err: &llm.APIError{Status: 500, Body: "down"}}}},
	}}
	ag, _, id, _ := newRetryAgent(t, p, toolOnlyPlugin{countingTool{runs: &runs}})
	var got Event
	ag.Run(plugin.WithInteractive(context.Background()), id, "做点事", func(ev Event) {
		if ev.Type == EventError {
			got = ev
		}
	})
	if runs != 1 {
		t.Fatalf("工具应已执行一次，实际 %d 次", runs)
	}
	if got.Type != EventError || got.Retryable || got.RetryOf != "" {
		t.Fatalf("工具执行后失败不应提供重试: %+v", got)
	}
}

func TestRetryBlockedByBudgetKeepsMessage(t *testing.T) {
	p := &scriptedProvider{steps: []providerStep{
		{events: []llm.StreamEvent{{Type: llm.EventError, Err: &llm.APIError{Status: 500, Body: "down"}}}},
	}}
	ag, store, id, _ := newRetryAgent(t, p)
	var fail Event
	ag.Run(plugin.WithInteractive(context.Background()), id, "还在吗", func(ev Event) {
		if ev.Type == EventError {
			fail = ev
		}
	})
	if !fail.Retryable || fail.RetryOf == "" {
		t.Fatalf("首次失败应可重试: %+v", fail)
	}
	ledger, err := usage.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := ledger.Append(usage.Entry{TS: time.Now(), Kind: usage.KindTurn, Prompt: 100}); err != nil {
		t.Fatal(err)
	}
	ag.SetUsageBudget(usage.NewBudget(budgetSettings(10, usage.OverBlockAll), ledger, nil, time.Now()))
	var got Event
	ag.RunRetry(plugin.WithInteractive(context.Background()), id, fail.RetryOf, func(ev Event) {
		if ev.Type == EventError {
			got = ev
		}
	})
	if got.Type != EventError || !got.Retryable || got.RetryOf != fail.RetryOf {
		t.Fatalf("预算拦截后应保留重试入口: %+v", got)
	}
	if p.calls != 1 {
		t.Fatalf("被预算拦下的重试不该调用模型，实际 %d 次", p.calls)
	}
	_, hist, err := store.Get(id)
	if err != nil {
		t.Fatal(err)
	}
	if len(hist) != 1 || hist[0].Role != llm.RoleUser || hist[0].Content != "还在吗" {
		t.Fatalf("预算拦截不该丢掉原用户消息: %+v", hist)
	}
}
