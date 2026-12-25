package album

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"wen/internal/atomicfile"
	"wen/internal/plugin"
)

type sentRecord struct {
	SentCount  int       `json:"sent_count"`
	LastSentAt time.Time `json:"last_sent_at"`
	LastNote   string    `json:"last_note,omitempty"`
}

func (r sentRecord) merge(other sentRecord) sentRecord {
	if other.LastSentAt.After(r.LastSentAt) {
		r.LastSentAt, r.LastNote = other.LastSentAt, other.LastNote
	}
	r.SentCount = max(r.SentCount, other.SentCount)
	return r
}

func (r sentRecord) cooling(now time.Time, days int) bool {
	return r.SentCount > 0 && (days == 0 || now.Sub(r.LastSentAt) < time.Duration(days)*24*time.Hour)
}

type event struct {
	ID   string    `json:"id"`
	Name string    `json:"name"`
	Note string    `json:"note,omitempty"`
	At   time.Time `json:"at"`
}

func recent(events []event, now time.Time) []event {
	cutoff := now.AddDate(0, 0, -90)
	events = slices.DeleteFunc(events, func(e event) bool { return e.At.IsZero() || e.At.Before(cutoff) })
	slices.SortStableFunc(events, func(a, b event) int { return a.At.Compare(b.At) })
	return events[max(0, len(events)-600):]
}

func (s settings) sent(tag string) string {
	return filepath.Join(plugin.DomainDir(s.base, tag), "sent.json")
}

func (s settings) history(tag string) string {
	return filepath.Join(plugin.DomainDir(s.base, tag), "history.json")
}

func load[T any](path string) (T, error) {
	var data T
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return data, nil
	}
	if err != nil {
		return data, err
	}
	err = json.Unmarshal(raw, &data)
	return data, err
}

func save(path string, data any) error {
	raw, err := json.MarshalIndent(data, "", "  ")
	if err != nil {
		return err
	}
	if err = os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	return atomicfile.WriteFile(path, raw, 0600)
}

// encoding/json 会把 null 悄悄解成零值。仅接受对象，修复时仍能逐项找回有效记录。
func decodeSent(raw []byte) (map[string]sentRecord, error) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		return nil, err
	}
	if fields == nil {
		return nil, fmt.Errorf("sent.json: %w", os.ErrInvalid)
	}
	records := make(map[string]sentRecord, len(fields))
	var firstErr error
	for id, data := range fields {
		data = bytes.TrimSpace(data)
		var r sentRecord
		var err error
		if len(data) == 0 || data[0] != '{' {
			err = os.ErrInvalid
		} else {
			err = json.Unmarshal(data, &r)
		}
		if err != nil {
			if firstErr == nil {
				firstErr = fmt.Errorf("sent.json[%q]: %w", id, err)
			}
			continue
		}
		records[id] = r
	}
	return records, firstErr
}

func loadSent(path string) (map[string]sentRecord, error) {
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return decodeSent(raw)
}

// 读、合并、写回一律持有 storeMu。落盘失败时仍以本进程见过的发送为准。
func (p *Plugin) sentLocked(s settings, tag string) (map[string]sentRecord, error) {
	sent, err := loadSent(s.sent(tag))
	if sent == nil || err != nil {
		sent = make(map[string]sentRecord)
	}
	for id, r := range p.memSent[tag] {
		sent[id] = r.merge(sent[id])
	}
	return sent, err
}

func (p *Plugin) readSent(s settings, tag string) (map[string]sentRecord, error) {
	p.storeMu.Lock()
	defer p.storeMu.Unlock()
	return p.sentLocked(s, tag)
}

func (p *Plugin) record(s settings, tag string, e event, confirmed bool) error {
	p.storeMu.Lock()
	defer p.storeMu.Unlock()
	sent, err := p.sentLocked(s, tag)
	r := sentRecord{SentCount: sent[e.ID].SentCount + 1, LastSentAt: e.At, LastNote: e.Note}
	if p.memSent == nil {
		p.memSent = make(map[string]map[string]sentRecord)
	}
	if p.memSent[tag] == nil {
		p.memSent[tag] = make(map[string]sentRecord)
	}
	p.memSent[tag][e.ID] = r
	if err != nil {
		return err
	}
	sent[e.ID] = r
	if err := save(s.sent(tag), sent); err != nil {
		return err
	}
	if !confirmed {
		return nil
	}
	history, err := load[[]event](s.history(tag))
	if err != nil {
		return err
	}
	return save(s.history(tag), recent(append(history, e), e.At))
}

// 重置不能把枚举失败当作只有共享域。首次发送未能建目录的域也要纳入。
func (p *Plugin) domainsLocked(s settings) ([]string, error) {
	entries, err := os.ReadDir(filepath.Dir(s.base))
	if err != nil {
		return nil, err
	}
	tags := map[string]bool{"": true}
	prefix := filepath.Base(s.base) + "-"
	for _, entry := range entries {
		tag, ok := strings.CutPrefix(entry.Name(), prefix)
		if ok && tag != "" && plugin.ValidDomainTag(tag) && entry.IsDir() {
			tags[tag] = true
		}
	}
	for tag, records := range p.memSent {
		if len(records) > 0 {
			tags[tag] = true
		}
	}
	for _, tag := range plugin.ReadDomains(s.collect, plugin.Scope{}) {
		if plugin.ValidDomainTag(tag) {
			tags[tag] = true
		}
	}
	return slices.Sorted(maps.Keys(tags)), nil
}

func (p *Plugin) domains(s settings) ([]string, error) {
	p.storeMu.Lock()
	defer p.storeMu.Unlock()
	return p.domainsLocked(s)
}

func (p *Plugin) resetAll(s settings) ([]string, error) {
	p.storeMu.Lock()
	defer p.storeMu.Unlock()
	tags, err := p.domainsLocked(s)
	if err != nil {
		return nil, err
	}
	var failed []string
	var errs []error
	for _, tag := range tags {
		path := s.sent(tag)
		_, err := os.Stat(path)
		if errors.Is(err, os.ErrNotExist) {
			delete(p.memSent, tag)
			continue
		}
		if err == nil {
			err = save(path, map[string]sentRecord{})
		}
		if err != nil {
			failed = append(failed, tag)
			errs = append(errs, err)
			continue
		}
		delete(p.memSent, tag)
	}
	return failed, errors.Join(errs...)
}

// 只在用户确认修复时备份坏文件。逐项保留能解析的记录，不从时间线复活已重置的冷却。
func backupDamaged(path string, sent map[string]sentRecord) error {
	raw, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	recovered, _ := decodeSent(raw)
	for id, r := range recovered {
		sent[id] = sent[id].merge(r)
	}
	return atomicfile.WriteFile(fmt.Sprintf("%s.%d.bak", path, time.Now().UnixNano()), raw, 0600)
}
