package album

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"wen/internal/clock"
	"wen/internal/plugin"
)

func TestStateEdit(t *testing.T) {
	p, m := setup(t, nil, "food/tea.png")
	if p.State(plugin.StateQuery{PinnedOnly: true}) != nil {
		t.Fatal("pinned")
	}
	ctx := conversation("x", "")
	send(t, p, ctx, "tea", "")
	send(t, p, conversation("", ""), "tea", "")
	q := plugin.NewStateQuery("zh", false, m.Now())
	secs := p.State(q)
	if len(secs) != 2 || secs[1].Domain != "x" || len(secs[1].Rows) != 1 {
		t.Fatal(secs)
	}
	row := secs[1].Rows[0]
	if row.ID != "food/tea.png" || len(row.Edits) != 2 || !strings.Contains(row.Meta, "冷却") || row.Value != "tea" {
		t.Fatal(row)
	}
	req := plugin.StateEditRequest{Section: stateSection, Domain: "x", Row: row.ID, Op: row.Edits[0].Op, Values: map[string]string{"caption": "下午茶"}}
	check(t, p.EditState(req))
	for _, sec := range p.State(q) {
		if sec.Rows[0].Value != "下午茶" {
			t.Fatal(sec)
		}
	}
	req.Op = row.Edits[1].Op
	check(t, p.EditState(req))
	send(t, p, conversation("", ""), "tea", "冷却")
	send(t, p, ctx, "tea", "")
	req.Op = "caption"
	req.Values["caption"] = ""
	check(t, p.EditState(req))
	if p.State(q)[0].Rows[0].Value != "tea" {
		t.Fatal("caption not cleared")
	}
	req.Domain = "absent"
	if p.EditState(req) == nil {
		t.Fatal("created arbitrary domain")
	}
	req.Domain = "x"
	req.Row = "../tea.png"
	if p.EditState(req) == nil {
		t.Fatal("invalid target")
	}
	req.Row = row.ID
	check(t, os.Remove(filepath.Join(p.settings().root, row.ID)))
	if p.EditState(req) == nil {
		t.Fatal("absent photo")
	}
}

func TestDay(t *testing.T) {
	p, m := setup(t, nil, "food/tea.png")
	s := p.settings()
	midnight := time.Date(2026, 6, 20, 0, 0, 0, 0, m.Now().Location())
	ctx := clock.With(conversation("person", ""), clock.NewManual(midnight.UTC()))
	send(t, p, ctx, "tea", "")
	events := p.DayEvents(plugin.DayQuery{Date: "2026-06-20"})
	if len(events) != 1 || events[0].Domain != "person" || events[0].Text != "发了一张照片：tea（一杯咖啡）" || events[0].Ref == nil ||
		events[0].Ref.Row != "food/tea.png" || events[0].Ref.Section != stateSection || !events[0].At.Equal(midnight) {
		t.Fatal(events)
	}
	if len(p.DayEvents(plugin.DayQuery{Date: "2026-06-19"})) != 0 {
		t.Fatal("used UTC date")
	}
	check(t, os.Remove(filepath.Join(s.root, "food", "tea.png")))
	events = p.DayEvents(plugin.DayQuery{Lang: "en", Date: "2026-06-20"})
	if len(events) != 1 || events[0].Ref != nil || !strings.Contains(events[0].Text, "Sent a photo") {
		t.Fatal(events)
	}
	m.Advance(90 * 24 * time.Hour)
	if len(p.DayEvents(plugin.DayQuery{Date: "2026-06-20"})) != 0 {
		t.Fatal("expired entry")
	}
	check(t, p.record(s, "person", event{ID: "b.png", Name: "second", At: m.Now()}, true))
	h, err := load[[]event](s.history("person"))
	check(t, err)
	if len(h) != 1 || h[0].ID != "b.png" {
		t.Fatal(h)
	}
	h = nil
	for i := 0; i < 601; i++ {
		h = append(h, event{ID: fmt.Sprint(i), Name: "photo", At: m.Now()})
	}
	check(t, save(s.history("person"), h))
	if n := len(p.DayEvents(plugin.DayQuery{Date: m.Now().Format(time.DateOnly)})); n != 600 {
		t.Fatal(n)
	}
	check(t, p.record(s, "person", event{ID: "last", Name: "last", At: m.Now()}, true))
	h, err = load[[]event](s.history("person"))
	check(t, err)
	if len(h) != 600 || h[0].ID != "2" || h[599].ID != "last" {
		t.Fatal(len(h), h[0])
	}
}

