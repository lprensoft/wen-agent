package server

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	"wen/internal/plugin"
)

type stateTestPlugin struct {
	name     string
	sections []plugin.StateSection
	lang     string
}

func (p *stateTestPlugin) Name() string                                  { return p.name }
func (p *stateTestPlugin) Description() string                           { return "测试状态插件" }
func (p *stateTestPlugin) Init(plugin.InitContext, map[string]any) error { return nil }
func (p *stateTestPlugin) SystemPrompt() string                          { return "" }
func (p *stateTestPlugin) Tools() []plugin.Tool                          { return nil }
func (p *stateTestPlugin) State(q plugin.StateQuery) []plugin.StateSection {
	p.lang = q.Lang
	return p.sections
}

func TestStateHandler(t *testing.T) {
	m := plugin.NewManager(plugin.InitContext{}, "")
	p := &stateTestPlugin{name: "presence", sections: []plugin.StateSection{{
		Key: "presence", Title: "Presence", Rows: []plugin.StateRow{{Label: "Location", Value: "书房"}},
	}}}
	if err := m.Register(p, plugin.PluginConfig{Enabled: true}); err != nil {
		t.Fatal(err)
	}
	s := &Server{plugins: m}

	rec := httptest.NewRecorder()
	s.state(rec, httptest.NewRequest("GET", "/api/state?lang=en", nil))

	if rec.Code != 200 {
		t.Fatalf("status = %d", rec.Code)
	}
	if got := rec.Header().Get("Cache-Control"); got != "no-store" {
		t.Errorf("Cache-Control = %q", got)
	}
	if p.lang != "en" {
		t.Errorf("插件收到的语言 = %q，期望 en", p.lang)
	}
	var body plugin.StateSnapshot
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if len(body.Plugins) != 1 || body.Plugins[0].Name != "presence" || len(body.Plugins[0].Sections) != 1 {
		t.Fatalf("body = %+v", body)
	}
	if body.Plugins[0].CategoryKey != "other" {
		t.Errorf("category_key = %q，期望 other", body.Plugins[0].CategoryKey)
	}
}

func TestStateHandlerPinned(t *testing.T) {
	m := plugin.NewManager(plugin.InitContext{}, "")
	p := &stateTestPlugin{name: "mixed", sections: []plugin.StateSection{
		{Key: "on", Title: "On", Pinned: true, Summary: "pinned"},
		{Key: "off", Title: "Off"},
	}}
	if err := m.Register(p, plugin.PluginConfig{Enabled: true}); err != nil {
		t.Fatal(err)
	}
	s := &Server{plugins: m}

	rec := httptest.NewRecorder()
	s.state(rec, httptest.NewRequest("GET", "/api/state?pinned=1", nil))
	if rec.Code != 200 {
		t.Fatalf("status = %d", rec.Code)
	}
	var body plugin.StateSnapshot
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if len(body.Plugins) != 1 || len(body.Plugins[0].Sections) != 1 || body.Plugins[0].Sections[0].Key != "on" {
		t.Fatalf("body = %+v", body)
	}
}

