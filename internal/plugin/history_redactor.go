package plugin

import (
	"bytes"
	"context"
	"encoding/json"

	"wen/internal/prompt"
)

// historyRedactedZH 是脱敏回调失败时的通用替身：回调 panic 时宁可用一句通用说明，
// 也不能把原始内容原样回退进会话历史。
const historyRedactedZH = "（工具结果已脱敏）"

// HistoryRedactor 是 ToolHistoryRedactor 的受保护快照：构造时绑上插件名与语言，
// 调用时统一走 safelyErr 隔离 panic，失败时返回安全占位而不是原文。
//
// 快照由 Manager.ToolSnapshot 在组装模型请求时取得，跟着那一次响应走——模型响应
// 期间插件被关闭，落盘脱敏仍然生效。
type HistoryRedactor struct {
	plugin string
	lang   string
	impl   ToolHistoryRedactor
}

// RedactArgs 返回写进会话历史的调用参数。回调拿到的是原始参数的副本，避免它在
// 原地改写字节切片时污染实际执行参数；回调 panic 或返回空内容时回退为合法的
// 空对象，绝不回退到原始参数。
func (r HistoryRedactor) RedactArgs(ctx context.Context, args json.RawMessage) json.RawMessage {
	input := bytes.Clone(args)
	out := input
	err := safelyErr(r.lang, r.plugin, "RedactHistoryArgs", func() error {
		out = r.impl.RedactHistoryArgs(ctx, input)
		return nil
	})
	if err != nil || len(out) == 0 {
		return json.RawMessage("{}")
	}
	return out
}

// RedactResult 返回写进会话历史的工具回执。参数同样传副本，回调 panic 时返回
// 通用脱敏占位，绝不回退到原始回执。
func (r HistoryRedactor) RedactResult(ctx context.Context, args json.RawMessage, result string) string {
	out := result
	err := safelyErr(r.lang, r.plugin, "RedactHistoryResult", func() error {
		out = r.impl.RedactHistoryResult(ctx, bytes.Clone(args), result)
		return nil
	})
	if err != nil {
		return prompt.T(r.lang, "prompt.core.tool_history_redacted", historyRedactedZH)
	}
	return out
}

// HistoryRedactorFor 返回当前启用插件里名为 name 的工具的历史脱敏快照。
// Agent 在工具实际执行后用它补上请求快照里可能还没有的脱敏能力。
func (m *Manager) HistoryRedactorFor(name string) (HistoryRedactor, bool) {
	lang := m.lang()
	for _, e := range enabledAs[Plugin](m) {
		var ts []Tool
		safely(lang, e.name, "Tools", func() { ts = e.impl.Tools() })
		for _, t := range ts {
			if t.Name() != name {
				continue
			}
			r, ok := t.(ToolHistoryRedactor)
			if !ok {
				return HistoryRedactor{}, false
			}
			return HistoryRedactor{plugin: e.name, lang: lang, impl: r}, true
		}
	}
	return HistoryRedactor{}, false
}
