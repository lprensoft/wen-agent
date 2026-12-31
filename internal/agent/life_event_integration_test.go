package agent

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"wen/internal/clock"
	"wen/internal/llm"
	"wen/internal/plugin"
	"wen/internal/plugin/builtin/lifeevent"
	"wen/internal/usage"
)

// heartPumpPlugin 只是拿一个叫 heartbeat 的插件当发起方：Manager 会按注册名给它
// 的 RunTurn 注入发起方标记，生活事件据此认出心跳轮次。
type heartPumpPlugin struct{ runTurn plugin.RunTurnFunc }

func (p *heartPumpPlugin) Name() string         { return "heartbeat" }
func (p *heartPumpPlugin) Description() string  { return "" }
func (p *heartPumpPlugin) SystemPrompt() string { return "" }
func (p *heartPumpPlugin) Tools() []plugin.Tool { return nil }
func (p *heartPumpPlugin) Init(ictx plugin.InitContext, _ map[string]any) error {
	p.runTurn = ictx.RunTurn
	return nil
}

// newLifeAgent 按真实装配方式把 life_event 与一个「心跳发起方」接到 Agent 上。
func newLifeAgent(t *testing.T, p llm.Provider, clk *clock.Manual, stateRoot string, budget usage.Settings, spent int) (*Agent, *heartPumpPlugin, *lifeevent.Plugin, string) {
	t.Helper()
	store, sid := newTestSession(t)
	life := lifeevent.New()
	hb := &heartPumpPlugin{}
	var ag *Agent
	ictx := plugin.InitContext{
		ManualTime: true, Clock: clk, Sessions: store,
		RunTurn: func(ctx context.Context, id, input string) (string, error) {
			return ag.RunTurn(ctx, id, input)
		},
	}
	mgr := plugin.NewManager(ictx, "", plugin.WithStateDir(stateRoot))
	for _, name := range []string{"roleplay", "people"} {
		if err := mgr.Register(depStub{name: name}, plugin.PluginConfig{Enabled: true}); err != nil {
			t.Fatal(err)
		}
	}
	if err := mgr.Register(life, plugin.PluginConfig{
		Enabled: true, Config: map[string]any{"chance": 100, "interval_minutes": 60},
	}); err != nil {
		t.Fatal(err)
	}
	if err := mgr.Register(hb, plugin.PluginConfig{Enabled: true}); err != nil {
		t.Fatal(err)
	}
	mgr.Resolve()
	t.Cleanup(mgr.StopAll)

	ag = New(p, mgr, store, Options{Model: "m1", MaxTurns: 4})
	ag.SetModelTargets([]ModelTarget{{Provider: p, Options: ModelOptions{Model: "m1", MaxTokens: 4096}, ProviderName: "p1"}})
	ledger, err := usage.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ag.SetUsageLedger(ledger)
	// 种子账与预算基准必须跟虚拟时钟同一月份：用真实 time.Now() 跨月后，按虚拟时钟月份重扫会读不到种子用量。
	now := clk.Now()
	if spent > 0 {
		if err := ledger.Append(usage.Entry{TS: now, Kind: usage.KindTurn, Prompt: spent}); err != nil {
			t.Fatal(err)
		}
	}
	ag.SetUsageBudget(usage.NewBudget(budget, ledger, nil, now))
	return ag, hb, life, sid
}

