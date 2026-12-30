package telegrambot

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"strings"
	"time"
)

const (
	apiTimeout      = 30 * time.Second
	longPollTimeout = 50 * time.Second
)

// apiError 是 Telegram 返回的业务错误（HTTP 状态码也一并带上，便于日志排查）。
type apiError struct {
	Code        int
	Description string
	// RetryAfter 是限流（429）时官方给出的等待秒数，0 表示没给。
	RetryAfter int
}

func (e *apiError) Error() string {
	if e.RetryAfter > 0 {
		return fmt.Sprintf("Telegram 报错 %d: %s（建议 %d 秒后重试）", e.Code, e.Description, e.RetryAfter)
	}
	return fmt.Sprintf("Telegram 报错 %d: %s", e.Code, e.Description)
}

// isParseError 判定「MarkdownV2 解析失败」。转义漏了一个字符就是这个错，
// 消息会整条发不出去，因此要能识别出来当场降级为纯文本重发。
func (e *apiError) isParseError() bool {
	return e.Code == 400 && strings.Contains(strings.ToLower(e.Description), "can't parse entities")
}

// isConflict 判定「已设置 webhook」。getUpdates 与 webhook 互斥，这时长轮询
// 永远收不到消息，必须让用户知道原因而不是干等。
func (e *apiError) isConflict() bool { return e.Code == 409 }

// tokenRedactedError 把错误字符串里的 Bot Token 替换成 ***，同时用 Unwrap 保留
// 原始错误链（errors.As / errors.Is 仍能找到 *url.Error、*apiError 与底层哨兵，
// Timeout() 等接口经 errors.As 沿链查找也不受影响）。
type tokenRedactedError struct {
	err   error
	token string
}

func (e *tokenRedactedError) Error() string { return strings.ReplaceAll(e.err.Error(), e.token, "***") }

func (e *tokenRedactedError) Unwrap() error { return e.err }

// redactTokenErr 在 Telegram 网络边界统一脱敏：URL 形如 /bot<token>/ 或 /file/bot<token>/，
// 传输失败时 *url.Error 会把完整 URL 拼进字符串。只在字符串真的含 token 时才包装。
func redactTokenErr(err error, token string) error {
	if err == nil || token == "" || !strings.Contains(err.Error(), token) {
		return err
	}
	return &tokenRedactedError{err: err, token: token}
}

// apiCall 调一次 Bot API。out 为 nil 时丢弃 result。
// client 分开传：长轮询要用超时更长的那个。
func (p *Plugin) apiCall(ctx context.Context, client *http.Client, method string, params, out any) error {
	p.mu.Lock()
	base, token := p.apiBase, p.token
	p.mu.Unlock()
	if token == "" {
		return fmt.Errorf("尚未配置 Bot Token")
	}

	var rd io.Reader
	if params != nil {
		raw, err := json.Marshal(params)
		if err != nil {
			return err
		}
		rd = bytes.NewReader(raw)
	}
	url := base + "/bot" + token + "/" + method
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, rd)
	if err != nil {
		return redactTokenErr(err, token)
	}
	if params != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := client.Do(req)
	if err != nil {
		return redactTokenErr(err, token)
	}
	defer resp.Body.Close()
	raw, rerr := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if rerr != nil {
		return redactTokenErr(rerr, token)
	}
	return decodeAPIResult(method, raw, resp.StatusCode, out, token)
}

