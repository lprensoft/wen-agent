package album

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"wen/internal/i18n"
	"wen/internal/imbot"
	"wen/internal/llm"
	"wen/internal/pathsafe"
	"wen/internal/plugin"
	"wen/internal/prompt"
)

type sendTool struct {
	p       *Plugin
	deliver func(context.Context, llm.ImagePart) error
}

func (*sendTool) Name() string { return "send_photo" }

func (t *sendTool) Description() string {
	return prompt.T(t.p.settings().lang, "prompt.album.send.desc", "从本地相册给当前对话发一张照片。用 list_photos 查相对路径。遇到冷却或本轮上限时不要重试。")
}

func (t *sendTool) Schema() json.RawMessage {
	return json.RawMessage(prompt.T(t.p.settings().lang, "prompt.album.send.schema", `{"type":"object","properties":{
 "photo":{"type":"string","description":"相对路径、唯一文件名或去掉后缀的标题"},
 "note":{"type":"string","maxLength":60,"description":"记下为什么发这张照片，最多 60 字"}
 },"required":["photo"]}`))
}

func candidates(photos []photo, name string) []photo {
	// 保留合法的前导空格。依次尝试原样路径、文件名和去后缀的标题。
	var hits []photo
	for _, ph := range photos {
		if name == ph.ID {
			return []photo{ph}
		}
		if filepath.Base(ph.ID) == name {
			hits = append(hits, ph)
		}
	}
	if len(hits) > 0 {
		return hits
	}
	for _, ph := range photos {
		if ph.title == name {
			hits = append(hits, ph)
		}
	}
	if len(hits) > 0 {
		return hits
	}
	name = strings.ReplaceAll(strings.TrimSpace(name), "\\", "/")
	if name == "" {
		return nil
	}
	for _, ph := range photos {
		if name == ph.ID {
			return []photo{ph}
		}
		if strings.EqualFold(name, ph.ID) || strings.EqualFold(name, filepath.Base(ph.ID)) ||
			strings.EqualFold(name, ph.title) || strings.EqualFold(name, strings.TrimSuffix(ph.ID, filepath.Ext(ph.ID))) {
			hits = append(hits, ph)
		}
	}
	return hits
}

func (p *Plugin) match(ctx context.Context, s settings, photos []photo, name string) (photo, error) {
	hits := candidates(photos, name)
	if len(hits) == 1 {
		return hits[0], nil
	}
	var ids []string
	var hit photo
	if len(hits) > 1 {
		root, err := pathsafe.Real(s.root)
		if err != nil {
			return photo{}, s.readError(err)
		}
		for _, ph := range hits {
			if _, err := p.readPhoto(ctx, root, ph.ID); err != nil {
				if ctx.Err() != nil {
					return photo{}, ctx.Err()
				}
				continue
			}
			hit = ph
			ids = append(ids, ph.ID)
		}
	}
	switch len(ids) {
	case 0:
		return photo{}, errors.New(prompt.T(s.lang, "prompt.album.missing", "相册里找不到这张照片。请用 list_photos 查看可用路径。"))
	case 1:
		return hit, nil
	default:
		return photo{}, errors.New(prompt.Tf(s.lang, "prompt.album.ambiguous", "匹配到多张照片，请指定完整相对路径：%s", strings.Join(ids, ", ")))
	}
}

type sendKey struct{ domain, id string }

// 不持锁等待 IM。占用同域同图和本轮名额，确定未投递且网页未记录时归还名额。
func (p *Plugin) reserve(s settings, key sendKey, sid string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.cfg.active || p.cfg.generation != s.generation {
		return errors.New(prompt.T(s.lang, "prompt.album.stopped", "相册已停用或重新加载，未发送。"))
	}
	if sid != "" && p.turnSent[sid] >= s.perTurn {
		return errors.New(prompt.Tf(s.lang, "prompt.album.limit", "本轮最多发 %d 张相册照片，已达上限，请勿重试。", s.perTurn))
	}
	if p.sending[key] {
		return errors.New(prompt.T(s.lang, "prompt.album.busy", "这张照片正在发送，请勿重复发送。"))
	}
	if sid != "" {
		p.turnSent[sid]++
	}
	p.sending[key] = true
	return nil
}

func (p *Plugin) release(key sendKey, sid string, count bool, generation uint64) {
	p.mu.Lock()
	defer p.mu.Unlock()
	delete(p.sending, key)
	if !count && sid != "" && p.cfg.generation == generation {
		if p.turnSent[sid] > 1 {
			p.turnSent[sid]--
		} else {
			delete(p.turnSent, sid)
		}
	}
}