func TestStateHandlerFocused(t *testing.T) {
	m := plugin.NewManager(plugin.InitContext{}, "")
	p := &stateTestPlugin{name: "memory", sections: []plugin.StateSection{
		{Key: "diary", Title: "日记", Domain: "", Rows: []plugin.StateRow{{ID: "2026-12-16", Value: "共享的日记"}}},
		{Key: "diary", Title: "日记", Domain: "inner", Rows: []plugin.StateRow{
			{ID: "2026-12-16", Value: "内人格的日记"},
			{ID: "2026-12-15", Value: "内人格前一天"},
		}},
	}}
	if err := m.Register(p, plugin.PluginConfig{Enabled: true}); err != nil {
		t.Fatal(err)
	}
	s := &Server{plugins: m}

	rec := httptest.NewRecorder()
	s.state(rec, httptest.NewRequest("GET", "/api/state?plugin=memory&domain=inner&section=diary&row=2026-12-16&lang=zh", nil))
	if rec.Code != 200 {
		t.Fatalf("status = %d", rec.Code)
	}
	var body plugin.StateSnapshot
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if len(body.Plugins) != 1 || len(body.Plugins[0].Sections) != 1 {
		t.Fatalf("body = %+v", body)
	}
	sec := body.Plugins[0].Sections[0]
	if sec.Domain != "inner" || len(sec.Rows) != 1 || sec.Rows[0].Value != "内人格的日记" {
		t.Fatalf("定向查询的块 = %+v", sec)
	}

	// domain 出现但为空串：限定到共享域，而不是不限域。
	rec = httptest.NewRecorder()
	s.state(rec, httptest.NewRequest("GET", "/api/state?plugin=memory&domain=&section=diary&row=2026-12-16", nil))
	if rec.Code != 200 {
		t.Fatalf("status = %d", rec.Code)
	}
	body = plugin.StateSnapshot{}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if len(body.Plugins) != 1 || len(body.Plugins[0].Sections) != 1 || body.Plugins[0].Sections[0].Domain != "" ||
		len(body.Plugins[0].Sections[0].Rows) != 1 || body.Plugins[0].Sections[0].Rows[0].Value != "共享的日记" {
		t.Fatalf("共享域定向查询 = %+v", body)
	}
}

func TestStateHandlerFocusedPinned(t *testing.T) {
	m := plugin.NewManager(plugin.InitContext{}, "")
	p := &stateTestPlugin{name: "mixed", sections: []plugin.StateSection{
		{Key: "on", Title: "置顶", Domain: "", Pinned: true, Summary: "pinned", Rows: []plugin.StateRow{
			{ID: "r1", Value: "置顶行", Edits: []plugin.StateEdit{{Op: "edit", Label: "修改"}}},
		}},
		{Key: "off", Title: "非置顶", Domain: "", Rows: []plugin.StateRow{
			{ID: "r2", Value: "非置顶行", Edits: []plugin.StateEdit{{Op: "edit", Label: "修改"}}},
		}},
		{Key: "on", Title: "置顶", Domain: "inner", Pinned: true, Summary: "inner pinned", Rows: []plugin.StateRow{
			{ID: "r3", Value: "内域置顶行", Edits: []plugin.StateEdit{{Op: "edit", Label: "修改"}}},
		}},
	}}
	if err := m.Register(p, plugin.PluginConfig{Enabled: true}); err != nil {
		t.Fatal(err)
	}
	s := &Server{plugins: m}

	get := func(path string) plugin.StateSnapshot {
		t.Helper()
		rec := httptest.NewRecorder()
		s.state(rec, httptest.NewRequest("GET", path, nil))
		if rec.Code != 200 {
			t.Fatalf("%s status = %d", path, rec.Code)
		}
		var body plugin.StateSnapshot
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		return body
	}

	// pinned=1 与 plugin 组合：仍只返回置顶块，且行身份与编辑描述被裁掉。
	body := get("/api/state?pinned=1&plugin=mixed")
	if len(body.Plugins) != 1 || len(body.Plugins[0].Sections) != 2 {
		t.Fatalf("pinned + plugin = %+v", body)
	}
	for _, sec := range body.Plugins[0].Sections {
		if sec.Key != "on" {
			t.Fatalf("pinned + plugin 带出了非置顶块：%+v", sec)
		}
		for _, row := range sec.Rows {
			if row.ID != "" || len(row.Edits) != 0 {
				t.Fatalf("pinned + plugin 未裁掉行身份或编辑描述：%+v", row)
			}
		}
	}

	// pinned=true 与 domain= 组合：限定到共享域，并且只认置顶块。
	body = get("/api/state?pinned=true&plugin=mixed&domain=")
	if len(body.Plugins) != 1 || len(body.Plugins[0].Sections) != 1 ||
		body.Plugins[0].Sections[0].Domain != "" || body.Plugins[0].Sections[0].Key != "on" {
		t.Fatalf("pinned + domain= = %+v", body)
	}
	if rows := body.Plugins[0].Sections[0].Rows; len(rows) != 1 || rows[0].ID != "" || len(rows[0].Edits) != 0 {
		t.Fatalf("pinned + domain= 未裁掉行身份或编辑描述：%+v", rows)
	}

	// pinned 下按行号定向：行身份已裁掉，不能借 row 把行或编辑描述捞回来。
	body = get("/api/state?pinned=1&plugin=mixed&section=on&row=r1")
	if len(body.Plugins) != 0 {
		t.Fatalf("pinned + row = %+v，期望为空", body)
	}
}