// 生活事件真的搭在心跳轮次上跑：Model 在同一个心跳轮次里看到 [刚刚发生的事]、
// 调 record_life_event 记下经过，再当场回应；整件事只有这一轮，没有额外调用。
func TestLifeEventRunsInsideHeartbeatTurn(t *testing.T) {
	start := time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC)
	clk := clock.NewManual(start)
	model := &mockProvider{turns: []mockTurn{
		{toolCalls: []llm.ToolCall{{ID: "c1", Name: "record_life_event", Arguments: []byte("{\"text\":\"朋友约周末看展\"}")}}},
		{content: "好，周六见"},
	}}
	_, hb, life, sid := newLifeAgent(t, model, clk, t.TempDir(), usage.DefaultSettings(), 0)

	// 越过启动缓冲，下一拍心跳到点。
	clk.Set(start.Add(10 * time.Minute))
	ctx := clock.With(context.Background(), clk)
	if _, err := hb.runTurn(ctx, sid, "【心跳】"); err != nil {
		t.Fatalf("心跳轮次失败: %v", err)
	}
	if model.calls != 2 {
		t.Fatalf("一次心跳轮次里模型调用应为 2 次（工具前后各一次），实际 %d 次", model.calls)
	}
	if len(model.reqs) < 1 || len(model.reqs[0].Messages) < 2 {
		t.Fatal("没有记下第一轮请求")
	}
	first := model.reqs[0].Messages[len(model.reqs[0].Messages)-1].Content
	if !strings.Contains(first, "[刚刚发生的事]") {
		t.Fatalf("心跳轮次的本轮状态里应当带着刚发生的事：%q", first)
	}

	// 工具回执进入了第二轮请求，说明 record_life_event 在真实轮次里执行成功。
	var toolReceipt string
	for _, m := range model.reqs[1].Messages {
		if strings.Contains(m.Content, "已记下") {
			toolReceipt = m.Content
		}
	}
	if !strings.Contains(toolReceipt, "朋友约周末看展") {
		t.Fatalf("工具回执里应当有记下的经过：%q", toolReceipt)
	}

	// 轮次成功收尾后事件入账：这一件确实发生过。
	lines := life.StatusLines("zh")
	if len(lines) != 1 || !strings.Contains(lines[0], "今天 1 件事") {
		t.Fatalf("事件应当已落盘并计入今天：%v", lines)
	}
}

// 预算到限时心跳在入口就被拦下：没有模型调用、没有事件、排期也不动。
func TestBudgetBlocksLifeEventOnHeartbeatTurn(t *testing.T) {
	start := time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC)
	clk := clock.NewManual(start)
	stateRoot := t.TempDir()
	model := &mockProvider{}
	_, hb, life, sid := newLifeAgent(t, model, clk, stateRoot,
		budgetSettings(10, usage.OverSkipBackground), 100)

	clk.Set(start.Add(10 * time.Minute))
	ctx := clock.With(context.Background(), clk)
	_, err := hb.runTurn(ctx, sid, "【心跳】")
	if !errors.Is(err, plugin.ErrBudgetExceeded) {
		t.Fatalf("预算到限时应报 ErrBudgetExceeded，得到 %v", err)
	}
	if model.calls != 0 {
		t.Fatalf("被拦下的心跳不该调用模型，实际 %d 次", model.calls)
	}
	if lines := life.StatusLines("zh"); len(lines) != 0 {
		t.Fatalf("被拦下的心跳不该产生生活事件：%v", lines)
	}
	// 排期停在启动缓冲之后，没有被这次被拦下的心跳推进。
	raw, err := os.ReadFile(filepath.Join(stateRoot, "life_event", "state.json"))
	if err != nil {
		t.Fatalf("读不到生活事件状态：%v", err)
	}
	var st struct {
		NextAt time.Time `json:"next_at"`
	}
	if err := json.Unmarshal(raw, &st); err != nil {
		t.Fatal(err)
	}
	if !st.NextAt.Equal(start.Add(10 * time.Minute)) {
		t.Fatalf("被拦下的心跳不该推进排期：NextAt = %v", st.NextAt)
	}
}

