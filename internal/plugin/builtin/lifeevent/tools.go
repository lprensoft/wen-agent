package lifeevent

import (
	"context"
	"encoding/json"
	"errors"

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
	if inf == nil {
		p.mu.Unlock()
		return "", errorf(prompt.T(lang, "prompt.life_event.tool.err.no_event", toolErrNoEventZH))
	}
	if inf.recorded {
		p.mu.Unlock()
		return "", errorf(prompt.T(lang, "prompt.life_event.tool.err.already", toolErrAlreadyZH))
	}
	inf.text = text
	inf.recorded = true
	p.mu.Unlock()
	return prompt.Tf(lang, "prompt.life_event.tool.result", toolResultZH, text), nil
}
