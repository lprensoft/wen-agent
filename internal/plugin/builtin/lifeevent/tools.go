package lifeevent

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"wen/internal/plugin"
	"wen/internal/prompt"
)

// errorf 是给模型看的工具错误：文本按语言取，用 errors.New 免得格式串被误读。
func errorf(s string) error { return errors.New(s) }

// recordTool 让模型在事件那一轮里先记下发生了什么。
//
// 事件的具体经过要落盘，但只有走到这一轮才知道模型心里想定的是哪件事：所以不是
// 插件提前去问模型（那要多醒一次模型），而是让它在同一次心跳里自己写下来。工具只
// 在发起方是心跳、且这个会话此刻确实有一件待收尾的事时可用。
type recordTool struct{ p *Plugin }

func (t *recordTool) Name() string { return "record_life_event" }

func (t *recordTool) Description() string {
	return prompt.T(t.p.langOf(), "prompt.life_event.tool.desc", toolDescZH)
}

func (t *recordTool) Schema() json.RawMessage {
	return json.RawMessage(prompt.T(t.p.langOf(), "prompt.life_event.tool.schema", toolSchemaZH))
}

func (t *recordTool) Execute(ctx context.Context, args json.RawMessage) (string, error) {
	lang := t.p.langOf()
	if plugin.TurnOriginFrom(ctx) != heartbeatOrigin {
		return "", errorf(prompt.T(lang, "prompt.life_event.tool.err.only_heartbeat", toolErrOnlyHeartbeatZH))
	}
	var a struct {
		Text string `json:"text"`
	}
	if err := json.Unmarshal(args, &a); err != nil {
		return "", plugin.BadArgs(lang, err)
	}
	text := condense(a.Text)
	if text == "" {
		return "", errorf(prompt.T(lang, "prompt.life_event.tool.err.empty", toolErrEmptyZH))
	}
	sid := plugin.SessionIDFrom(ctx)
	p := t.p
	p.mu.Lock()
	inf := p.inflight[sid]
	if inf == nil || !inf.active {
		p.mu.Unlock()
		return "", errorf(prompt.T(lang, "prompt.life_event.tool.err.no_event", toolErrNoEventZH))
	}
	if inf.recorded {
		p.mu.Unlock()
		return "", errorf(prompt.T(lang, "prompt.life_event.tool.err.already", toolErrAlreadyZH))
	}
	inf.text = text
	inf.recorded = true
	// 正文是在这一轮的可读范围里想定的：重试时范围可能变宽，按实际写入的范围记，
	// 否则只读旧范围的轮次也能看到这段从更宽范围得来的正文。
	inf.ev.Read = cloneRead(plugin.ScopeFrom(ctx).Read)
	p.mu.Unlock()
	return prompt.Tf(lang, "prompt.life_event.tool.result", toolResultZH, text), nil
}

// RedactHistoryArgs 把落进会话历史的那一份调用参数换成不含正文的替身。
// 事件正文该由 [最近发生的事] 按本轮可读域给出，不能靠历史里的工具参数绕过去。
func (t *recordTool) RedactHistoryArgs(_ context.Context, _ json.RawMessage) json.RawMessage {
	lang := t.p.langOf()
	b, err := json.Marshal(map[string]string{
		"text": prompt.T(lang, "prompt.life_event.tool.redacted_arg", toolRedactedArgZH),
	})
	if err != nil {
		return json.RawMessage("{}")
	}
	return b
}

// RedactHistoryResult 把成功回执里的正文换成不含正文的版本；其它回执（错误、
// 护栏拦下的提示）不含正文，原样保留。
func (t *recordTool) RedactHistoryResult(_ context.Context, args json.RawMessage, result string) string {
	var a struct {
		Text string `json:"text"`
	}
	if err := json.Unmarshal(args, &a); err != nil {
		return result
	}
	text := condense(a.Text)
	if text == "" || !strings.Contains(result, text) {
		return result
	}
	return prompt.T(t.p.langOf(), "prompt.life_event.tool.redacted_result", toolRedactedResultZH)
}

var _ plugin.ToolHistoryRedactor = (*recordTool)(nil)