func TestActionsAndStatus(t *testing.T) {
	p, m := setup(t, nil, "food/tea.png", "sky.png")
	s := p.settings()
	check(t, save(s.captions, map[string]string{"sky.png": "rain"}))
	put(t, s.root, "broken.png", []byte("broken"))
	put(t, s.root, "other.txt", nil)
	put(t, s.root, "huge.jpg", make([]byte, 6<<20))
	if p.Actions()[0].Detail != s.root {
		t.Fatal(p.Actions())
	}
	for _, tag := range []string{"one", "two", ""} {
		send(t, p, conversation(tag, ""), "sky", "")
	}
	ctx := conversation("one", "")
	send(t, p, ctx, "tea", "")
	if got := p.StatusLines("en"); len(got) != 1 || got[0] != "Album: 3 photos" {
		t.Fatal(got)
	}
	initial, err := p.ActionState("inspect_album")
	check(t, err)
	if initial.Status != plugin.ActionIdle {
		t.Fatal(initial)
	}
	check(t, p.StartAction(conversation("", ""), "inspect_album"))
	check(t, p.StartAction(ctx, "inspect_album"))
	st, err := p.ActionState("inspect_album")
	check(t, err)
	deadline := time.Now().Add(5 * time.Second)
	for st.Status == plugin.ActionPending && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
		st, err = p.ActionState("inspect_album")
		check(t, err)
	}
	if st.Status != plugin.ActionDone {
		t.Fatal(st)
	}
	for _, part := range []string{s.root, "共 2 张", "共享域：可发 1 张，冷却中 1 张", "one：可发 0 张，冷却中 2 张", "two：可发 1 张，冷却中 1 张", "food", "未分组", "broken.png", "损坏", "huge.jpg", "5 MB", "other.txt", "不支持"} {
		if !strings.Contains(st.Message, part) {
			t.Fatalf("missing %s: %s", part, st.Message)
		}
	}
	check(t, p.StartAction(ctx, "reset_sent"))
	st, err = p.ActionState("reset_sent")
	check(t, err)
	if st.Status != plugin.ActionDone {
		t.Fatal(st)
	}
	for _, tag := range []string{"one", "two", ""} {
		sent, err := load[map[string]sentRecord](s.sent(tag))
		check(t, err)
		if len(sent) != 0 {
			t.Fatal(sent)
		}
	}
	events := p.DayEvents(plugin.DayQuery{Date: m.Now().Format(time.DateOnly)})
	if len(events) != 4 || !strings.Contains(events[0].Text, "rain") {
		t.Fatal(events)
	}
	if p.State(plugin.StateQuery{})[0].Rows[1].Value != "rain" {
		t.Fatal("lost captions")
	}
	send(t, p, ctx, "sky", "")
}

// 保留真实的状态聚合与截断逻辑，仅略去角色依赖的装配。
type albumForState struct{ *Plugin }

func (albumForState) Requires() []string { return nil }