// apiCallMultipart 以 multipart/form-data 调一次 Bot API（发送文件用）。
func (p *Plugin) apiCallMultipart(ctx context.Context, client *http.Client, method string, fields map[string]string, fileField, fileName string, fileData []byte, out any) error {
	p.mu.Lock()
	base, token := p.apiBase, p.token
	p.mu.Unlock()
	if token == "" {
		return fmt.Errorf("尚未配置 Bot Token")
	}

	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	for k, v := range fields {
		if err := mw.WriteField(k, v); err != nil {
			return err
		}
	}
	fw, err := mw.CreateFormFile(fileField, fileName)
	if err != nil {
		return err
	}
	if _, err := fw.Write(fileData); err != nil {
		return err
	}
	if err := mw.Close(); err != nil {
		return err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/bot"+token+"/"+method, &buf)
	if err != nil {
		return redactTokenErr(err, token)
	}
	req.Header.Set("Content-Type", mw.FormDataContentType())
	resp, err := client.Do(req)
	if err != nil {
		return redactTokenErr(err, token)
	}
	defer resp.Body.Close()
	raw, rerr := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if rerr != nil {
		return redactTokenErr(rerr, token)
	}
	return decodeAPIResult(method, raw, resp.StatusCode, out, token)
}

// decodeAPIResult 解析 Bot API 的统一信封。所有交给调用方的错误在源头就脱敏：
// *apiError 以原生未包装类型返回（errors.As 取出的 Description 本身已脱敏），
// 非 JSON 正文先对完整字符串替换 Token 再 truncate，杜绝 Token 横跨截断点露出前缀。
func decodeAPIResult(method string, raw []byte, status int, out any, token string) error {
	redact := func(s string) string {
		if token == "" {
			return s
		}
		return strings.ReplaceAll(s, token, "***")
	}
	var env struct {
		OK          bool            `json:"ok"`
		Result      json.RawMessage `json:"result"`
		ErrorCode   int             `json:"error_code"`
		Description string          `json:"description"`
		Parameters  struct {
			RetryAfter int `json:"retry_after"`
		} `json:"parameters"`
	}
	if err := json.Unmarshal(raw, &env); err != nil {
		return fmt.Errorf("%s 响应无法解析（HTTP %d）: %s", method, status, truncate(redact(string(raw)), 200))
	}
	if !env.OK {
		code := env.ErrorCode
		if code == 0 {
			code = status
		}
		return &apiError{Code: code, Description: redact(env.Description), RetryAfter: env.Parameters.RetryAfter}
	}
	if out != nil && len(env.Result) > 0 {
		if err := json.Unmarshal(env.Result, out); err != nil {
			return redactTokenErr(fmt.Errorf("%s 结果无法解析: %w", method, err), token)
		}
	}
	return nil
}

// update 是 getUpdates 返回的一条更新。图片取 photo 的最大尺寸或 image/*
// 的 document；其余媒体暂不下载。
type update struct {
	UpdateID int64          `json:"update_id"`
	Message  *updateMessage `json:"message"`
}

type updateMessage struct {
	MessageID int64 `json:"message_id"`
	Date      int64 `json:"date"`
	Chat      struct {
		ID   int64  `json:"id"`
		Type string `json:"type"` // private / group / supergroup / channel
	} `json:"chat"`
	Text    string `json:"text"`
	Caption string `json:"caption"`
	Photo   []struct {
		FileID   string `json:"file_id"`
		FileSize int64  `json:"file_size"`
		Width    int    `json:"width"`
		Height   int    `json:"height"`
	} `json:"photo"`
	Document *struct {
		FileID   string `json:"file_id"`
		FileName string `json:"file_name"`
		MimeType string `json:"mime_type"`
		FileSize int64  `json:"file_size"`
	} `json:"document"`
	Voice *voiceAttachment `json:"voice"`
}

type voiceAttachment struct {
	FileID   string `json:"file_id"`
	FileSize int64  `json:"file_size"`
	MimeType string `json:"mime_type"`
	Duration int    `json:"duration"`
}

// downloadFile 通过 getFile 取 file_path，再下载文件内容；超过 limit 直接拒绝，
// 不把大文件读进内存。
func (p *Plugin) downloadFile(ctx context.Context, fileID string, limit int64) ([]byte, error) {
	data, _, err := p.downloadFileWithPath(ctx, fileID, limit)
	return data, err
}

// downloadFileWithPath 与 downloadFile 相同，另外返回 Telegram 给的 file_path，
// 供语音消息按真实落盘后缀（.oga 等）拼转写文件名。
func (p *Plugin) downloadFileWithPath(ctx context.Context, fileID string, limit int64) ([]byte, string, error) {
	var info struct {
		FilePath string `json:"file_path"`
	}
	if err := p.apiCall(ctx, p.client, "getFile", map[string]any{"file_id": fileID}, &info); err != nil {
		return nil, "", err
	}
	if info.FilePath == "" {
		return nil, "", fmt.Errorf("getFile 未返回 file_path")
	}
	p.mu.Lock()
	base, token, client := p.apiBase, p.token, p.client
	p.mu.Unlock()
	if token == "" {
		return nil, "", fmt.Errorf("尚未配置 Bot Token")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet,
		base+"/file/bot"+token+"/"+info.FilePath, nil)
	if err != nil {
		return nil, "", redactTokenErr(err, token)
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, "", redactTokenErr(err, token)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, "", fmt.Errorf("下载文件失败（HTTP %d）", resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, "", redactTokenErr(err, token)
	}
	if int64(len(data)) > limit {
		return nil, "", fmt.Errorf("文件超过 %d MB", limit>>20)
	}
	return data, info.FilePath, nil
}

func truncate(s string, max int) string {
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	return string(r[:max]) + "…"
}
