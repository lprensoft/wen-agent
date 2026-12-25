package album

import (
	"context"
	"errors"
	"maps"

	"slices"
	"strings"
	"time"

	"wen/internal/clock"
	"wen/internal/i18n"
	"wen/internal/plugin"
)

const (
	inspectAlbum = "inspect_album"
	resetSent    = "reset_sent"
	captionNow   = "caption_photos"
)

func (p *Plugin) Actions() []plugin.ActionDef {
	return []plugin.ActionDef{
		{Key: inspectAlbum, Label: "看看相册", Description: "查看可发送的照片、分组和无法使用的文件。照片目录：", Detail: p.settings().root},
		{Key: captionNow, Label: "生成照片说明", Description: "给还没写说明的照片（含收藏的照片）生成画面说明，每次最多 20 张，优先使用辅助模型。生成的说明可在角色状态页修改。"},
		{Key: resetSent, Label: "重置已发记录", Description: "清除所有人格的照片发送记录并解除冷却，保留说明和「她的一天」。此操作不可撤销。"},
	}
}

func (p *Plugin) ActionState(key string) (plugin.ActionState, error) {
	if key != inspectAlbum && key != resetSent && key != captionNow {
		return plugin.ActionState{}, plugin.UnknownAction(p.settings().lang, key)
	}
	p.actMu.Lock()
	defer p.actMu.Unlock()
	if st, ok := p.actions[key]; ok {
		return st, nil
	}
	return plugin.ActionState{Status: plugin.ActionIdle}, nil
}

func (p *Plugin) StartAction(ctx context.Context, key string) error {
	s := p.settings()
	if key != inspectAlbum && key != resetSent && key != captionNow {
		return plugin.UnknownAction(s.lang, key)
	}
	p.actMu.Lock()
	if current := p.settings(); !current.active || current.generation != s.generation {
		p.actMu.Unlock()
		return errors.New(i18n.T(s.lang, "plugin.album.not_ready", "相册尚未就绪。"))
	}
	if p.actions == nil {
		p.actions = make(map[string]plugin.ActionState)
	}
	if key == captionNow {
		if s.completeImages == nil {
			msg := i18n.T(s.lang, "plugin.album.caption_no_model", "看图辅助调用当前不可用，无法生成照片说明。")
			p.actions[key] = plugin.ActionState{Status: plugin.ActionError, Message: msg}
			p.actMu.Unlock()
			return errors.New(msg)
		}
		if p.cancelCapAct != nil {
			p.cancelCapAct()
		}
		p.capSeq++
		seq := p.capSeq
		work, cancel := context.WithTimeout(clock.With(context.Background(), clock.From(ctx)), captionActionTimeout)
		p.cancelCapAct = cancel
		p.actions[key] = plugin.ActionState{Status: plugin.ActionPending, Message: i18n.T(s.lang, "plugin.album.caption_running", "正在生成照片说明 …")}
		p.capWG.Add(1)
		p.actMu.Unlock()
		go func() {
			defer p.capWG.Done()
			defer cancel()
			okN, failN, err := p.runCaptionBatch(work, s, s.at(work), captionManualLimit, false)
			p.actMu.Lock()
			defer p.actMu.Unlock()
			if seq != p.capSeq || p.actions == nil {
				return
			}
			p.cancelCapAct = nil
			p.actions[captionNow] = p.captionResult(s.lang, okN, failN, err)
		}()
		return nil
	}
	p.actions[key] = plugin.ActionState{Status: plugin.ActionPending}
	if key == resetSent {
		// 同步重置只处理小型记录文件，Stop 后不再发布旧操作的结果。
		actions := p.actions
		p.actMu.Unlock()
		result := p.resetResult(s)
		p.actMu.Lock()
		actions[key] = result
		p.actMu.Unlock()
		return nil
	}
	if p.cancelInspect != nil {
		p.cancelInspect()
	}
	p.inspectSeq++
	seq := p.inspectSeq
	if p.inspectRunning == 0 {
		p.inspectDone = make(chan struct{})
	}
	p.inspectRunning++
	work, cancel := context.WithTimeout(clock.With(context.Background(), clock.From(ctx)), time.Minute)
	p.cancelInspect = cancel
	p.actMu.Unlock()
	go func() {
		defer cancel()
		msg, err := p.inspect(work, s)
		if err == nil {
			err = work.Err()
		}
		p.finishInspect(seq, s, msg, err)
	}()
	return nil
}