func TestRecentRowsSurviveStateLimits(t *testing.T) {
	p := New()
	mgr := plugin.NewManager(plugin.InitContext{StateDir: t.TempDir()}, "")
	check(t, mgr.Register(albumForState{p}, plugin.PluginConfig{Enabled: true}))
	s := p.settings()
	captions := map[string]string{}
	for i := 0; i < 72; i++ {
		id := fmt.Sprintf("food/%02d.png", i)
		put(t, s.root, id, pngData)
		captions[id] = strings.Repeat("长说明", 200)
	}
	check(t, save(s.captions, captions))
	now := time.Now()
	for _, tag := range []string{"", "one", "two"} {
		check(t, save(s.sent(tag), map[string]sentRecord{
			"food/70.png": {SentCount: 1, LastSentAt: now.Add(-time.Hour)},
			"food/71.png": {SentCount: 1, LastSentAt: now},
			"food/69.png": {SentCount: 1, LastSentAt: now.AddDate(0, 0, -40)},
		}))
	}
	for _, lang := range []string{"zh", "en"} {
		snap := mgr.State(lang, false)
		if snap.Truncated || len(snap.Plugins) != 1 || snap.Plugins[0].Truncated || len(snap.Plugins[0].Sections) != 3 {
			t.Fatal("lost a domain", lang)
		}
		for _, sec := range snap.Plugins[0].Sections {
			if len(sec.Rows) < 4 || len(sec.Rows) > stateMaxRows || len(sec.Rows)+sec.More != 72 {
				t.Fatal(len(sec.Rows), sec.More)
			}
			for i, id := range []string{"food/71.png", "food/70.png", "food/69.png", "food/00.png"} {
				r := sec.Rows[i]
				if r.ID != id || len(r.Value) > 96 || !utf8.ValidString(r.Value) || r.Edits[0].Fields[0].Value != captions[id] {
					t.Fatal(r)
				}
			}
		}
	}
	tag := "two"
	focus := mgr.StateFocused("zh", false, plugin.StateFocus{Plugin: "album", Domain: &tag, Section: stateSection, RowID: "food/68.png"})
	if len(focus.Plugins) != 1 || focus.Plugins[0].Sections[0].Rows[0].ID != "food/68.png" {
		t.Fatal(focus)
	}
	text, err := p.TurnPrompt(conversation(tag, ""), plugin.TurnEvent{})
	check(t, err)
	if !strings.Contains(text, "food/00.png") || strings.Contains(text, "food/71.png") {
		t.Fatal(text)
	}
}

func TestDamagedRecordsKeepStateAndRef(t *testing.T) {
	p, m := setup(t, nil, "x.png", "other.png")
	s := p.settings()
	send(t, p, conversation("x", ""), "x.png", "")
	damaged := []byte(`{"x.png":{"sent_count":"oops"},"other.png":{"sent_count":7}}`)
	check(t, os.WriteFile(s.sent("x"), damaged, 0600))
	events := p.DayEvents(plugin.DayQuery{Date: m.Now().Format(time.DateOnly)})
	if len(events) != 1 || events[0].Ref == nil {
		t.Fatal(events)
	}
	secs := p.State(plugin.StateQuery{})
	if len(secs) != 2 || len(secs[1].Rows) != 2 {
		t.Fatal(secs)
	}
	row := secs[1].Rows[1]
	if row.ID != events[0].Ref.Row || len(row.Edits) != 2 {
		t.Fatal(row)
	}
	req := plugin.StateEditRequest{Section: stateSection, Domain: "x", Row: row.ID, Op: row.Edits[0].Op, Values: map[string]string{"caption": "edited"}}
	check(t, p.EditState(req))
	if p.State(plugin.StateQuery{})[1].Rows[1].Value != "edited" {
		t.Fatal("cannot edit")
	}
	req.Op = row.Edits[1].Op
	check(t, p.EditState(req))
	files, err := filepath.Glob(s.sent("x") + ".*.bak")
	check(t, err)
	if len(files) != 1 {
		t.Fatal(files)
	}
	raw, err := os.ReadFile(files[0])
	check(t, err)
	if string(raw) != string(damaged) {
		t.Fatal("backup differs")
	}
	sent, err := p.readSent(s, "x")
	check(t, err)
	if len(sent) != 1 || sent["other.png"].SentCount != 7 {
		t.Fatal(sent)
	}
	send(t, p, conversation("x", ""), "x", "")
}

