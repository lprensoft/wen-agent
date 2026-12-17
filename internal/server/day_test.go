package server

import (
	"encoding/json"
	"net/http/httptest"
	"testing"
	"time"

	"wen/internal/plugin"
)

type dayTestPlugin struct {
	name   string
	events []plugin.DayEvent
	lang   string
	date   string
}

func (p *dayTestPlugin) Name() string                                  { return p.name }
func (p *dayTestPlugin) Description() string                           { return "测试按日事件插件" }
func (p *dayTestPlugin) Init(plugin.InitContext, map[string]any) error { return nil }
func (p *dayTestPlugin) SystemPrompt() string                          { return "" }
func (p *dayTestPlugin) Tools() []plugin.Tool                          { return nil }
func (p *dayTestPlugin) DayEvents(q plugin.DayQuery) []plugin.DayEvent {
	p.lang, p.date = q.Lang, q.Date
	return p.events
}

func TestDayHandler(t *testing.T) {
	m := plugin.NewManager(plugin.InitContext{}, "")
	at := time.Date(2026, 12, 17, 9, 30, 0, 0, time.Local)
	p := &dayTestPlugin{name: "life_event", events: []plugin.DayEvent{{At: at, Text: "朋友来消息", Detail: "朋友的消息"}}}
	if err := m.Register(p, plugin.PluginConfig{Enabled: true}); err != nil {
		t.Fatal(err)
	}
	s := &Server{plugins: m}
	today := time.Now().Format("2006-01-02")

	rec := httptest.NewRecorder()
	s.day(rec, httptest.NewRequest("GET", "/api/day?date=2026-12-17&lang=en", nil))
	if rec.Code != 200 {
		t.Fatalf("status = %d body = %s", rec.Code, rec.Body)
	}
	if got := rec.Header().Get("Cache-Control"); got != "no-store" {
		t.Errorf("Cache-Control = %q", got)
	}
	if p.lang != "en" || p.date != "2026-12-17" {
		t.Errorf("插件收到的查询 = %s/%s", p.lang, p.date)
	}
	var body plugin.DaySnapshot
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body.Date != "2026-12-17" || body.Today != today || len(body.Events) != 1 || body.Events[0].Source != "life_event" || body.Events[0].Text != "朋友来消息" {
		t.Fatalf("body = %+v", body)
	}
}

func TestDayHandlerRejectsBadDate(t *testing.T) {
	m := plugin.NewManager(plugin.InitContext{}, "")
	s := &Server{plugins: m}
	for _, date := range []string{"2026-13-01", "2026-1-5", "today", "2026-02-30"} {
		rec := httptest.NewRecorder()
		s.day(rec, httptest.NewRequest("GET", "/api/day?date="+date+"&lang=zh", nil))
		if rec.Code != 400 {
			t.Errorf("date=%q status = %d，期望 400", date, rec.Code)
		}
	}
}

func TestDayHandlerDefaultsToToday(t *testing.T) {
	m := plugin.NewManager(plugin.InitContext{}, "")
	s := &Server{plugins: m}
	rec := httptest.NewRecorder()
	s.day(rec, httptest.NewRequest("GET", "/api/day", nil))
	if rec.Code != 200 {
		t.Fatalf("status = %d", rec.Code)
	}
	var body plugin.DaySnapshot
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	today := time.Now().Format("2006-01-02")
	if body.Date != today || body.Today != today {
		t.Errorf("date = %q today = %q，期望都是今天", body.Date, body.Today)
	}
}
