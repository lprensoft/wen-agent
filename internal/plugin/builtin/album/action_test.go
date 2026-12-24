package album

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"wen/internal/llm"
	"wen/internal/plugin"
)

func TestInspectLifecycle(t *testing.T) {
	p, m := setup(t, nil, "a.png", "b.png")
	ctx := conversation("", "one")
	send(t, p, ctx, "a", "")
	s := p.settings()
	p.scanMu.Lock()
	err := p.StartAction(ctx, inspectAlbum)
	if err != nil {
		p.scanMu.Unlock()
		t.Fatal(err)
	}
	p.actMu.Lock()
	done := p.inspectDone
	p.actMu.Unlock()
	p.scanMu.Unlock()
	p.Stop()
	if done == nil {
		t.Fatal("missing worker")
	}
	select {
	case <-done:
	default:
		t.Fatal("scan still running")
	}
	if len(p.turnSent) != 0 || p.cancelInspect != nil || p.inspectRunning != 0 {
		t.Fatal("stale runtime state")
	}
	if err := p.StartAction(ctx, inspectAlbum); err == nil {
		t.Fatal("started after Stop")
	}
	st, err := p.ActionState(inspectAlbum)
	check(t, err)
	if st.Status != plugin.ActionIdle {
		t.Fatal(st)
	}
	check(t, p.Init(plugin.InitContext{StateDir: filepath.Dir(s.root), Clock: m, Reload: true}, nil))
	send(t, p, ctx, "a", "冷却")
	send(t, p, ctx, "b", "")
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := p.verify(canceled, s); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

func TestTimedOutInspectCannotPublishOverNewerTask(t *testing.T) {
	p, _ := setup(t, nil)
	p.inspectSeq = 2
	p.inspectRunning = 2
	p.inspectDone = make(chan struct{})
	p.actions = map[string]plugin.ActionState{inspectAlbum: {Status: plugin.ActionPending}}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	p.cancelInspect = cancel
	p.finishInspect(1, p.settings(), "stale", context.DeadlineExceeded)
	if p.cancelInspect == nil || ctx.Err() != nil || p.actions[inspectAlbum].Status != plugin.ActionPending {
		t.Fatal("stale task replaced latest")
	}
	p.finishInspect(2, p.settings(), "latest", nil)
	if p.cancelInspect != nil || p.actions[inspectAlbum].Message != "latest" {
		t.Fatal(p.actions)
	}
}

func TestResetReportsEveryFailure(t *testing.T) {
	p, _ := setup(t, nil, "a.png")
	s := p.settings()
	ctx := conversation("", "")
	for _, tag := range []string{"", "broken", "stuck", "works"} {
		send(t, p, conversation(tag, ""), "a", "")
		if tag == "broken" || tag == "stuck" {
			check(t, os.Remove(s.sent(tag)))
			check(t, os.Mkdir(s.sent(tag), 0700))
		}
	}
	check(t, p.StartAction(ctx, resetSent))
	st, err := p.ActionState(resetSent)
	check(t, err)
	if st.Status != plugin.ActionError || !strings.Contains(st.Message, "broken") || !strings.Contains(st.Message, "stuck") || strings.Contains(st.Message, "works") {
		t.Fatal(st)
	}
	for _, tag := range []string{"", "works"} {
		sent, err := p.readSent(s, tag)
		check(t, err)
		if len(sent) > 0 || len(p.memSent[tag]) > 0 {
			t.Fatal(tag, sent)
		}
	}
	for _, tag := range []string{"broken", "stuck"} {
		send(t, p, conversation(tag, ""), "a", "冷却")
		check(t, os.Remove(s.sent(tag)))
	}
	check(t, p.StartAction(ctx, resetSent))
	if len(p.memSent) > 0 {
		t.Fatal(p.memSent)
	}
}

func TestResetDoesNotIgnoreEnumerationFailure(t *testing.T) {
	p, _ := setup(t, nil, "a.png")
	send(t, p, conversation("x", ""), "a", "")
	s := p.settings()
	// 让状态库父目录指向普通文件，避免依赖平台权限位。
	p.cfg.base = filepath.Join(s.root, "a.png", "state")
	check(t, p.StartAction(t.Context(), resetSent))
	st, err := p.ActionState(resetSent)
	check(t, err)
	if st.Status != plugin.ActionError || !strings.Contains(st.Message, "未重置") || len(p.memSent["x"]) != 1 {
		t.Fatal(st)
	}
	sent, err := load[map[string]sentRecord](s.sent("x"))
	check(t, err)
	if len(sent) != 1 {
		t.Fatal(sent)
	}
}

func TestOldTurnFailureCannotReleaseNewSlot(t *testing.T) {
	p, m := setup(t, nil, "old.png", "new.png", "other.png")
	ctx := conversation("", "session")
	s := p.settings()
	tool := p.Tools()[1].(*sendTool)
	tool.deliver = func(context.Context, llm.ImagePart) error {
		p.Stop()
		check(t, p.Init(plugin.InitContext{StateDir: filepath.Dir(s.root), Clock: m, Reload: true}, nil))
		send(t, p, ctx, "new", "")
		return errors.New("failed")
	}
	if _, err := tool.Execute(plugin.WithSessionID(t.Context(), "session"), []byte(`{"photo":"old"}`)); err == nil {
		t.Fatal("delivery should fail")
	}
	send(t, p, ctx, "other", "上限")
}