func (p *Plugin) finishInspect(seq uint64, s settings, msg string, err error) {
	p.actMu.Lock()
	defer p.actMu.Unlock()
	p.inspectRunning--
	if p.inspectRunning == 0 {
		close(p.inspectDone)
		p.inspectDone = nil
	}
	// 超时的旧任务也可能晚于新任务退出，只认启动时的代次。
	if seq != p.inspectSeq {
		return
	}
	p.cancelInspect = nil
	st := plugin.ActionState{Status: plugin.ActionDone, Message: msg}
	if err != nil {
		st = plugin.ActionState{Status: plugin.ActionError, Message: s.stateError(s.lang, err).Error()}
	}
	p.actions[inspectAlbum] = st
}

// captionResult 界面错误展示优先级：进行中 > 预算与写盘同时失败（两件事都说清）>
// 进度读坏 / 写盘失败 > 单纯预算到限 > 服务未就绪 > 一般错误。
func (p *Plugin) captionResult(lang string, okN, failN int, err error) plugin.ActionState {
	switch {
	case errors.Is(err, errCaptionBusy):
		return plugin.ActionState{Status: plugin.ActionError, Message: i18n.T(lang, "plugin.album.caption_busy", "已有一批照片正在生成说明，请稍后再试。")}
	case errors.Is(err, plugin.ErrBudgetExceeded) && (errors.Is(err, errCaptionWrite) || errors.Is(err, errCaptionBookRead)):
		return plugin.ActionState{Status: plugin.ActionError, Message: i18n.Tf(lang, "plugin.album.caption_budget_write_failed", "本月模型预算已达上限，且自动标注进度同时写入失败（已生成 %d 张），上次执行时刻未能落盘，已进入退避。请先处理磁盘空间或权限问题。", okN)}
	case errors.Is(err, errCaptionBookRead):
		return plugin.ActionState{Status: plugin.ActionError, Message: i18n.T(lang, "plugin.album.caption_book_bad", "自动说明进度文件 caption_auto.json 损坏或无法读取，已停止本次生成（未继续调用模型）。请检查或移除该文件后再试。")}
	case errors.Is(err, errCaptionWrite):
		return plugin.ActionState{Status: plugin.ActionError, Message: i18n.T(lang, "plugin.album.caption_write_failed", "照片说明或自动标注进度写入磁盘失败（磁盘已满或权限不足），已停止本批生成并进入退避，未继续调用模型。请处理磁盘或权限后再试。")}
	case errors.Is(err, plugin.ErrBudgetExceeded):
		return plugin.ActionState{Status: plugin.ActionError, Message: i18n.Tf(lang, "plugin.album.caption_partial_budget", "本月模型预算已达上限。本次已生成 %d 张的说明。", okN)}
	case errors.Is(err, plugin.ErrTurnNotStarted):
		return plugin.ActionState{Status: plugin.ActionError, Message: i18n.T(lang, "plugin.album.caption_not_started", "服务还没准备好，本次没有开始，请稍后再试。")}
	case err != nil || okN == 0 && failN > 0:
		return plugin.ActionState{Status: plugin.ActionError, Message: i18n.Tf(lang, "plugin.album.caption_failed", "没能生成照片说明（已生成 %d 张，%d 张失败）。请确认所选模型支持看图，且服务额度可用。", okN, failN)}
	}
	msg := i18n.Tf(lang, "plugin.album.caption_done", "已为 %d 张照片生成说明。", okN)
	if okN == 0 && failN == 0 {
		msg = i18n.T(lang, "plugin.album.caption_none", "没有需要生成说明的照片。")
	} else if failN > 0 {
		msg = i18n.Tf(lang, "plugin.album.caption_done_some", "已为 %d 张照片生成说明，另有 %d 张没能生成（可稍后再试或手动填写）。", okN, failN)
	}
	return plugin.ActionState{Status: plugin.ActionDone, Message: msg}
}

