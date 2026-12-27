package telegrambot

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"wen/internal/i18n"
	"wen/internal/imbot"
	"wen/internal/llm"

	"wen/internal/mdtext"
)

// mdOffTTL 是「该用户的消息不能用 MarkdownV2 发」判定的有效期，过期后重新探测。
// 解析失败通常是某段特定内容触发的，不该让整个会话永久退回纯文本。
const mdOffTTL = 6 * time.Hour

// maxRetryAfter 是限流重试愿意等的上限。超过这个时长说明被限得很重，
// 等下去只会把整轮对话拖死，不如记日志放弃这一条。
const maxRetryAfter = 30 * time.Second

// send 把文本发到 Telegram：默认转成 MarkdownV2，解析失败时按用户降级为纯文本
// 重发，消息不丢；限流（429）按官方给的秒数等一次再重试。
func (p *Plugin) send(ctx context.Context, chatID, text, replyTo string) {
	p.mu.Lock()
	format, client := p.format, p.client
	p.mu.Unlock()

	useMD := format != formatPlain && p.markdownAllowed(chatID)

	// 分段在转换之前做：按原始 markdown 切能保住代码块围栏的完整性，
	// 而转义后的文本里围栏已经带上反斜杠，认不出来了
	chunks := mdtext.ChunkMarkdown(text, chunkLimit)
	total := len(chunks)
	for i, chunk := range chunks {
		if total > 1 {
			chunk = fmt.Sprintf("(%d/%d) %s", i+1, total, chunk)
		}

		var err error
		if useMD {
			err = p.sendMessage(ctx, client, chatID, toMarkdownV2(p.langOf(), chunk), "MarkdownV2", replyTo)
			var ae *apiError
			if errors.As(err, &ae) && ae.isParseError() {
				// 转换漏了某个字符：记住并当场降级纯文本重发，这一条不能丢
				p.disableMarkdown(chatID)
				useMD = false
				i18n.Logf(p.langOf(), "log.telegram.markdown_downgraded", "telegram_bot: MarkdownV2 解析失败（%s），对 %s 降级为纯文本（%v 后重新探测）",
					ae.Description, chatID, mdOffTTL)
				err = p.sendMessage(ctx, client, chatID, mdtext.ToPlainText(p.langOf(), chunk), "", replyTo)
			}
		} else {
			err = p.sendMessage(ctx, client, chatID, mdtext.ToPlainText(p.langOf(), chunk), "", replyTo)
		}

		// 限流：官方给了等待秒数，等一次再试一次。其余错误不重试——
		// 失败往往会连着失败，重试只是雪上加霜
		var ae *apiError
		if errors.As(err, &ae) && ae.RetryAfter > 0 {
			wait := time.Duration(ae.RetryAfter) * time.Second
			if wait <= maxRetryAfter {
				i18n.Logf(p.langOf(), "log.telegram.rate_limited", "telegram_bot: 触发限流，%v 后重试", wait)
				sleepCtx(ctx, wait)
				if useMD {
					err = p.sendMessage(ctx, client, chatID, toMarkdownV2(p.langOf(), chunk), "MarkdownV2", replyTo)
				} else {
					err = p.sendMessage(ctx, client, chatID, mdtext.ToPlainText(p.langOf(), chunk), "", replyTo)
				}
			}
		}
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			i18n.Logf(p.langOf(), "log.telegram.send_failed", "telegram_bot: 发送失败: %v", err)
		}
		// 只有第一段挂在原消息上回复，后续段落各自独立，免得刷一屏引用
		replyTo = ""
	}
}

// sendImage 用 sendPhoto 发一张图。照片上传上限 10 MB，这里只发工作目录里
// 已校验过的 PNG / JPEG / GIF（单张 5 MB），不会触发分片上传。
func (p *Plugin) sendImage(ctx context.Context, chatID, replyTo string, img llm.ImagePart) error {
	p.mu.Lock()
	client := p.client
	p.mu.Unlock()

	fields := map[string]string{"chat_id": chatID}
	if rp := replyParameters(replyTo); rp != "" {
		fields["reply_parameters"] = rp
	}
	return p.apiCallMultipart(ctx, client, "sendPhoto", fields, "photo", img.FileName(), img.Data, nil)
}

// sendFile 用 sendDocument 发一个普通文件。Telegram 上传上限 50 MB，统一限制
// 已经更严，不会触发分片上传。
func (p *Plugin) sendFile(ctx context.Context, chatID, replyTo string, f llm.FilePart) error {
	p.mu.Lock()
	client := p.client
	p.mu.Unlock()

	fields := map[string]string{"chat_id": chatID}
	if rp := replyParameters(replyTo); rp != "" {
		fields["reply_parameters"] = rp
	}
	return p.apiCallMultipart(ctx, client, "sendDocument", fields, "document", f.FileName(), f.Data, nil)
}

