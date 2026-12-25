package album

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"wen/internal/i18n"
	"wen/internal/plugin"
)

const (
	stateSection    = "album"
	maxCaptionRunes = 200
	stateMaxRows    = 20
	stateBudget     = 48 << 10
)

func (p *Plugin) StatusLines(lang string) []string {
	s := p.settings()
	if s.root == "" {
		return nil
	}
	c, err := p.photosFor(context.Background(), s, plugin.Scope{})
	if err != nil {
		return []string{s.stateError(lang, err).Error()}
	}
	if len(c.photos) == 0 {
		return []string{i18n.Tf(lang, "plugin.album.empty", "相册还是空的。照片目录：%s", s.root)}
	}
	tags, err := p.domains(s)
	if err != nil {
		return []string{s.stateError(lang, err).Error()}
	}
	if len(tags) > 1 {
		return []string{i18n.Tf(lang, "plugin.album.total", "相册：共 %d 张", len(c.photos))}
	}
	sent, err := p.readSent(s, "")
	if err != nil {
		return []string{s.stateError(lang, err).Error()}
	}
	n := 0
	for _, ph := range c.photos {
		if sent[ph.ID].SentCount == 0 {
			n++
		}
	}
	return []string{i18n.Tf(lang, "plugin.album.status", "相册：共 %d 张（未发 %d 张）", len(c.photos), n)}
}

// 只截短展示文案，编辑框必须保留完整原文。
func preview(text string, limit int) string {
	if len(text) <= limit {
		return text
	}
	cut := limit - len("…")
	for !utf8.RuneStart(text[cut]) {
		cut--
	}
	return text[:cut] + "…"
}

