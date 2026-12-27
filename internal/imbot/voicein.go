package imbot

import (
	"context"
	"errors"
	"strings"
	"time"

	"wen/internal/i18n"
	"wen/internal/plugin"
)

// asrTurnTimeout 是**每一段**语音转写的独立超时上限（不是所有段共用一个总预算，
// 否则前一段慢掉后后面的段还没开始就已过期）。转写在按用户串行的 worker 里做，
// 不加跨用户锁；外层仍受 Core 生命周期取消信号约束。
const asrTurnTimeout = 90 * time.Second

// transcribeItems 在按用户串行处理阶段把待转写语音转成文字并拼进正文。
// 返回 false 表示这条消息已经在本地给出回执、不再进入模型轮次；返回 true 时
// msg.Text 已合并所有成功转出的片段与原文字，失败的片段不会把成功片段或文字吞掉。
// 顺序约定：正文始终是「原 msg.Text（非空时）+ 换行 + 按到达顺序拼接的成功转写片段」。
// 无论哪条分支离开，msg.Audio 都被清空：正常路径只在内存流转，不进会话、不发给模型。
func (c *Core) transcribeItems(ctx context.Context, msg *Message) bool {
	items := msg.Audio
	msg.Audio = nil
	if len(items) == 0 {
		return true
	}
	lang := c.cfg.Lang
	if c.cfg.TranscribeAudio == nil {
		if strings.TrimSpace(msg.Text) == "" {
			c.send(ctx, *msg, i18n.T(lang, "imbot.voice_unsupported", "暂不支持语音消息，请发文字。"))
			return false
		}
		return true
	}

	// 对面是真人发来的语音：预算闸门必须按交互判定（如 skip_background 策略只停后台时
	// 不能误拦真人语音）。只改局部变量派生的 ctx，不改变调用方后续普通逻辑的标记。
	actxParent := plugin.WithInteractive(ctx)
	hasUserText := strings.TrimSpace(msg.Text) != ""
	var (
		transcripts    []string
		sawFailure     bool
		sawPartial     bool // 有未产出文本的片段（失败、空转写或空字节），但另有片段转写成功
		budgetHit      bool
		unavailableHit bool
	)
	for _, f := range items {
		if ctx.Err() != nil {
			sawFailure = true
			sawPartial = true
			break
		}
		if len(f.Data) == 0 {
			// 畸形输入（空字节片段）稳健跳过，不调用转写也不 panic。
			sawPartial = true
			continue
		}
		actx, cancel := context.WithTimeout(actxParent, asrTurnTimeout)
		text, err := c.cfg.TranscribeAudio(actx, f.Data, f.FileName())
		cancel()
		if err != nil {
			switch {
			case errors.Is(err, plugin.ErrSpeechUnavailable):
				unavailableHit = true
			case errors.Is(err, plugin.ErrBudgetExceeded):
				// 额度已到：不再继续烧后续片段。纯语音（不会有文字轮次）在这里给本地预算提示；
				// 带用户文字时留给模型轮次自己的预算闸门给出统一准确的超限说明，避免两条提示打架。
				budgetHit = true
				if !hasUserText {
					c.send(ctx, *msg, i18n.T(lang, "imbot.voice_budget",
						"本月额度已达上限，这条语音暂未转写，请调整预算或稍后再试，也可以打字告诉我。"))
				}
			default:
				sawFailure = true
				sawPartial = true
				i18n.Logf(lang, "log.imbot.asr_failed", "%s: 语音转写失败: %v", c.cfg.PluginName, err)
			}
			if unavailableHit || budgetHit {
				break
			}
			continue
		}
		if t := strings.TrimSpace(text); t != "" {
			transcripts = append(transcripts, i18n.T(lang, "imbot.voice_prefix", "【语音】")+t)
		} else {
			sawPartial = true
		}
	}

	voiceText := strings.Join(transcripts, "\n")
	if voiceText == "" {
		if hasUserText {
			if !budgetHit && !unavailableHit {
				// 失败与空转写各只发一次提示，再继续处理用户文字。预算拦截时不另发提示，
				// 由模型轮次入口的预算闸门给出统一的超限说明（ErrSpeechUnavailable 不提示）。
				if sawFailure {
					c.send(ctx, *msg, i18n.T(lang, "imbot.voice_failed_with_text",
						"这条语音没能转写成功，先处理你发来的文字。"))
				} else {
					c.send(ctx, *msg, i18n.T(lang, "imbot.voice_empty_text",
						"没听清这条语音，先处理你发来的文字。"))
				}
			}
			return true
		}
		// 纯语音且一段都没转出来：只回对应提示一次，不进模型轮次。
		switch {
		case budgetHit:
			return false // 预算提示已在循环里发过
		case unavailableHit:
			c.send(ctx, *msg, i18n.T(lang, "imbot.voice_unsupported", "暂不支持语音消息，请发文字。"))
		case sawFailure:
			c.send(ctx, *msg, i18n.T(lang, "imbot.voice_failed",
				"这条语音没能转写成功，请稍后再试或打字告诉我。"))
		default:
			c.send(ctx, *msg, i18n.T(lang, "imbot.voice_empty", "没听清这条语音，能再说一次或打字告诉我吗？"))
		}
		return false
	}

	// 至少转出了一段：部分片段没转出来时只补一条轻提示，避免用户误以为故意忽略；
	// 预算已发过提示时不重复发部分提示。随后照常合并成功文本进入后续轮次。
	if sawPartial && !budgetHit {
		c.send(ctx, *msg, i18n.T(lang, "imbot.voice_partial",
			"有几段语音没能转出来，先按听到的内容回复。"))
	}
	msg.Text = strings.TrimSpace(msg.Text)
	if msg.Text != "" {
		msg.Text = msg.Text + "\n" + voiceText
	} else {
		msg.Text = voiceText
	}
	return true
}
