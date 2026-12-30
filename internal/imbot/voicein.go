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
// msg.Text 已合并所有成功转出的片段与原文字，且原 msg.Images / msg.Files 原样保留，
// 失败的片段不会把成功片段或用户发来的其它内容吞掉。
// 顺序约定：正文始终是「原 msg.Text（非空时）+ 换行 + 按到达顺序拼接的成功转写片段」。
// 无论哪条分支离开，msg.Audio 都被清空：正常路径只在内存流转，不进会话、不发给模型。
func (c *Core) transcribeItems(ctx context.Context, msg *Message) bool {
	items := msg.Audio
	msg.Audio = nil
	if len(items) == 0 {
		return true
	}
	lang := c.cfg.Lang
	// 除了原文字，同批的图片与普通文件也算「还有其它内容」：语音没转出来时不能连它们一起丢。
	hasOtherContent := strings.TrimSpace(msg.Text) != "" || len(msg.Images) > 0 || len(msg.Files) > 0
	if c.cfg.TranscribeAudio == nil {
		if !hasOtherContent {
			c.send(ctx, *msg, i18n.T(lang, "imbot.voice_unsupported", "暂不支持语音消息，请发文字。"))
			return false
		}
		return true
	}

	// 对面是真人发来的语音：预算闸门必须按交互判定（如 skip_background 策略只停后台时
	// 不能误拦真人语音）。只改局部变量派生的 ctx，不改变调用方后续普通逻辑的标记。
	actxParent := plugin.WithInteractive(ctx)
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
				// 只置标志并停止后续片段：本地预算提示延后到确认不会进入模型轮次时再发一次，
				// 避免「本地发一条 + 模型轮次闸门再发一条」的重复预算提示。
				budgetHit = true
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
		if hasOtherContent {
			// 本地预算提示只放在「不会跑模型轮次」的分支里；返回 true 一律由轮次预算闸门负责。
			if !budgetHit && !unavailableHit {
				// 失败与空转写各只发一次提示（措辞不特指文字，兼容只有图片/文件的情况），
				// ErrSpeechUnavailable 不发提示，随后保留原文字与全部图片/文件继续进轮次。
				if sawFailure {
					c.send(ctx, *msg, i18n.T(lang, "imbot.voice_failed_with_text",
						"这条语音没能转写成功，先处理你发来的其他内容。"))
				} else {
					c.send(ctx, *msg, i18n.T(lang, "imbot.voice_empty_text",
						"没听清这条语音，先处理你发来的其他内容。"))
				}
			}
			return true
		}
		// 不会进入模型轮次：本地各分支只回一次提示（预算提示唯一的发送点在这里）。
		switch {
		case budgetHit:
			c.send(ctx, *msg, i18n.T(lang, "imbot.voice_budget",
				"本月额度已达上限，这条语音暂未转写，请调整预算或稍后再试，也可以打字告诉我。"))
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

	// 至少转出了一段、确定会进入模型轮次：本地预算提示一律不发（轮次若被预算拦截会统一报）；
	// 非预算的部分片段没转出来时补一条轻提示。随后照常合并成功文本并保留图片/文件。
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