func (t *sendTool) Execute(ctx context.Context, raw json.RawMessage) (string, error) {
	var a struct{ Photo, Note string }
	s := t.p.settings()
	if err := json.Unmarshal(raw, &a); err != nil {
		return "", plugin.BadArgs(s.lang, err)
	}
	a.Note = strings.TrimSpace(a.Note)
	if utf8.RuneCountInString(a.Note) > 60 {
		return "", errors.New(prompt.T(s.lang, "prompt.album.long_note", "备注最多 60 字。"))
	}
	c, err := t.p.scan(ctx, s)
	if err != nil {
		return "", s.readError(err)
	}
	ph, err := t.p.match(ctx, s, c.photos, a.Photo)
	if err != nil {
		return "", err
	}
	key := sendKey{plugin.ScopeFrom(ctx).Write, ph.ID}
	sid := plugin.SessionIDFrom(ctx)
	if err = t.p.reserve(s, key, sid); err != nil {
		return "", err
	}
	count := false
	defer func() { t.p.release(key, sid, count, s.generation) }()
	sent, readErr := t.p.readSent(s, key.domain)
	if sent[ph.ID].cooling(s.at(ctx), s.days) {
		if s.days == 0 {
			return "", errors.New(prompt.T(s.lang, "prompt.album.once", "每张照片只能发一次，这张已发过，请勿重试。"))
		}
		return "", errors.New(prompt.Tf(s.lang, "prompt.album.wait", "这张照片还在冷却中，距上次发送须满 %d 天，请勿重试。", s.days))
	}
	if readErr != nil {
		return "", s.readError(readErr)
	}
	root, err := pathsafe.Real(s.root)
	if err != nil {
		return "", s.readError(err)
	}
	img, err := t.p.readPhoto(ctx, root, ph.ID)
	if err != nil {
		i18n.Logf(s.lang, "log.album.photo", "读取相册照片失败：%v", err)
		return "", errors.New(prompt.T(s.lang, "prompt.album.invalid", "照片无法读取或校验失败，未发送。"))
	}
	recorded := false
	if attach := plugin.ReplyMediaFrom(ctx); attach != nil {
		if err := attach(img); err != nil {
			i18n.Logf(s.lang, "log.album.attach", "相册照片记入会话失败：%v", err)
		} else {
			recorded = true
		}
	}
	err = t.deliver(ctx, img)
	unknown := errors.Is(err, imbot.ErrMediaDeliveryUnknown)
	saved := !unknown && recorded && errors.Is(err, imbot.ErrNoMediaChannel)
	count = recorded || err == nil || unknown
	confirmed := err == nil || saved
	var writeErr error
	if count {
		e := event{ID: ph.ID, Name: ph.caption, Note: a.Note, At: s.at(ctx)}
		writeErr = t.p.record(s, key.domain, e, confirmed)
		if writeErr != nil {
			i18n.Logf(s.lang, "log.album.save", "保存相册记录失败：%v", writeErr)
			if confirmed {
				return prompt.T(s.lang, "prompt.album.partial", "照片已经发出，但发送记录未完整保存，请勿重发。"), nil
			}
		}
	}
	if err == nil {
		return prompt.T(s.lang, "prompt.album.sent", "照片已发送。"), nil
	}
	if saved {
		return prompt.T(s.lang, "prompt.album.saved", "照片已留在当前对话里，没有可送达的消息通道。"), nil
	}
	i18n.Logf(s.lang, "log.album.send", "相册照片投递失败：%v", err)
	failure := deliveryError(s.lang, err, recorded)
	if writeErr != nil {
		return "", errors.New(prompt.Tf(s.lang, "prompt.album.record_failed", "%s发送记录未能保存，请勿重发。", failure.Error()))
	}
	return "", failure
}

func deliveryError(lang string, err error, recorded bool) error {
	var msg string
	switch {
	case errors.Is(err, imbot.ErrMediaDeliveryUnknown):
		return errors.New(prompt.T(lang, "prompt.album.unknown", "照片可能已送达，但平台没有确认，请勿重复发送。"))
	case errors.Is(err, imbot.ErrNoMediaChannel):
		msg = prompt.T(lang, "prompt.album.no_channel", "当前对话没有可送达的消息通道，照片没有发出。")
	case errors.Is(err, imbot.ErrMediaTargetUnavailable):
		msg = prompt.T(lang, "prompt.album.unavailable", "目标通道当前不可用，照片未送达。")
	case errors.Is(err, imbot.ErrMediaUnsupported):
		msg = prompt.T(lang, "prompt.album.unsupported", "这条通道不支持发送照片。")
	default:
		msg = prompt.T(lang, "prompt.album.failed", "照片投递失败，请检查通道配置。")
	}
	if recorded {
		msg = prompt.Tf(lang, "prompt.album.recorded", "%s照片已留在网页对话中，请勿重发。", msg)
	}
	return errors.New(msg)
}