// stateEditTestPlugin 在只读测试插件之上记录一次修正请求。
type stateEditTestPlugin struct {
	stateTestPlugin
	last plugin.StateEditRequest
	err  error
}

func (p *stateEditTestPlugin) EditState(req plugin.StateEditRequest) error {
	p.last = req
	return p.err
}

func TestEditPluginState(t *testing.T) {
	m := plugin.NewManager(plugin.InitContext{}, "")
	p := &stateEditTestPlugin{stateTestPlugin: stateTestPlugin{name: "people"}}
	if err := m.Register(p, plugin.PluginConfig{Enabled: true}); err != nil {
		t.Fatal(err)
	}
	s := &Server{plugins: m}

	body := `{"domain":"","section":"people","row":"林舟","op":"edit","values":{"relation":"同事"},"originals":{"relation":"同学"}}`
	req := httptest.NewRequest("POST", "/api/plugins/people/state/edit?lang=en", strings.NewReader(body))
	req.SetPathValue("name", "people")
	rec := httptest.NewRecorder()
	s.editPluginState(rec, req)
	if rec.Code != 200 {
		t.Fatalf("status = %d body = %s", rec.Code, rec.Body)
	}
	if p.last.Section != "people" || p.last.Row != "林舟" || p.last.Lang != "en" {
		t.Fatalf("插件收到的请求 = %+v", p.last)
	}
	if p.last.Values["relation"] != "同事" {
		t.Fatalf("值没有原样交回：%+v", p.last.Values)
	}
	if p.last.Originals["relation"] != "同学" {
		t.Fatalf("原始值没有原样交回：%+v", p.last.Originals)
	}

	// 记忆标题不截断，行身份可能超过几百字节；只要在请求体上限内就该放行。
	longRow := strings.Repeat("记", 100) // 300 字节
	body = `{"domain":"","section":"index","row":"` + longRow + `","op":"delete"}`
	req = httptest.NewRequest("POST", "/api/plugins/people/state/edit", strings.NewReader(body))
	req.SetPathValue("name", "people")
	rec = httptest.NewRecorder()
	s.editPluginState(rec, req)
	if rec.Code != 200 {
		t.Fatalf("长行身份 status = %d body = %s", rec.Code, rec.Body)
	}
	if p.last.Row != longRow {
		t.Fatalf("长行身份被截断：%d 字节", len(p.last.Row))
	}
}

// 非法域名、坏 JSON 与超量值都在 HTTP 层拒绝，不进插件。
func TestEditPluginStateRejectsBadInput(t *testing.T) {
	m := plugin.NewManager(plugin.InitContext{}, "")
	p := &stateEditTestPlugin{stateTestPlugin: stateTestPlugin{name: "people"}}
	if err := m.Register(p, plugin.PluginConfig{Enabled: true}); err != nil {
		t.Fatal(err)
	}
	s := &Server{plugins: m}

	cases := []string{
		`{"domain":"../x","section":"people","op":"delete","row":"a"}`,
		`{"domain":"","section":"people","op":"` + strings.Repeat("x", 100) + `"}`,
		`not json`,
	}
	for _, body := range cases {
		req := httptest.NewRequest("POST", "/api/plugins/people/state/edit", strings.NewReader(body))
		req.SetPathValue("name", "people")
		rec := httptest.NewRecorder()
		s.editPluginState(rec, req)
		if rec.Code != 400 {
			t.Errorf("body=%q status = %d，期望 400", body, rec.Code)
		}
	}
	if p.last.Op != "" {
		t.Errorf("坏请求不该进插件：%+v", p.last)
	}
}
