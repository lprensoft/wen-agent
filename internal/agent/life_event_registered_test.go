package agent

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"wen/internal/clock"
	"wen/internal/llm"
	"wen/internal/plugin"
	"wen/internal/usage"
)

type registeredFailProvider struct{ hook func(llm.ChatRequest) }

func (p registeredFailProvider) ChatStream(_ context.Context, req llm.ChatRequest) (<-chan llm.StreamEvent, error) {
	p.hook(req)
	return nil, &llm.APIError{Status: 503, Body: "unavailable"}
}

type registeredPromptDisablePlugin struct {
	echoPlugin
	onTurnPrompt func()
}

func (p registeredPromptDisablePlugin) Name() string         { return "registered_prompt_disable" }
func (p registeredPromptDisablePlugin) Tools() []plugin.Tool { return nil }
func (p registeredPromptDisablePlugin) TurnPrompt(ctx context.Context, _ plugin.TurnEvent) (string, error) {
	if plugin.TurnOriginFrom(ctx) == "heartbeat" && p.onTurnPrompt != nil {
		p.onTurnPrompt()
	}
	return "", nil
}

// 主模型失败切换备用模型，或在生成本轮提示词时插件被关闭：脱敏能力按全部已注册
// 工具维护，不随请求快照或开关时序丢失。
func TestLifeEventRedactedOnFallbackAndAfterPrompt(t *testing.T) {
	for _, mode := range []string{"fallback", "after_prompt"} {
		t.Run(mode, func(t *testing.T) {
			clk := clock.NewManual(time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC))
			ctx := clock.With(context.Background(), clk)
			model := &mockProvider{turns: []mockTurn{
				{content: "hello"},
				{toolCalls: []llm.ToolCall{consistencyRecordCall("secret")}},
				{content: "ok"},
				{content: "next"},
			}}
			ag, hb, _, sid := newLifeAgent(t, model, clk, t.TempDir(), usage.DefaultSettings(), 0)
			if _, err := ag.RunTurn(plugin.WithInteractive(ctx), sid, "hello"); err != nil {
				t.Fatal(err)
			}
			disable := func() {
				if err := ag.plugins.SetEnabled("life_event", false); err != nil {
					t.Fatal(err)
				}
			}
			switch mode {
			case "fallback":
				primary := registeredFailProvider{hook: func(req llm.ChatRequest) {
					if model.calls != 1 {
						return
					}
					found := false
					for _, s := range req.Tools {
						if s.Name == "record_life_event" {
							found = true
						}
					}
					if !found {
						t.Fatal("主模型首次请求应当声明 record_life_event")
					}
					disable()
				}}
				ag.SetModelTargets([]ModelTarget{
					{Provider: primary, Options: ModelOptions{Model: "primary", MaxTokens: 4096}},
					{Provider: model, Options: ModelOptions{Model: "backup", MaxTokens: 4096}},
				})
			case "after_prompt":
				if err := ag.plugins.Register(registeredPromptDisablePlugin{onTurnPrompt: disable}, plugin.PluginConfig{Enabled: true}); err != nil {
					t.Fatal(err)
				}
			}
			clk.Advance(30 * time.Minute)
			if _, err := hb.runTurn(plugin.WithEphemeralInput(ctx), sid, "hb"); err != nil {
				t.Fatal(err)
			}
			first := model.reqs[1].Messages
			if !strings.Contains(first[len(first)-1].Content, "record_life_event") {
				t.Fatal("心跳请求里缺少事件提示")
			}
			for _, s := range model.reqs[1].Tools {
				if s.Name == "record_life_event" {
					t.Fatal("插件已关闭时不应再声明 record_life_event")
				}
			}
			if err := ag.plugins.Register(&scopePlugin{name: "registered_narrow", scope: plugin.Scope{Write: "outer", Read: []string{"outer"}}}, plugin.PluginConfig{Enabled: true}); err != nil {
				t.Fatal(err)
			}
			ag.SetModelTargets([]ModelTarget{{Provider: model, Options: ModelOptions{Model: "backup", MaxTokens: 4096}}})
			if _, err := ag.RunTurn(plugin.WithInteractive(ctx), sid, "hi"); err != nil {
				t.Fatal(err)
			}
			for _, m := range model.reqs[3].Messages {
				if strings.Contains(m.Content, "DETAIL_X") {
					t.Errorf("回执正文漏进上下文：%s", m.Content)
				}
				for _, c := range m.ToolCalls {
					if strings.Contains(string(c.Arguments), "DETAIL_X") {
						t.Errorf("工具参数漏进上下文：%s", c.Arguments)
					}
				}
			}
		})
	}
}

type enableLifeInSystemPlugin struct {
	echoPlugin
	enable func()
}

func (p enableLifeInSystemPlugin) Name() string         { return "registered_enable_life" }
func (p enableLifeInSystemPlugin) Tools() []plugin.Tool { return nil }
func (p enableLifeInSystemPlugin) SystemPrompt() string {
	if p.enable != nil {
		p.enable()
	}
	return ""
}

// 轮次开始时插件被禁用、生成提示词前才启用：TurnPrompts 实际征询过的插件登记为
// 参与者，即便收尾前再次禁用，这一轮已经执行过工具的事件仍要结算。
func TestLifeEventSettlesLateEnabledParticipant(t *testing.T) {
	clk := clock.NewManual(time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC))
	ctx := plugin.WithEphemeralInput(clock.With(context.Background(), clk))
	model := &streamHookProvider{mockProvider: &mockProvider{turns: []mockTurn{
		{toolCalls: []llm.ToolCall{consistencyRecordCall("record"), {ID: "side", Name: "echo", Arguments: []byte("{}")}}},
		{content: "ok"},
		{content: "ok"},
	}}}
	ag, hb, life, sid := newLifeAgent(t, model, clk, t.TempDir(), usage.DefaultSettings(), 0)
	set := func(on bool) {
		if err := ag.plugins.SetEnabled("life_event", on); err != nil {
			t.Fatal(err)
		}
	}
	set(false)
	var hits int32
	if err := ag.plugins.Register(countPlugin{hits: &hits}, plugin.PluginConfig{Enabled: true}); err != nil {
		t.Fatal(err)
	}
	if err := ag.plugins.Register(enableLifeInSystemPlugin{enable: func() { set(true) }}, plugin.PluginConfig{Enabled: true}); err != nil {
		t.Fatal(err)
	}
	model.hook = func(call int, req llm.ChatRequest) {
		if call == 0 && !strings.Contains(req.Messages[len(req.Messages)-1].Content, "[刚刚发生的事]") {
			t.Fatal("本轮应当注入事件")
		}
		if call == 1 {
			if got := atomic.LoadInt32(&hits); got != 1 {
				t.Fatalf("副作用工具应当执行过一次，实际 %d 次", got)
			}
			set(false)
		}
	}
	clk.Advance(30 * time.Minute)
	if _, err := hb.runTurn(ctx, sid, "hb"); err != nil {
		t.Fatal(err)
	}
	set(true)
	if lines := life.StatusLines("zh"); len(lines) == 0 {
		t.Fatal("实际参与本轮的事件应当在收尾时结算")
	}
	clk.Advance(5 * time.Minute)
	if _, err := hb.runTurn(ctx, sid, "hb"); err != nil {
		t.Fatal(err)
	}
	msgs := model.reqs[2].Messages
	if strings.Contains(msgs[len(msgs)-1].Content, "[刚刚发生的事]") {
		t.Error("已结算的事件五分钟后又要求模型处理一遍")
	}
}