// sendVoice 用 sendVoice 把 MP3 作为原生语音气泡发出（Telegram 的 sendVoice 接受 MP3）。
// 上传大小取 imbot.MaxFileBytes（20 MB，比 Telegram 50 MB 上限保守）。非平台业务错误
// （断连、响应丢失等）表示平台是否已收到不确定，映射为 ErrMediaDeliveryUnknown。
func (p *Plugin) sendVoice(ctx context.Context, chatID, replyTo string, v llm.FilePart) error {
	if len(v.Data) == 0 {
		return fmt.Errorf("%s", i18n.T(p.langOf(), "plugin.telegram_bot.voice.empty", "语音内容为空，无法发送"))
	}
	if len(v.Data) > imbot.MaxFileBytes {
		return fmt.Errorf("%s", i18n.T(p.langOf(), "plugin.telegram_bot.voice.too_large", "语音超过大小上限，无法发送"))
	}
	p.mu.Lock()
	client := p.client
	p.mu.Unlock()

	name := v.FileName()
	if strings.ToLower(filepath.Ext(name)) != ".mp3" {
		name = strings.TrimSuffix(name, filepath.Ext(name)) + ".mp3"
	}
	fields := map[string]string{"chat_id": chatID}
	if rp := replyParameters(replyTo); rp != "" {
		fields["reply_parameters"] = rp
	}
	err := p.apiCallMultipart(ctx, client, "sendVoice", fields, "voice", name, v.Data, nil)
	if err != nil {
		var ae *apiError
		if !errors.As(err, &ae) {
			return fmt.Errorf("%w: %v", imbot.ErrMediaDeliveryUnknown, err)
		}
	}
	return err
}

// replyParameters 把回复凭据转成 Bot API 的 reply_parameters；凭据不是数字时忽略。
func replyParameters(replyTo string) string {
	if replyTo == "" {
		return ""
	}
	id, err := strconv.ParseInt(replyTo, 10, 64)
	if err != nil {
		return ""
	}
	raw, _ := json.Marshal(map[string]any{
		"message_id":                  id,
		"allow_sending_without_reply": true,
	})
	return string(raw)
}

// sendMessage 发一条消息。parseMode 为空表示纯文本。
// onPreview 把正在写的回复显示成草稿（sendMessageDraft，Bot API 9.3 起，仅私聊）。
// 草稿是 30 秒的临时预览，正式回复照常用 sendMessage 发，发出后草稿自动消失。
//
// 同一轮用同一个 draft_id，变化才是带动画的更新；取入站消息的 message_id，它在这个
// 聊天里唯一且非零。草稿按纯文本发：写到一半的 markdown 转成 MarkdownV2 多半解析失败，
// 正式回复才走格式。失败只记日志——预览丢一次无所谓，正式回复不受影响。
func (p *Plugin) onPreview(ctx context.Context, msg imbot.Message, text string) {
	chatID, err := strconv.ParseInt(msg.UserID, 10, 64)
	if err != nil {
		return
	}
	draftID, _ := strconv.ParseInt(msg.ReplyTo, 10, 64)
	if draftID == 0 {
		draftID = 1
	}
	text = mdtext.ToPlainText(p.langOf(), text)
	if r := []rune(text); len(r) > previewLimit {
		text = string(r[:previewLimit]) + "…"
	}
	p.mu.Lock()
	client := p.client
	p.mu.Unlock()
	params := map[string]any{"chat_id": chatID, "draft_id": draftID, "text": text}
	if err := p.apiCall(ctx, client, "sendMessageDraft", params, nil); err != nil && ctx.Err() == nil {
		i18n.Logf(p.langOf(), "log.telegram.preview_failed", "telegram_bot: 草稿预览失败（忽略）: %v", err)
	}
}

// previewLimit 是草稿的字数上限：官方是解析后 4096 字，留些余量给省略号与 emoji 的双字长。
const previewLimit = 4000

func (p *Plugin) sendMessage(ctx context.Context, client *http.Client, chatID, text, parseMode, replyTo string) error {
	params := map[string]any{
		"chat_id": chatID,
		"text":    text,
		// 回复里常带链接（如文档地址），预览图会把聊天界面撑得很长
		"link_preview_options": map[string]any{"is_disabled": true},
	}
	if parseMode != "" {
		params["parse_mode"] = parseMode
	}
	if replyTo != "" {
		if id, err := strconv.ParseInt(replyTo, 10, 64); err == nil {
			params["reply_parameters"] = map[string]any{
				"message_id": id,
				// 被回复的消息可能已被删除，那时不该整条发不出去
				"allow_sending_without_reply": true,
			}
		}
	}
	return p.apiCall(ctx, client, "sendMessage", params, nil)
}

// sendChatAction 发「正在输入」状态。它 5 秒自动消失，失败无所谓，只记调试信息。
func (p *Plugin) sendChatAction(ctx context.Context, chatID string) {
	p.mu.Lock()
	client := p.client
	p.mu.Unlock()
	params := map[string]any{"chat_id": chatID, "action": "typing"}
	if err := p.apiCall(ctx, client, "sendChatAction", params, nil); err != nil && ctx.Err() == nil {
		i18n.Logf(p.langOf(), "log.telegram.typing_failed", "telegram_bot: 发送输入状态失败: %v", err)
	}
}

// markdownAllowed 查询该用户的 MarkdownV2 能力缓存（默认允许，失败后在 TTL 内关闭）。
func (p *Plugin) markdownAllowed(chatID string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	until, ok := p.mdOff[chatID]
	if !ok {
		return true
	}
	if time.Now().After(until) {
		delete(p.mdOff, chatID)
		return true
	}
	return false
}

func (p *Plugin) disableMarkdown(chatID string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.mdOff[chatID] = time.Now().Add(mdOffTTL)
}