// 记录工具的参数与回执不能把事件正文留在会话历史里：换到范围更窄的人格后，
// [最近发生的事] 已经过滤，模型却仍能从历史工具调用里读到全文。
func TestLifeEventTextRedactedFromToolHistory(t *testing.T) {
	start := time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC)
	clk := clock.NewManual(start)
	ctx := clock.With(context.Background(), clk)
	model := &mockProvider{turns: []mockTurn{
		{content: "hello"},
		{toolCalls: []llm.ToolCall{{ID: "c1", Name: "record_life_event", Arguments: []byte(`{"text":"DETAIL_X"}`)}}},
		{content: ""},
		{content: "hi"},
	}}
	ag, hb, _, sid := newLifeAgent(t, model, clk, t.TempDir(), usage.DefaultSettings(), 0)
	if _, err := ag.RunTurn(plugin.WithInteractive(ctx), sid, "hello"); err != nil {
		t.Fatal(err)
	}
	clk.Set(start.Add(30 * time.Minute))
	if _, err := hb.runTurn(plugin.WithEphemeralInput(ctx), sid, "hb"); err != nil {
		t.Fatal(err)
	}

	// 落进会话历史的那一份本身就不能带正文。
	_, history, err := ag.store.Get(sid)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range history {
		if strings.Contains(m.Content, "DETAIL_X") {
			t.Errorf("历史消息 %s 带着正文：%q", m.Role, m.Content)
		}
		for _, c := range m.ToolCalls {
			if strings.Contains(string(c.Arguments), "DETAIL_X") {
				t.Errorf("历史调用 %s 带着正文：%s", c.Name, c.Arguments)
			}
		}
	}

	// 换成只读另一个域的人格继续对话：发给模型的整份上下文都不该出现正文。
	if err := ag.plugins.Register(&scopePlugin{name: "test_scope", scope: plugin.Scope{Write: "outer", Read: []string{"outer"}}}, plugin.PluginConfig{Enabled: true}); err != nil {
		t.Fatal(err)
	}
	clk.Set(start.Add(35 * time.Minute))
	if _, err := ag.RunTurn(plugin.WithInteractive(ctx), sid, "hi"); err != nil {
		t.Fatal(err)
	}
	msgs := model.reqs[len(model.reqs)-1].Messages
	for _, m := range msgs {
		if strings.Contains(m.Content, "DETAIL_X") {
			t.Errorf("正文经 %s 漏进上下文：%s", m.Role, m.Content)
		}
		for _, c := range m.ToolCalls {
			if strings.Contains(string(c.Arguments), "DETAIL_X") {
				t.Errorf("正文经 %s 漏进上下文：%s", c.Name, c.Arguments)
			}
		}
	}
}

// 心跳轮次已经执行过工具后预算耗尽：事情算发生过，下一拍不再要求模型记录与应对
// 同一件事，否则额度恢复后人物、日程会被重复更新。
func TestMidTurnBudgetStopCommitsLifeEvent(t *testing.T) {
	start := time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC)
	clk := clock.NewManual(start)
	ctx := plugin.WithEphemeralInput(clock.With(context.Background(), clk))
	model := &mockProvider{turns: []mockTurn{
		{
			toolCalls: []llm.ToolCall{
				{ID: "c1", Name: "record_life_event", Arguments: []byte(`{"text":"DETAIL_X"}`)},
				{ID: "c2", Name: "echo", Arguments: []byte(`{"text":"writes"}`)},
			},
			usage: &llm.Usage{PromptTokens: 1},
		},
		{content: "ok"},
	}}
	ag, hb, life, sid := newLifeAgent(t, model, clk, t.TempDir(), budgetSettings(10, usage.OverSkipBackground), 9)
	var hits int32
	if err := ag.plugins.Register(countPlugin{hits: &hits}, plugin.PluginConfig{Enabled: true}); err != nil {
		t.Fatal(err)
	}
	clk.Set(start.Add(30 * time.Minute))
	if _, err := hb.runTurn(ctx, sid, "hb"); !plugin.BudgetStoppedMidTurn(err) {
		t.Fatalf("应当在中途被预算拦下，实际 %v", err)
	}
	if got := atomic.LoadInt32(&hits); got != 1 {
		t.Fatalf("预算停下前工具应当执行过一次，实际 %d 次", got)
	}
	lines := life.StatusLines("zh")
	if len(lines) != 1 || !strings.Contains(lines[0], "今天 1 件事") {
		t.Fatalf("已经执行过工具的失败也应当计入事件：%v", lines)
	}
	ag.SetUsageBudget(nil)
	clk.Set(start.Add(35 * time.Minute))
	if _, err := hb.runTurn(ctx, sid, "hb"); err != nil {
		t.Fatalf("恢复预算后的心跳失败: %v", err)
	}
	msgs := model.reqs[len(model.reqs)-1].Messages
	if strings.Contains(msgs[len(msgs)-1].Content, "[刚刚发生的事]") {
		t.Error("已经执行过工具后预算停下，下一拍不该再要求记录与应对同一件事")
	}
	if got := atomic.LoadInt32(&hits); got != 1 {
		t.Fatalf("同一件事的工具不该重复执行，echo 执行了 %d 次", got)
	}
}