func (p *Plugin) State(q plugin.StateQuery) []plugin.StateSection {
	if q.PinnedOnly {
		return nil
	}
	s := p.settings()
	if s.root == "" {
		return nil
	}
	title := i18n.T(q.Lang, "plugin.album.title", "相册")
	now := q.Now()
	var out []plugin.StateSection
	tags, err := p.domains(s)
	if err != nil {
		s.stateError(q.Lang, err)
		return nil
	}
	domainBudget := (stateBudget - 2) / len(tags) // 留出最外层数组的括号
	anyPhotos := false
	for _, tag := range tags {
		dc, dcErr := p.photosForDomain(context.Background(), s, tag)
		if dcErr != nil {
			s.stateError(q.Lang, dcErr)
			return nil
		}
		photos := dc.photos
		if len(photos) > 0 {
			anyPhotos = true
		}
		if q.Row != "" {
			i := slices.IndexFunc(photos, func(ph photo) bool { return ph.ID == q.Row })
			if i < 0 {
				continue
			}
			photos = photos[i : i+1]
		}
		sent, readErr := p.readSent(s, tag)
		if readErr != nil {
			s.stateError(q.Lang, readErr)
			sent = nil
		}
		items := s.items(photos, sent, now)
		slices.SortFunc(items, func(a, b item) int {
			if a.cooling != b.cooling {
				if a.cooling {
					return -1
				}
				return 1
			}
			if (a.sent.SentCount > 0) != (b.sent.SentCount > 0) {
				if a.sent.SentCount > 0 {
					return -1
				}
				return 1
			}
			if n := b.sent.LastSentAt.Compare(a.sent.LastSentAt); n != 0 {
				return n
			}
			return strings.Compare(a.ID, b.ID)
		})
		sec := plugin.StateSection{Key: stateSection, Title: title, Domain: tag}
		if readErr != nil {
			sec.Summary = i18n.T(q.Lang, "plugin.album.damaged", "无法读取发送记录，暂时只显示照片。")
		}
		// JSON 编码长度包含编辑描述、字段原值和转义开销，保守覆盖核心的文本字节计量。
		// 先给表头和 More 留足空间，单行定向查询不受列表预算限制。
		if len(items) > 0 {
			sec.UpdatedAt = items[0].sent.LastSentAt
		}
		sec.More = len(items)
		header, _ := json.Marshal(sec)
		remaining := domainBudget - len(header) - len(`,"rows":[]`) - 1 // 域之间的逗号
		for _, it := range items {
			if len(sec.Rows) >= stateMaxRows {
				break
			}
			caption := preview(it.caption, 96)
			row := plugin.StateRow{ID: it.ID, Value: caption, Detail: preview(it.ID, 64), Meta: i18n.T(q.Lang, "plugin.album.new", "未发过")}
			row.Edits = []plugin.StateEdit{{
				Op: "caption", Label: i18n.T(q.Lang, "plugin.album.edit", "编辑说明"),
				Fields: []plugin.StateField{{Key: "caption", Type: plugin.StateFieldText, Value: it.caption, MaxLen: maxCaptionRunes,
					Label: i18n.T(q.Lang, "plugin.album.caption", "共用说明，留空恢复文件名")}},
			}}
			if readErr != nil {
				row.Meta = i18n.T(q.Lang, "plugin.album.unknown", "状态未知")
				row.Edits = append(row.Edits, plugin.StateEdit{Op: "repair", Danger: true,
					Label:   i18n.T(q.Lang, "plugin.album.repair", "备份并重置"),
					Confirm: i18n.T(q.Lang, "plugin.album.repair_confirm", "备份损坏的记录并重置这张照片？本域其他照片只保留可恢复的记录。")})
			} else if it.sent.SentCount > 0 {
				row.Meta = i18n.Tf(q.Lang, "plugin.album.sent", "已发 %d 次，可再发", it.sent.SentCount)
				if it.cooling {
					row.Meta = i18n.Tf(q.Lang, "plugin.album.cooling", "已发 %d 次，冷却中", it.sent.SentCount)
				}
				row.Edits = append(row.Edits, plugin.StateEdit{Op: "reset", Danger: true,
					Label:   i18n.T(q.Lang, "plugin.album.reset", "重置已发记录"),
					Confirm: i18n.T(q.Lang, "plugin.album.confirm", "重置当前人格对这张照片的发送记录？")})
			}
			if it.collected && it.collectTag == tag {
				// 只在照片所属的那个域展示移除：跨域可见的共享收藏若在这里给按钮，
				// 后端按所属域校验会让按钮一点就报错。
				row.Edits = append(row.Edits, plugin.StateEdit{Op: "remove", Danger: true,
					Label:   i18n.T(q.Lang, "plugin.album.remove_collected", "移出相册"),
					Confirm: i18n.T(q.Lang, "plugin.album.remove_confirm", "把这张收藏的照片移出相册？会删掉相册里存的那份图片，已发出的历史记录保留。")})
			}
			if q.Row == "" {
				encoded, _ := json.Marshal(row)
				cost := len(encoded) + 1
				if cost > remaining {
					break
				}
				remaining -= cost
			}
			sec.Rows = append(sec.Rows, row)
			sec.More--
		}
		if len(photos) == 0 {
			sec.Empty = i18n.Tf(q.Lang, "plugin.album.empty", "相册还是空的。照片目录：%s", s.root)
		}
		out = append(out, sec)
	}
	if !anyPhotos {
		return []plugin.StateSection{{Key: stateSection, Title: title, Empty: i18n.Tf(q.Lang, "plugin.album.empty", "相册还是空的。照片目录：%s", s.root)}}
	}
	if q.Row != "" && len(out) == 0 {
		return nil
	}
	return out
}

func (s settings) stateError(lang string, err error) error {
	i18n.Logf(s.lang, "log.album.state", "读写相册状态失败：%v", err)
	return errors.New(i18n.T(lang, "plugin.album.error", "无法读写相册，请检查目录和记录文件。"))
}

