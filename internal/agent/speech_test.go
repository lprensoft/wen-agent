package agent

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"wen/internal/llm"
	"wen/internal/plugin"
	"wen/internal/session"
	"wen/internal/usage"
)

func TestSpeechClosuresBudgetGateAndASRUsage(t *testing.T) {
	var hits atomic.Int32
	remote := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if strings.HasSuffix(r.URL.Path, "/audio/speech") {
			_, _ = w.Write([]byte("mp3"))
			return
		}
		_, _ = w.Write([]byte(`{"text":"早上好","usage":{"prompt_tokens":5,"completion_tokens":2,"total_tokens":7}}`))
	}))
	defer remote.Close()

	ag, _ := budgetAgent(t, &mockProvider{}, budgetSettings(10, usage.OverBlockAll), 10)
	if _, err := ag.SynthesizeSpeech(context.Background(), llm.TTSConfig{BaseURL: remote.URL, Model: "m", Voice: "v"}, "你好"); !errors.Is(err, plugin.ErrBudgetExceeded) {
		t.Fatalf("TTS 预算拦截应报 ErrBudgetExceeded: %v", err)
	}
	if _, err := ag.TranscribeAudio(context.Background(), llm.ASRConfig{BaseURL: remote.URL, Model: "m"}, []byte("x"), "a.oga"); !errors.Is(err, plugin.ErrBudgetExceeded) {
		t.Fatalf("ASR 预算拦截应报 ErrBudgetExceeded: %v", err)
	}
	if n := hits.Load(); n != 0 {
		t.Fatalf("预算超限时不得发出 HTTP 请求，实际 %d 次", n)
	}

	ag2, _ := budgetAgent(t, &mockProvider{}, budgetSettings(10000, usage.OverBlockAll), 0)
	data, err := ag2.SynthesizeSpeech(context.Background(), llm.TTSConfig{BaseURL: remote.URL, Model: "m", Voice: "v"}, "你好")
	if err != nil || string(data) != "mp3" {
		t.Fatalf("TTS 调用失败: %q %v", data, err)
	}
	b := ag2.usageBudget.Load()
	if st := b.Status(time.Now()); st.SpentTokens != 0 {
		t.Fatalf("TTS 没有 token 用量回传，不应虚构入账: %+v", st)
	}
	text, err := ag2.TranscribeAudio(context.Background(), llm.ASRConfig{BaseURL: remote.URL, Model: "whisper"}, []byte("oga"), "a.oga")
	if err != nil || text != "早上好" {
		t.Fatalf("ASR 调用失败: %q %v", text, err)
	}
	if st := b.Status(time.Now()); st.SpentTokens != 7 {
		t.Fatalf("ASR usage 应按 KindHelper 入账 7 tokens: %+v", st)
	}
}

type replyAudioPlugin struct{}

func (replyAudioPlugin) Name() string                                  { return "reply_audio_test_plugin" }
func (replyAudioPlugin) Description() string                           { return "测试出站语音" }
func (replyAudioPlugin) Init(plugin.InitContext, map[string]any) error { return nil }
func (replyAudioPlugin) SystemPrompt() string                          { return "" }
func (replyAudioPlugin) Tools() []plugin.Tool                          { return []plugin.Tool{replyAudioTool{}} }

type replyAudioTool struct{}

func (replyAudioTool) Name() string        { return "speak_test" }
func (replyAudioTool) Description() string { return "测试发语音" }
func (replyAudioTool) Schema() json.RawMessage {
	return json.RawMessage(`{"type":"object","properties":{}}`)
}

func (replyAudioTool) Execute(ctx context.Context, _ json.RawMessage) (string, error) {
	fn := plugin.ReplyAudioFrom(ctx)
	if fn == nil {
		return "", errors.New("缺少 ReplyAudio 回调")
	}
	return "已说出", fn(llm.FilePart{Name: "voice.mp3", MediaType: "audio/mpeg", Data: []byte("mp3-payload")})
}