func (s settings) domainLabel(tag string) string {
	if tag == "" {
		return i18n.T(s.lang, "plugin.album.shared", "共享域")
	}
	return tag
}

func (p *Plugin) resetResult(s settings) plugin.ActionState {
	failed, err := p.resetAll(s)
	if err == nil {
		return plugin.ActionState{Status: plugin.ActionDone, Message: i18n.T(s.lang, "plugin.album.done", "已重置所有人格的照片发送记录。说明和「她的一天」已保留。")}
	}
	i18n.Logf(s.lang, "log.album.reset", "重置相册发送记录失败：%v", err)
	msg := i18n.T(s.lang, "plugin.album.enumerate", "无法列出可见域，未重置发送记录。")
	if len(failed) > 0 {
		for i, tag := range failed {
			failed[i] = s.domainLabel(tag)
		}
		msg = i18n.Tf(s.lang, "plugin.album.failed_domains", "以下可见域未能重置发送记录：%s", strings.Join(failed, ", "))
	}
	return plugin.ActionState{Status: plugin.ActionError, Message: msg}
}

func (p *Plugin) inspect(ctx context.Context, s settings) (string, error) {
	c, err := p.verify(ctx, s)
	if err != nil {
		return "", err
	}
	tags, err := p.domains(s)
	if err != nil {
		return "", err
	}
	cc, err := p.scanCollected(ctx, s, tags)
	if err != nil {
		return "", err
	}
	c.issues = append(c.issues, cc.issues...)
	for _, ph := range cc.photos {
		if _, err := p.readAny(ctx, s, ph); err != nil {
			if ctx.Err() != nil {
				return "", ctx.Err()
			}
			reason := s.invalidImage()
			if errors.Is(err, errTooBig) {
				reason = i18n.T(s.lang, "plugin.album.too_big", "超过 5 MB")
			}
			c.issues = append(c.issues, ph.ID+" · "+reason)
			continue
		}
		c.photos = append(c.photos, ph)
	}
	groups := map[string]int{}
	for _, ph := range c.photos {
		groups[ph.folder]++
	}
	// 这里没有对话轮次，不能去调 ScopeDecider 裁决实际人格可读白名单（既有状态依赖，
	// 也可能带副作用）。各域计数口径明确取「本域标签与共享照片」，并在输出里写明提示，
	// 不与「里人格跨域读表」后的实际可发清单混淆。
	lines := []string{
		s.root,
		s.collect,
		i18n.Tf(s.lang, "plugin.album.total", "相册：共 %d 张", len(c.photos)),
		i18n.T(s.lang, "plugin.album.count_note", "以下各域按「本域与共享照片」统计；若当前人格还能跨域读到其它人格（如里人格读表人格），实际可发清单以对话内列表为准。"),
	}
	now := s.at(ctx)
	for _, tag := range tags {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		sent, err := p.readSent(s, tag)
		if err != nil {
			s.stateError(s.lang, err)
			lines = append(lines, i18n.Tf(s.lang, "plugin.album.domain_error", "%s：无法读取发送记录。", s.domainLabel(tag)))
			continue
		}
		sc := plugin.Scope{Write: tag, Read: []string{tag}}
		cooling, total := 0, 0
		for _, ph := range c.photos {
			// 手动照片各域共享；收藏照片只有当前域可读时才计入本域的可发与冷却。
			if ph.collected && !sc.CanRead(ph.collectTag) {
				continue
			}
			total++
			if sent[ph.ID].cooling(now, s.days) {
				cooling++
			}
		}
		lines = append(lines, i18n.Tf(s.lang, "plugin.album.count", "%s：可发 %d 张，冷却中 %d 张。", s.domainLabel(tag), total-cooling, cooling))
	}
	for _, folder := range slices.Sorted(maps.Keys(groups)) {
		label := folder
		if label == "" {
			label = i18n.T(s.lang, "plugin.album.root", "未分组")
		}
		lines = append(lines, i18n.Tf(s.lang, "plugin.album.group", "%s：%d 张", label, groups[folder]))
	}
	if len(c.issues) > 0 {
		lines = append(lines, i18n.T(s.lang, "plugin.album.skipped", "已跳过的文件或目录"))
		lines = append(lines, c.issues...)
	}
	return strings.Join(lines, "\n"), nil
}
