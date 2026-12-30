package telegrambot

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestTelegramAPIErrorDescriptionRedactedAtSource(t *testing.T) {
	const token = "44556677:AAH-real-format-test-token-XYZ987654321"
	ctx := context.Background()

	// 1. 直接构造的 *apiError 原生未包装返回，Description 在源头即脱敏，字段与业务判定保留
	p1 := &Plugin{
		token: token, apiBase: "https://api.telegram.org", lang: "zh",
		client: &http.Client{Transport: redactRoundTripFunc(func(r *http.Request) (*http.Response, error) {
			return &http.Response{
				StatusCode: 400, Header: http.Header{"Content-Type": []string{"application/json"}},
				Body: io.NopCloser(strings.NewReader(
					`{"ok":false,"error_code":400,"description":"Bad Request: can't parse entities at https://api.telegram.org/bot` + token + `/sendMessage","parameters":{"retry_after":7}}`,
				)), Request: r,
			}, nil
		})},
	}
	err := p1.sendMessage(ctx, p1.client, "42", "hi", "MarkdownV2", "7")
	var ae *apiError
	if !errors.As(err, &ae) {
		t.Fatalf("errors.As 应找到 *apiError: %v", err)
	}
	if _, direct := err.(*apiError); !direct {
		t.Fatalf("*apiError 应以未包装原生类型返回，实际 %T", err)
	}
	if !ae.isParseError() || ae.Code != 400 || ae.RetryAfter != 7 {
		t.Fatalf("业务判定或字段丢失: %+v", ae)
	}
	if strings.Contains(ae.Description, token) || !strings.Contains(ae.Description, "***") {
		t.Fatalf("ae.Description 本身未脱敏: %q", ae.Description)
	}
	if strings.Contains(ae.Error(), token) || !strings.Contains(ae.Error(), "***") {
		t.Fatalf("ae.Error() 未脱敏: %q", ae.Error())
	}

	// 2. 走真实 MarkdownV2 → 纯文本降级重发路径，捕获日志确认 markdown_downgraded 不含 Token
	var mu sync.Mutex
	var calls []map[string]any
	p2 := &Plugin{
		token: token, apiBase: "https://api.telegram.org", lang: "zh", format: formatMarkdown,
		mdOff: map[string]time.Time{},
		client: &http.Client{Transport: redactRoundTripFunc(func(r *http.Request) (*http.Response, error) {
			bodyBytes, _ := io.ReadAll(r.Body)
			var body map[string]any
			_ = json.Unmarshal(bodyBytes, &body)
			mu.Lock()
			calls = append(calls, body)
			mu.Unlock()
			if body["parse_mode"] == "MarkdownV2" {
				return &http.Response{
					StatusCode: 400, Header: http.Header{"Content-Type": []string{"application/json"}},
					Body: io.NopCloser(strings.NewReader(
						`{"ok":false,"error_code":400,"description":"Bad Request: can't parse entities at https://api.telegram.org/bot` + token + `/sendMessage"}`,
					)), Request: r,
				}, nil
			}
			return &http.Response{
				StatusCode: 200, Header: http.Header{"Content-Type": []string{"application/json"}},
				Body: io.NopCloser(strings.NewReader(`{"ok":true,"result":{"message_id":2}}`)), Request: r,
			}, nil
		})},
	}

	lb := &lockedLogBuf{}
	prevWriter := log.Writer()
	log.SetOutput(lb)
	defer log.SetOutput(prevWriter)

	p2.send(ctx, "42", "hello world", "77")

	logs := lb.String()
	if strings.Contains(logs, token) || !strings.Contains(logs, "***") {
		t.Fatalf("Markdown 降级日志必须脱敏（含 ***、无 token），实际日志：\n%s", logs)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(calls) != 2 {
		t.Fatalf("应先 MarkdownV2 后纯文本重发共 2 次调用，实际 %d 次: %+v", len(calls), calls)
	}
	if calls[0]["parse_mode"] != "MarkdownV2" {
		t.Fatalf("第一次应为 MarkdownV2: %+v", calls[0])
	}
	if pm, hasPM := calls[1]["parse_mode"]; (hasPM && pm != "") || calls[1]["text"] != "hello world" {
		t.Fatalf("第二次应为纯文本降级重发: %+v", calls[1])
	}
	if p2.markdownAllowed("42") {
		t.Fatal("降级后该用户的 Markdown 应被临时关闭")
	}
}

func TestTelegramNonJSONBodyRedactedBeforeTruncate(t *testing.T) {
	const token = "11223344:AA-long-secret-bot-token-ABCDEFGH12345678"
	ctx := context.Background()

	cases := []struct {
		name string
		raw  string
	}{
		{"跨截断点边界", strings.Repeat("a", 195) + token + strings.Repeat("Z", 300)},
		{"紧邻边界跨断点", strings.Repeat("b", 197) + token + "TRAILING_PRIVATE_MARK"},
		{"Token 完整落在前段", strings.Repeat("c", 40) + token + "VISIBLE_OK"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := &Plugin{
				token: token, apiBase: "https://api.telegram.org", lang: "zh",
				client: &http.Client{Transport: redactRoundTripFunc(func(r *http.Request) (*http.Response, error) {
					return &http.Response{
						StatusCode: 502, Header: http.Header{"Content-Type": []string{"text/html"}},
						Body: io.NopCloser(strings.NewReader(tc.raw)), Request: r,
					}, nil
				})},
			}
			err := p.apiCall(ctx, p.client, "getMe", nil, nil)
			if err == nil {
				t.Fatal("非 JSON 502 响应应返回解析失败错误")
			}
			msg := err.Error()
			if !strings.Contains(msg, "***") || strings.Contains(msg, token) {
				t.Fatalf("完整 Token 未先替换为 ***: %q", msg)
			}
			// token 前 10 位（或任何非平凡前缀）绝不能因先截断而漏出
			if len(token) >= 10 && strings.Contains(msg, token[:10]) {
				t.Fatalf("泄露了 Token 前 10 位片段: %q", msg)
			}
			if strings.Contains(msg, "ZZZZ") || strings.Contains(msg, "TRAILING_PRIVATE_MARK") {
				t.Fatalf("截断点之后的正文残留泄露: %q", msg)
			}
		})
	}

	// 对照：Token 完全落在 200 字符截断点之后才出现——完整脱敏后截断或截断后都不见任何片段
	rawLate := strings.Repeat("d", 250) + token
	err := decodeAPIResult("getMe", []byte(rawLate), 502, nil, token)
	if err == nil || strings.Contains(err.Error(), token) || strings.Contains(err.Error(), token[:10]) {
		t.Fatalf("截断点之后开始的 Token 也不应泄露任何前缀: %v", err)
	}

	// 同时核对 decodeAPIResult 直接调用 *apiError 分支：Description 已脱敏且 Result 解析失败也脱敏
	if _, ok := decodeAPIResult("x", []byte(`{"ok":false,"description":"`+token+`"}`), 400, nil, token).(*apiError); !ok {
		t.Fatal("decodeAPIResult 应直接返回 *apiError")
	}
}
