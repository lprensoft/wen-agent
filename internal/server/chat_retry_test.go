package server

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"wen/internal/agent"
	"wen/internal/llm"
	"wen/internal/plugin"
	"wen/internal/session"
)

type chatTestProvider struct {
	steps [][]llm.StreamEvent
	calls int
}

func (p *chatTestProvider) ChatStream(_ context.Context, _ llm.ChatRequest) (<-chan llm.StreamEvent, error) {
	if p.calls >= len(p.steps) {
		return nil, errors.New("unexpected model call")
	}
	evs := p.steps[p.calls]
	p.calls++
	ch := make(chan llm.StreamEvent)
	go func() {
		defer close(ch)
		for _, ev := range evs {
			ch <- ev
		}
	}()
	return ch, nil
}

func parseChatTestSSE(t *testing.T, body string) []map[string]any {
	t.Helper()
	var out []map[string]any
	for _, line := range strings.Split(body, "\n") {
		if !strings.HasPrefix(line, "data: ") {
			continue
		}
		var ev map[string]any
		if err := json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &ev); err != nil {
			t.Fatalf("解析 SSE 帧失败: %v (%q)", err, line)
		}
		out = append(out, ev)
	}
	return out
}

func findChatTestEvent(events []map[string]any, typ string) map[string]any {
	for _, ev := range events {
		if ev["type"] == typ {
			return ev
		}
	}
	return nil
}

func TestChatRetryUsesStoredMessage(t *testing.T) {
	store, err := session.NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	meta, err := store.Create()
	if err != nil {
		t.Fatal(err)
	}
	p := &chatTestProvider{steps: [][]llm.StreamEvent{
		{{Type: llm.EventError, Err: &llm.APIError{Status: 500, Body: "down"}}},
		{{Type: llm.EventContentDelta, Content: "ok"}, {Type: llm.EventDone}},
	}}
	pm := plugin.NewManager(plugin.InitContext{}, "")
	ag := agent.New(p, pm, store, agent.Options{Model: "m", MaxTurns: 3})
	srv := New(ag, store, pm, nil, Options{})
	post := func(body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/api/chat", strings.NewReader(body))
		rec := httptest.NewRecorder()
		srv.chat(rec, req)
		return rec
	}

	rec := post(`{"session_id":"` + meta.ID + `","message":"hi"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("首次请求失败: %d %s", rec.Code, rec.Body.String())
	}
	errEv := findChatTestEvent(parseChatTestSSE(t, rec.Body.String()), "error")
	if errEv == nil || errEv["retryable"] != true {
		t.Fatalf("首次错误事件应可重试: %+v", errEv)
	}
	retryOf, _ := errEv["retry_of"].(string)
	if retryOf == "" {
		t.Fatalf("错误事件应带 retry_of: %+v", errEv)
	}

	// 重试请求带上的 message / images 必须被忽略：否则会再插一条用户消息或重新校验图片。
	junkImage := base64.StdEncoding.EncodeToString([]byte("junk"))
	again, _ := json.Marshal(map[string]any{
		"session_id": meta.ID,
		"retry_of":   retryOf,
		"message":    "ignored",
		"images": []map[string]string{
			{"media_type": "image/png", "data": junkImage},
		},
	})
	rec2 := post(string(again))
	if rec2.Code != http.StatusOK {
		t.Fatalf("重试请求失败: %d %s", rec2.Code, rec2.Body.String())
	}
	evs := parseChatTestSSE(t, rec2.Body.String())
	if findChatTestEvent(evs, "error") != nil || findChatTestEvent(evs, "done") == nil {
		t.Fatalf("重试应成功收尾: %s", rec2.Body.String())
	}
	_, msgs, err := store.Get(meta.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(msgs) != 2 {
		t.Fatalf("重试后应只有一条用户消息与一条回复: %d 条", len(msgs))
	}
	if msgs[0].Role != llm.RoleUser || msgs[0].Content != "hi" || len(msgs[0].Images) != 0 {
		t.Fatalf("原用户消息应保持不变且不带新附件: %+v", msgs[0])
	}
	if msgs[1].Role != llm.RoleAssistant || msgs[1].Content != "ok" {
		t.Fatalf("回复不对: %+v", msgs[1])
	}

	// 同一个 retry_of 不能重放已经成功的轮次。
	stale, _ := json.Marshal(map[string]any{"session_id": meta.ID, "retry_of": retryOf})
	rec3 := post(string(stale))
	err3 := findChatTestEvent(parseChatTestSSE(t, rec3.Body.String()), "error")
	if err3 == nil || err3["retryable"] == true || err3["retry_of"] != nil {
		t.Fatalf("过期重试应被拒绝且不可再重试: %+v", err3)
	}
	if p.calls != 2 {
		t.Fatalf("过期重试不该调用模型: %d 次", p.calls)
	}
}