func (p *Plugin) EditState(req plugin.StateEditRequest) error {
	s := p.settings()
	invalid := errors.New(i18n.T(req.Lang, "plugin.album.target", "没有要修改的照片或操作。"))
	if s.base == "" || req.Section != stateSection {
		return invalid
	}
	tags, err := p.domains(s)
	if err != nil {
		return s.stateError(req.Lang, err)
	}
	if !slices.Contains(tags, req.Domain) {
		return invalid
	}
	c, err := p.photosForDomain(context.Background(), s, req.Domain)
	if err != nil {
		return s.stateError(req.Lang, err)
	}
	i := slices.IndexFunc(c.photos, func(ph photo) bool { return ph.ID == req.Row })
	if i < 0 {
		return invalid
	}
	target := c.photos[i]
	p.storeMu.Lock()
	defer p.storeMu.Unlock()
	switch req.Op {
	case "caption":
		caption, ok := req.Values["caption"]
		if !ok {
			return invalid
		}
		if !req.Touched("caption") {
			return nil
		}
		caption = strings.TrimSpace(caption)
		if utf8.RuneCountInString(caption) > maxCaptionRunes {
			return errors.New(i18n.Tf(req.Lang, "plugin.album.caption_too_long", "照片说明最多 %d 字。", maxCaptionRunes))
		}
		captions, err := load[map[string]string](s.captions)
		if err != nil {
			return s.stateError(req.Lang, err)
		}
		if captions == nil {
			captions = make(map[string]string)
		}
		var clearBook captionBook
		if caption == "" {
			// 清空说明要往进度文件写防补回标记：先用严格读取校验 caption_auto.json，
			// 损坏时在任何写入之前报错退出，绝不拿空进度覆盖掉别人的清空记录。
			clearBook, err = loadCaptionBookFile(s.captionState)
			if err != nil {
				return s.stateError(req.Lang, err)
			}
		}
		if caption == "" {
			clearBook.Done[req.Row] = stampKey(target.stamp)
			// 先落防补回标记再清空说明：即使第二步失败，留下的也是原说明 + 标记，不会丢说明后漏标。
			if err = writeCaptionState(s.captionState, clearBook); err != nil {
				return s.stateError(req.Lang, err)
			}
			delete(captions, req.Row)
		} else {
			captions[req.Row] = caption
		}
		if err = save(s.captions, captions); err != nil {
			return s.stateError(req.Lang, err)
		}
	case "remove":
		if !target.collected || target.collectTag != req.Domain {
			return invalid
		}
		if err := os.Remove(filepath.Join(target.dir, target.rel)); err != nil && !os.IsNotExist(err) {
			return s.stateError(req.Lang, err)
		}
		_ = os.Remove(target.dir)
		captions, err := load[map[string]string](s.captions)
		if err != nil {
			return s.stateError(req.Lang, err)
		}
		if captions != nil {
			delete(captions, req.Row)
			if err = save(s.captions, captions); err != nil {
				return s.stateError(req.Lang, err)
			}
		}
		if sent, sentErr := p.sentLocked(s, req.Domain); sentErr == nil {
			if _, ok := sent[req.Row]; ok {
				delete(sent, req.Row)
				if err := save(s.sent(req.Domain), sent); err != nil {
					return s.stateError(req.Lang, err)
				}
			}
		}
		delete(p.memSent[req.Domain], req.Row)
	case "reset", "repair":
		sent, err := p.sentLocked(s, req.Domain)
		if req.Op == "repair" {
			if err == nil {
				return invalid
			}
			if err = backupDamaged(s.sent(req.Domain), sent); err != nil {
				return s.stateError(req.Lang, err)
			}
		} else {
			if err != nil {
				return s.stateError(req.Lang, err)
			}
			if sent[req.Row].SentCount == 0 {
				return invalid
			}
		}
		delete(sent, req.Row)
		if err = save(s.sent(req.Domain), sent); err != nil {
			return s.stateError(req.Lang, err)
		}
		delete(p.memSent[req.Domain], req.Row)
	default:
		return invalid
	}
	return nil
}

func (p *Plugin) DayEvents(q plugin.DayQuery) []plugin.DayEvent {
	s := p.settings()
	if s.base == "" {
		return nil
	}
	now := s.now()
	var out []plugin.DayEvent
	var present map[string]bool
	for _, tag := range plugin.ReadDomains(s.base, plugin.Scope{}) {
		events, err := load[[]event](s.history(tag))
		if err != nil {
			s.stateError(q.Lang, err)
			continue
		}
		for _, e := range recent(events, now) {
			at := e.At.In(now.Location())
			if at.Format(time.DateOnly) != q.Date {
				continue
			}
			if present == nil {
				present = make(map[string]bool)
				if c, err := p.photosFor(context.Background(), s, plugin.Scope{}); err == nil {
					for _, ph := range c.photos {
						present[ph.ID] = true
					}
				}
			}
			text := i18n.Tf(q.Lang, "plugin.album.day", "发了一张照片：%s", e.Name)
			if e.Note != "" {
				text = i18n.Tf(q.Lang, "plugin.album.day_note", "发了一张照片：%s（%s）", e.Name, e.Note)
			}
			ev := plugin.DayEvent{At: at, Kind: "photo", Text: text, Domain: tag}
			if present[e.ID] {
				ev.Ref = &plugin.DayEventRef{Section: stateSection, Row: e.ID}
			}
			out = append(out, ev)
		}
	}
	return out
}
