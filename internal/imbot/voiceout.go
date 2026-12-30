package imbot

import (
	"context"
	"sync/atomic"

	"wen/internal/llm"
	"wen/internal/plugin"
)

// turnVoiceDelivery 按轮次记录「本轮已经有语音真实交给外部通道」。
// 放在轮次 ctx 里（与 reactState 同形），工具执行是同步的，计数器原子操作兜底并发。
type turnVoiceDelivery struct{ count atomic.Int32 }

type turnVoiceDeliveryKey struct{}

func withTurnVoiceDelivery(ctx context.Context, d *turnVoiceDelivery) context.Context {
	return context.WithValue(ctx, turnVoiceDeliveryKey{}, d)
}

func markTurnVoiceDelivered(ctx context.Context) {
	if d, ok := ctx.Value(turnVoiceDeliveryKey{}).(*turnVoiceDelivery); ok && d != nil {
		d.count.Add(1)
	}
}

func turnVoiceDelivered(ctx context.Context) bool {
	d, ok := ctx.Value(turnVoiceDeliveryKey{}).(*turnVoiceDelivery)
	return ok && d != nil && d.count.Load() > 0
}

// SendTurnVoice 把一条语音发给这一轮该发给的人。出口判据与图片、文件一致：
// 前台 IM 轮次走被动回复（或分通道路由到目标通道），后台轮次推给绑定用户，
// 前台界面轮次（origin 为空）返回 ErrNoMediaChannel，由工具结合会话落盘结果判断。
func SendTurnVoice(ctx context.Context, v llm.FilePart) (err error) {
	// 只有真正投递成功（最终返回 nil）才登记：ErrNoMediaChannel（如 Web 只落盘）、
	// 不支持、投递失败或送达未知都不置位，避免吞掉无回复提示或错误说明。
	defer func() {
		if err == nil {
			markTurnVoiceDelivered(ctx)
		}
	}()
	origin := plugin.TurnOriginFrom(ctx)
	if origin != "" && IsChannel(origin) {
		if _, ok := turnMessageFrom(ctx); !ok {
			return ErrNoMediaChannel
		}
		sessionID := turnSessionFrom(ctx)
		if sessionID == "" {
			return ErrNoMediaChannel
		}
		target := Target(sessionID)
		if target == "" {
			target = origin
		}
		regMu.RLock()
		core := liveCores[target]
		regMu.RUnlock()
		if core == nil {
			return ErrMediaTargetUnavailable
		}
		if target == origin {
			return core.sendTurnVoice(ctx, v)
		}
		return core.pushVoiceTo(ctx, sessionID, v)
	}
	if origin == "" {
		return ErrNoMediaChannel
	}
	sessionID := plugin.SessionIDFrom(ctx)
	if sessionID == "" {
		return ErrNoMediaChannel
	}
	return deliverMedia(ctx, sessionID, func(c *Core, users []string) error {
		return c.pushVoiceUsers(ctx, users, v)
	})
}

func (c *Core) sendTurnVoice(ctx context.Context, v llm.FilePart) error {
	msg, ok := turnMessageFrom(ctx)
	if !ok {
		return ErrNoMediaChannel
	}
	sender, ok := c.cfg.Sender.(VoiceSender)
	if !ok {
		return ErrMediaUnsupported
	}
	if !c.Running() {
		return ErrNoMediaChannel
	}
	return sender.SendVoice(ctx, msg.UserID, msg.ReplyTo, v)
}

// pushVoiceTo 把语音发到路由指定的另一条通道，收件人选择与图片、文件一致。
func (c *Core) pushVoiceTo(ctx context.Context, sessionID string, v llm.FilePart) error {
	users, ok := c.recipientsFor(ctx, sessionID)
	if !ok {
		return ErrMediaTargetUnavailable
	}
	return c.pushVoiceUsers(ctx, users, v)
}

func (c *Core) pushVoiceUsers(ctx context.Context, users []string, v llm.FilePart) error {
	sender, ok := c.cfg.Sender.(VoiceSender)
	if !ok {
		return ErrMediaUnsupported
	}
	if !c.Running() {
		return ErrMediaTargetUnavailable
	}
	pctx, cancel := c.mediaCtx(ctx)
	defer cancel()
	var lastErr error
	sent := false
	for _, u := range users {
		if err := sender.SendVoice(pctx, u, "", v); err != nil {
			lastErr = err
			continue
		}
		sent = true
	}
	if sent {
		return nil
	}
	if lastErr != nil {
		return lastErr
	}
	return ErrMediaTargetUnavailable
}