func TestFullCaptionEditAndRuneLimit(t *testing.T) {
	p, _ := setup(t, nil, "x.png")
	s := p.settings()
	original := strings.Repeat("春", 197) + "旧结尾"
	check(t, save(s.captions, map[string]string{"x.png": original}))
	row := p.State(plugin.StateQuery{})[0].Rows[0]
	field := row.Edits[0].Fields[0]
	if !strings.HasSuffix(row.Value, "…") || field.Value != original || field.MaxLen != 200 {
		t.Fatal(row)
	}
	changed := strings.Replace(field.Value, "春", "夏", 1)
	req := plugin.StateEditRequest{Section: stateSection, Row: row.ID, Op: "caption", Values: map[string]string{"caption": changed}, Originals: map[string]string{"caption": original}}
	check(t, p.EditState(req))
	for _, lang := range []string{"zh", "en"} {
		req.Lang = lang
		req.Values["caption"] = changed + "字"
		if err := p.EditState(req); err == nil || !strings.Contains(err.Error(), "200") {
			t.Fatalf("%s: %v", lang, err)
		}
	}
	saved, err := load[map[string]string](s.captions)
	check(t, err)
	if saved[row.ID] != changed || !strings.HasSuffix(saved[row.ID], "旧结尾") {
		t.Fatal(saved)
	}
}

func TestThreeDomainStateBudgetAndFocusedCaption(t *testing.T) {
	p := New()
	mgr := plugin.NewManager(plugin.InitContext{StateDir: t.TempDir()}, "")
	check(t, mgr.Register(albumForState{p}, plugin.PluginConfig{Enabled: true}))
	s := p.settings()
	captions := map[string]string{}
	sent := map[string]sentRecord{}
	now := time.Now()
	id := func(i int) string { return fmt.Sprintf("%s/%02d.png", strings.Repeat("a", 73), i) }
	for i := 0; i < 60; i++ {
		key := id(i)
		if len(key) != 80 {
			t.Fatalf("path length %d", len(key))
		}
		put(t, s.root, key, pngData)
		captions[key] = strings.Repeat("照", 198) + fmt.Sprintf("%02d", i)
		sent[key] = sentRecord{SentCount: 1, LastSentAt: now.Add(-time.Duration(i) * time.Minute)}
	}
	check(t, save(s.captions, captions))
	tags := []string{"", "inner", "outer"}
	for _, tag := range tags {
		check(t, save(s.sent(tag), sent))
	}
	for _, lang := range []string{"zh", "en"} {
		snap := mgr.State(lang, false)
		if snap.Truncated || len(snap.Plugins) != 1 || snap.Plugins[0].Truncated || len(snap.Plugins[0].Sections) != 3 {
			t.Fatalf("%s: dropped a domain", lang)
		}
		secs := snap.Plugins[0].Sections
		data, err := json.Marshal(secs)
		check(t, err)
		if len(data) > 48<<10 {
			t.Fatalf("%s: %d bytes", lang, len(data))
		}
		for i, sec := range secs {
			if sec.Domain != tags[i] || len(sec.Rows) == 0 || len(sec.Rows) > 20 || sec.More+len(sec.Rows) != 60 {
				t.Fatalf("%s: %q, rows %d, more %d", lang, sec.Domain, len(sec.Rows), sec.More)
			}
			for j, row := range sec.Rows {
				if row.ID != id(j) || row.Edits[0].Fields[0].Value != captions[row.ID] {
					t.Fatal(row)
				}
			}
		}
		tag := "inner"
		focus := mgr.StateFocused(lang, false, plugin.StateFocus{Plugin: "album", Domain: &tag, Section: stateSection, RowID: id(59)})
		if len(focus.Plugins) != 1 || len(focus.Plugins[0].Sections) != 1 {
			t.Fatal(focus)
		}
		sec := focus.Plugins[0].Sections[0]
		if sec.Domain != tag || sec.More != 0 || len(sec.Rows) != 1 || sec.Rows[0].ID != id(59) || sec.Rows[0].Edits[0].Fields[0].Value != captions[id(59)] {
			t.Fatal(sec)
		}
	}
	if got := p.State(plugin.StateQuery{Row: "missing"}); len(got) != 0 {
		t.Fatal("unexpected fallback to full list")
	}
}
