package album

import (
	"context"
	"encoding/base64"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"wen/internal/clock"
	"wen/internal/imbot"
	"wen/internal/llm"
	"wen/internal/plugin"
)

var pngData, _ = base64.StdEncoding.DecodeString("iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAIAAACQd1PeAAAAEElEQVR4nGL6z8AACAAA//8DCQECWLbVUAAAAABJRU5ErkJggg==")

func check(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func setup(t *testing.T, cfg map[string]any, ids ...string) (*Plugin, *clock.Manual) {
	t.Helper()
	p := New()
	m := clock.NewManual(time.Date(2026, 6, 20, 10, 0, 0, 0, time.FixedZone("local", 8*3600)))
	check(t, p.Init(plugin.InitContext{StateDir: t.TempDir(), Lang: "zh", Clock: m}, cfg))
	for _, id := range ids {
		put(t, p.settings().root, id, pngData)
	}
	return p, m
}

func put(t *testing.T, root, id string, data []byte) string {
	t.Helper()
	path := filepath.Join(root, id)
	check(t, os.MkdirAll(filepath.Dir(path), 0700))
	check(t, os.WriteFile(path, data, 0600))
	return path
}

func conversation(tag, sid string) context.Context {
	ctx := plugin.WithScope(context.Background(), plugin.Scope{Write: tag})
	return plugin.WithReplyMedia(plugin.WithSessionID(ctx, sid), func(llm.ImagePart) error { return nil })
}

func send(t *testing.T, p *Plugin, ctx context.Context, name, wantErr string) {
	t.Helper()
	msg, err := p.Tools()[1].Execute(ctx, []byte(fmt.Sprintf(`{"photo":%q,"note":"一杯咖啡"}`, name)))
	if wantErr == "" {
		check(t, err)
		if !strings.Contains(msg, "当前对话") {
			t.Fatal(msg)
		}
	} else if err == nil || plugin.IsRetryable(err) || !strings.Contains(err.Error(), wantErr) {
		t.Fatalf("%s: want %s, got %v", name, wantErr, err)
	}
}

func TestScan(t *testing.T) {
	p, _ := setup(t, nil)
	if New().Init(plugin.InitContext{}, nil) == nil {
		t.Fatal("missing StateDir")
	}
	ctx := conversation("", "")
	before := p.SystemPrompt()
	if got, err := p.TurnPrompt(ctx, plugin.TurnEvent{}); err != nil || got != "" {
		t.Fatal(got, err)
	}
	s := p.settings()
	for _, id := range []string{"rain.JPG", "food/tea.JpEg", "food/lunch.gif", "food/a.png", ".secret.jpg", ".hidden/a.png", "food/.hidden.png", "food/sub/deep.jpg", "bad.bmp"} {
		put(t, s.root, id, pngData)
	}
	put(t, s.root, "huge.png", make([]byte, imbot.MaxImageBytes+1))
	put(t, s.root, "broken.png", []byte("broken"))
	c, err := p.verify(t.Context(), s)
	check(t, err)
	if len(c.photos) != 4 || len(c.issues) != 3 || c.photos[0].ID != "food/a.png" || c.photos[0].caption != "a" || c.photos[0].folder != "food" {
		t.Fatalf("%+v", c)
	}
	for _, id := range []string{"bad.bmp", "huge.png", "broken.png", "food/sub/deep.jpg", "../rain.JPG", ".secret.jpg"} {
		if _, err := p.Tools()[1].Execute(ctx, []byte(fmt.Sprintf(`{"photo":%q}`, id))); err == nil {
			t.Fatal(id)
		}
	}
	put(t, s.root, "food/a.png", []byte("damaged"))
	c, err = p.verify(t.Context(), s)
	check(t, err)
	if len(c.photos) != 3 || p.SystemPrompt() != before {
		t.Fatal(c)
	}
}

func TestOutsideLink(t *testing.T) {
	p, _ := setup(t, nil, "ok.png")
	s := p.settings()
	outside := t.TempDir()
	file := put(t, outside, "other.png", pngData)
	link := filepath.Join(s.root, "escape")
	if err := os.Symlink(outside, link); err != nil {
		if runtime.GOOS != "windows" {
			t.Skip(err)
		}
		check(t, exec.Command("cmd", "/c", "mklink", "/J", link, outside).Run())
	}
	n := 1
	if os.Symlink(file, filepath.Join(s.root, "link.png")) == nil {
		n++
	}
	c, err := p.scan(t.Context(), s)
	check(t, err)
	if len(c.photos) != 1 || len(c.issues) != n || !strings.Contains(c.issues[0], "范围之外") {
		t.Fatal(c)
	}
	send(t, p, conversation("", ""), "escape/other.png", "找不到")
}

func TestMatchingAndCooldown(t *testing.T) {
	p, m := setup(t, nil, "food/tea.PNG", "street/tea.png", "Rain.JPG")
	ctx := conversation("a", "")
	send(t, p, ctx, "tea", "street/tea.png")
	send(t, p, ctx, "TEA.png", "food/tea.PNG")
	send(t, p, ctx, "tea.png", "")
	send(t, p, ctx, "food\\tea.PNG", "")
	send(t, p, ctx, "rain", "")
	send(t, p, ctx, "Rain.JPG", "30 天")
	send(t, p, conversation("b", ""), "Rain.JPG", "")
	send(t, p, conversation("", ""), "rain.jpg", "")
	m.Advance(30*24*time.Hour - time.Second)
	send(t, p, ctx, "Rain.JPG", "冷却")
	m.Advance(time.Second)
	send(t, p, ctx, "Rain.JPG", "")
	s := p.settings()
	for tag, want := range map[string]int{"": 1, "a": 2, "b": 1} {
		sent, err := load[map[string]sentRecord](s.sent(tag))
		check(t, err)
		r := sent["Rain.JPG"]
		if r.SentCount != want || r.LastNote != "一杯咖啡" {
			t.Fatal(tag, r)
		}
	}
	check(t, p.Init(plugin.InitContext{StateDir: filepath.Dir(s.root), Clock: m, Reload: true}, map[string]any{"cooldown_days": 0}))
	m.Advance(400 * 24 * time.Hour)
	send(t, p, ctx, "Rain.JPG", "只能发一次")
}

func TestTurnLimits(t *testing.T) {
	p, m := setup(t, nil, "a.png", "b.png", "c.png", "d.png")
	ctx := conversation("", "one")
	send(t, p, ctx, "a", "")
	send(t, p, ctx, "a", "上限")
	ic := plugin.InitContext{StateDir: filepath.Dir(p.settings().root), Clock: m, Reload: true}
	check(t, p.Init(ic, nil))
	send(t, p, ctx, "b", "上限")
	send(t, p, conversation("", "two"), "d", "")
	p.OnTurnEnd(ctx, plugin.TurnEndEvent{SessionID: "one"})
	send(t, p, ctx, "b", "")
	p.OnTurnAbort(ctx, plugin.TurnAbortEvent{SessionID: "one"})
	send(t, p, ctx, "c", "")
	send(t, p, conversation("", "two"), "c", "上限")
	ic.Reload = false
	check(t, p.Init(ic, map[string]any{"max_per_turn": 2}))
	ctx = conversation("private", "two")
	send(t, p, ctx, "a", "")
	send(t, p, ctx, "b", "")
	send(t, p, ctx, "c", "上限")
}

func TestPromptAndList(t *testing.T) {
	p, m := setup(t, map[string]any{"max_list": 4, "max_inject_bytes": 512}, "a.png", "b.png", "c.png", "d.png", "e.png")
	s := p.settings()
	ctx := conversation("x", "")
	for _, id := range []string{"c", "b", "a"} {
		send(t, p, ctx, id, "")
		if id != "a" {
			m.Advance(31 * 24 * time.Hour)
		}
	}
	check(t, save(s.captions, map[string]string{"d.png": "Sea View"}))
	msg, err := p.TurnPrompt(ctx, plugin.TurnEvent{})
	check(t, err)
	last := -1
	for _, part := range []string{"[手机相册]", "可发 4", "list_photos", "d.png", "Sea View", "e.png", "c.png", "62 天前", "b.png", "31 天前"} {
		i := strings.Index(msg, part)
		if i <= last {
			t.Fatalf("missing or out of order %q: %s", part, msg)
		}
		last = i
	}
	if strings.Contains(msg, "a.png") {
		t.Fatal(msg)
	}
	list := p.Tools()[0]
	for raw, want := range map[string]string{`{"query":"sea"}`: "d.png", `{"query":"a.png"}`: "没有", `{"include_cooldown":true,"query":"a.png"}`: "冷却中", `{"page":9999999999999}`: "没有"} {
		text, err := list.Execute(ctx, []byte(raw))
		check(t, err)
		if !strings.Contains(text, want) {
			t.Fatal(text)
		}
	}
	check(t, save(s.captions, map[string]string{"d.png": strings.Repeat("超长", 300)}))
	msg, err = p.TurnPrompt(ctx, plugin.TurnEvent{})
	check(t, err)
	if len(msg) > 512 || strings.Contains(msg, "超长") || !strings.Contains(msg, "b.png") {
		t.Fatal(msg)
	}
	for i := 0; i < 51; i++ {
		put(t, s.root, fmt.Sprintf("group/%02d%s.jpg", i, strings.Repeat("图", 42)), pngData)
	}
	text, err := list.Execute(ctx, []byte(`{"folder":"GROUP","page":2}`))
	check(t, err)
	if !strings.Contains(text, "group/50") || strings.Count(text, "group/") != 1 {
		t.Fatal(text)
	}
	check(t, p.Init(plugin.InitContext{StateDir: filepath.Dir(s.root), Clock: m, Lang: "en"}, map[string]any{"max_inject_bytes": 512}))
	msg, err = p.TurnPrompt(ctx, plugin.TurnEvent{})
	check(t, err)
	if len(msg) > 512 || !utf8.ValidString(msg) || !strings.Contains(msg, "[Phone Album]") || !strings.Contains(msg, "56 photos, 55 available") || !strings.Contains(msg, "list_photos") {
		t.Fatal(msg)
	}
}

func TestLightQueriesAndBadCache(t *testing.T) {
	p, _ := setup(t, nil, "ok.png")
	s := p.settings()
	path := put(t, s.root, "bad.png", []byte("bad"))
	ctx := conversation("", "")
	if got := p.StatusLines("zh"); len(got) != 1 || !strings.Contains(got[0], "共 2 张（未发 2 张）") {
		t.Fatal(got)
	}
	if rows := p.State(plugin.StateQuery{})[0].Rows; len(rows) != 2 {
		t.Fatal(rows)
	}
	msg, err := p.TurnPrompt(ctx, plugin.TurnEvent{})
	check(t, err)
	if !strings.Contains(msg, "bad.png") {
		t.Fatal(msg)
	}
	list := p.Tools()[0]
	msg, err = list.Execute(ctx, []byte("{}"))
	check(t, err)
	if !strings.Contains(msg, "bad.png") || len(p.badCache) != 0 {
		t.Fatal(msg, p.badCache)
	}
	send(t, p, ctx, "bad.png", "校验失败")
	if len(p.badCache) != 1 {
		t.Fatal(p.badCache)
	}
	msg, err = list.Execute(ctx, []byte("{}"))
	check(t, err)
	if strings.Contains(msg, "bad.png") {
		t.Fatal(msg)
	}
	info, err := os.Stat(path)
	check(t, err)
	later := info.ModTime().Add(time.Hour)
	check(t, os.Chtimes(path, later, later))
	c, err := p.scan(ctx, s)
	check(t, err)
	if len(c.photos) != 2 {
		t.Fatal(c)
	}
	c, err = p.verify(ctx, s)
	check(t, err)
	if len(c.photos) != 1 || len(c.issues) != 1 {
		t.Fatal(c)
	}
	put(t, s.root, "bad.png", pngData)
	check(t, os.Chtimes(path, later, later))
	send(t, p, ctx, "bad.png", "")
	if len(p.badCache) != 0 {
		t.Fatal(p.badCache)
	}
}

func TestRawNameAndBadCandidates(t *testing.T) {
	p, _ := setup(t, nil, " x.png", "x.png", "a/ y.png", "b/y.png", "b/z.png")
	ctx := conversation("", "")
	s := p.settings()
	put(t, s.root, "a/z.jpg", []byte("bad"))
	put(t, s.root, "unrelated.gif", []byte("bad"))
	send(t, p, ctx, " x.png", "")
	send(t, p, ctx, " y.png", "")
	send(t, p, ctx, "z", "")
	sent, err := p.readSent(s, "")
	check(t, err)
	if len(sent) != 3 || sent[" x.png"].SentCount != 1 || sent["a/ y.png"].SentCount != 1 || sent["b/z.png"].SentCount != 1 {
		t.Fatal(sent)
	}
	if _, ok := p.badCache["a/z.jpg"]; !ok || len(p.badCache) != 1 {
		t.Fatal(p.badCache)
	}
}

func TestTurnPromptClearsMissedCleanupAfterReload(t *testing.T) {
	p, m := setup(t, nil, "one.png", "two.png", "three.png")
	ctx := conversation("", "same")
	ev := plugin.TurnEvent{SessionID: "same"}
	_, err := p.TurnPrompt(ctx, ev)
	check(t, err)
	dir := filepath.Dir(p.settings().root)
	p.Stop()
	check(t, p.Init(plugin.InitContext{StateDir: dir, Clock: m, Reload: true}, nil))
	send(t, p, ctx, "one", "")
	send(t, p, ctx, "two", "上限")
	// 旧代次不会收到收尾回调。下一轮应按事件中的会话 ID 重置，不能误清旁边的会话。
	other := conversation("", "other")
	send(t, p, other, "three", "")
	_, err = p.TurnPrompt(other, ev)
	check(t, err)
	send(t, p, ctx, "two", "")
	send(t, p, other, "one", "上限")
	// 即使新轮次开始时目录为空，也要按上下文兜底清理。
	for _, id := range []string{"one.png", "two.png", "three.png"} {
		check(t, os.Remove(filepath.Join(p.settings().root, id)))
	}
	text, err := p.TurnPrompt(ctx, plugin.TurnEvent{})
	check(t, err)
	if text != "" {
		t.Fatal(text)
	}
	put(t, p.settings().root, "new.png", pngData)
	send(t, p, ctx, "new", "")
}

func TestExactTitleAndFolderBeforeTrimming(t *testing.T) {
	p, _ := setup(t, nil, " x.png", "x.png", " food/spaced.png", "food/plain.png", "nested/named.jpg", "named.jpg.png")
	ctx := conversation("", "")
	send(t, p, ctx, " x", "")
	send(t, p, ctx, "named.jpg", "")
	records, err := p.readSent(p.settings(), "")
	check(t, err)
	if records[" x.png"].SentCount != 1 || records["x.png"].SentCount != 0 || records["nested/named.jpg"].SentCount != 1 {
		t.Fatal(records)
	}
	for _, tc := range []struct{ folder, want, exclude string }{
		{" food", "spaced.png", "plain.png"},
		{"food", "plain.png", "spaced.png"},
		{"  FOOD ", "plain.png", "spaced.png"},
	} {
		text, err := p.Tools()[0].Execute(ctx, []byte(fmt.Sprintf(`{"folder":%q}`, tc.folder)))
		check(t, err)
		if !strings.Contains(text, tc.want) || strings.Contains(text, tc.exclude) {
			t.Fatalf("folder %q: %s", tc.folder, text)
		}
	}
}

func TestInvalidSentValuesRequireRepair(t *testing.T) {
	for _, raw := range []string{" null \n", `{"x.png": null}`, `{"x.png": 3}`, `{"x.png":[]}`, `{"x.png":"invalid"}`, `{"x.png":false}`} {
		t.Run(raw, func(t *testing.T) {
			p, _ := setup(t, nil, "x.png", "y.png")
			s := p.settings()
			put(t, filepath.Dir(s.sent("")), "sent.json", []byte(raw))
			if _, err := p.readSent(s, ""); err == nil {
				t.Fatal("accepted damaged send records")
			}
			send(t, p, conversation("", ""), "x", "无法读取")
			secs := p.State(plugin.StateQuery{Row: "y.png"})
			if len(secs) != 1 || len(secs[0].Rows) != 1 || secs[0].Summary == "" {
				t.Fatal(secs)
			}
			row := secs[0].Rows[0]
			if len(row.Edits) != 2 || row.Edits[1].Op != "repair" {
				t.Fatal(row)
			}
			check(t, p.EditState(plugin.StateEditRequest{Section: stateSection, Row: row.ID, Op: "repair"}))
			backups, err := filepath.Glob(s.sent("") + ".*.bak")
			check(t, err)
			if len(backups) != 1 {
				t.Fatal(backups)
			}
			got, err := os.ReadFile(backups[0])
			check(t, err)
			if string(got) != raw {
				t.Fatalf("unexpected backup %q", got)
			}
			sent, err := p.readSent(s, "")
			check(t, err)
			if len(sent) != 0 {
				t.Fatal(sent)
			}
			send(t, p, conversation("", ""), "x", "")
		})
	}
}