func TestReplyAudioSavedOnNextAssistantNotSentToModel(t *testing.T) {
	store, id := newTestSession(t)
	mp := &mockProvider{turns: []mockTurn{
		{toolCalls: []llm.ToolCall{{ID: "c1", Name: "speak_test", Arguments: []byte(`{}`)}}},
		{content: "嗯，我在"},
	}}
	ag := New(mp, newTestManager(t, replyAudioPlugin{}), store, Options{Model: "m", MaxTurns: 5})

	var evAudio []llm.FilePart
	ag.Run(context.Background(), id, "跟我说句话", func(ev Event) {
		if ev.Type == EventMedia && len(ev.Audio) > 0 {
			evAudio = append(evAudio, ev.Audio...)
		}
	})
	_, history, err := store.Get(id)
	if err != nil {
		t.Fatal(err)
	}
	var withAudio []session.StoredMessage
	for _, m := range history {
		if len(m.Audio) > 0 {
			withAudio = append(withAudio, m)
			if m.Content != "嗯，我在" || m.Role != llm.RoleAssistant {
				t.Fatalf("语音应挂在下一条 assistant 消息上: %+v", m)
			}
		}
		if m.Role == llm.RoleAssistant && m.Content == "" && len(m.Audio) > 0 {
			t.Fatal("不应为语音造空 assistant 消息")
		}
	}
	if len(withAudio) != 1 || len(withAudio[0].Audio) != 1 {
		t.Fatalf("带语音的 assistant 消息数不对: %d", len(withAudio))
	}
	ref := withAudio[0].Audio[0]
	if ref.Data != nil || ref.Stored == "" || ref.MediaType != "audio/mpeg" || ref.Size != 11 {
		t.Fatalf("语音引用格式不对: %+v", ref)
	}
	if got, err := store.ReadFile(id, ref.Stored); err != nil || string(got) != "mp3-payload" {
		t.Fatalf("落盘语音读回不符: %q %v", got, err)
	}
	if len(evAudio) != 1 || evAudio[0].Stored != ref.Stored {
		t.Fatalf("SSE media 事件应携带 Audio 引用: %+v", evAudio)
	}

	// 第二次模型请求的上下文中不得出现语音附件引用
	if len(mp.reqs) < 2 {
		t.Fatalf("模型请求次数不足: %d", len(mp.reqs))
	}
	for _, m := range mp.reqs[1].Messages {
		for _, f := range m.Files {
			if f.Stored == ref.Stored || strings.HasPrefix(f.Name, "voice") {
				t.Fatalf("语音不应进入模型请求文件字段: %+v", f)
			}
		}
	}
}

func TestReplyAudioUnfinishedTurnCreatesNoEmptyAssistant(t *testing.T) {
	store, id := newTestSession(t)
	fail := &secondCallErrorProvider{firstTool: llm.ToolCall{ID: "c1", Name: "speak_test", Arguments: []byte(`{}`)}}
	ag := New(fail, newTestManager(t, replyAudioPlugin{}), store, Options{Model: "m", MaxTurns: 5})
	ag.Run(context.Background(), id, "说话", func(Event) {})
	_, history, err := store.Get(id)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range history {
		if len(m.Audio) > 0 {
			t.Fatalf("轮次未走完不得把语音挂到空消息上: %+v", m)
		}
		if m.Role == llm.RoleAssistant && m.Content == "" && len(m.ToolCalls) == 0 {
			t.Fatalf("不应造空 assistant 消息: %+v", m)
		}
	}
}

type secondCallErrorProvider struct {
	firstTool llm.ToolCall
	calls     int
}

func (p *secondCallErrorProvider) ChatStream(_ context.Context, _ llm.ChatRequest) (<-chan llm.StreamEvent, error) {
	p.calls++
	ch := make(chan llm.StreamEvent, 2)
	if p.calls == 1 {
		ch <- llm.StreamEvent{Type: llm.EventToolCalls, ToolCalls: []llm.ToolCall{p.firstTool}}
	} else {
		ch <- llm.StreamEvent{Type: llm.EventError, Err: errors.New("model boom")}
	}
	close(ch)
	return ch, nil
}
