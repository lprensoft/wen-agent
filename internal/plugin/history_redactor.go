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
// 脱敏能力在 Register 时登记、由 Manager 持有并在初始化与配置重载后刷新，独立于
// 插件此刻是否启用：工具声明与执行仍受开关控制，但已经发出的提示可能让模型调用
// 一个刚被关掉工具，落盘前仍按工具声明的脱敏能力处理。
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
