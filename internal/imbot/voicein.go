package imbot

import (
	"context"
	"errors"
	"strings"
	"time"

	"wen/internal/i18n"
	"wen/internal/plugin"
)

// asrTurnTimeout 是单条入站语音转写的超时上限。转写在按用户串行的 worker 里做，
// 不阻塞其它用户，但也不能让一条坏语音无限挂住这个用户的队列。
const asrTurnTimeout = 90 * time.Second

// transcribeItems 在按用户串行处理阶段把待转写语音转成文字并拼进正文。
// 返回 false 表示这条消息已经在本地给出回执，不再进入模型轮次。
// 无论哪条分支离开，msg.Audio 都会被清空，绝不落盘或发给模型。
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

	actx, cancel := context.WithTimeout(ctx, asrTurnTimeout)
	defer cancel()
	var transcripts []string
	for _, f := range items {
		if len(f.Data) == 0 {
			continue
		}
		text, err := c.cfg.TranscribeAudio(actx, f.Data, f.FileName())
		if err != nil {
			if errors.Is(err, plugin.ErrSpeechUnavailable) {
				if strings.TrimSpace(msg.Text) == "" {
					c.send(ctx, *msg, i18n.T(lang, "imbot.voice_unsupported", "暂不支持语音消息，请发文字。"))
					return false
				}
				return true
			}
			if errors.Is(err, plugin.ErrBudgetExceeded) {
				c.send(ctx, *msg, i18n.T(lang, "imbot.voice_budget",
					"本月额度已达上限，这条语音暂未转写，请调整预算或稍后再试，也可以打字告诉我。"))
				return false
			}
			i18n.Logf(lang, "log.imbot.asr_failed", "%s: 语音转写失败: %v", c.cfg.PluginName, err)
			c.send(ctx, *msg, i18n.T(lang, "imbot.voice_failed",
				"这条语音没能转写成功，请稍后再试或打字告诉我。"))
			return false
		}
		if t := strings.TrimSpace(text); t != "" {
			transcripts = append(transcripts, i18n.T(lang, "imbot.voice_prefix", "【语音】")+t)
		}
	}

	voiceText := strings.Join(transcripts, "\n")
	if strings.TrimSpace(voiceText) == "" {
		c.send(ctx, *msg, i18n.T(lang, "imbot.voice_empty", "没听清这条语音，能再说一次或打字告诉我吗？"))
		return false
	}
	msg.Text = strings.TrimSpace(msg.Text)
	if msg.Text != "" {
		msg.Text = msg.Text + "\n" + voiceText
	} else {
		msg.Text = voiceText
	}
	return true
}
