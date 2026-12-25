package agent

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"testing"
	"time"

	"wen/internal/llm"
	"wen/internal/plugin"
	"wen/internal/session"
	"wen/internal/usage"
)

func roleTarget(name string, window int) ModelTarget {
	p := &chainProvider{events: []llm.StreamEvent{
		{Type: llm.EventContentDelta, Content: name},
		{Type: llm.EventUsage, Usage: &llm.Usage{PromptTokens: 80, CompletionTokens: 5}},
		{Type: llm.EventDone},
	}}
	return ModelTarget{Provider: p, ProviderName: name, Options: ModelOptions{Model: name + "-model", ContextLength: window, MaxTokens: 512}}
}

func TestModelRolesRoutingAndUsage(t *testing.T) {
	main, h, b := roleTarget("main", 100000), roleTarget("helper", 8192), roleTarget("bg", 8192)
	a, id, dir := usageAgent(t, main.Provider)
	a.SetModelRoles([]ModelTarget{main}, &h, &b)
	h.Options.Model = "changed"
	b.Options.Model = "changed"
	ctx := context.Background()
	interactive := plugin.WithInteractive(ctx)
	emit := func(e Event) {
		if e.Type == EventError {
			t.Fatal(e.Error)
		}
	}
	a.Run(interactive, id, "one", emit)
	for _, tc := range []struct {
		ctx            context.Context
		turn, complete string
	}{
		{interactive, "main", "main"}, {ctx, "bg", "helper"},
	} {
		if got, err := a.RunTurn(tc.ctx, id, "two"); err != nil || got != tc.turn {
			t.Fatalf("turn=%q %v", got, err)
		}
		if got, err := a.Complete(tc.ctx, "three"); err != nil || got != tc.complete {
			t.Fatalf("complete=%q %v", got, err)
		}
	}
	a.Compact(interactive, id, emit)
	entries := ledgerEntries(t, dir)
	want := []string{"main", "main", "main", "bg", "helper", "helper"}
	kinds := []string{usage.KindTurn, usage.KindTurn, usage.KindHelper, usage.KindTurn, usage.KindHelper, usage.KindCompact}
	if len(entries) != len(want) {
		t.Fatal(entries)
	}
	for i, e := range entries {
		if e.Provider != want[i] || e.Model != want[i]+"-model" || e.Kind != kinds[i] {
			t.Fatalf("entry %d: %+v", i, e)
		}
	}
	a.SetModelTargets([]ModelTarget{main})
	if _, h, b, _ := a.snapshot(); h != nil || b != nil {
		t.Fatal("stale roles")
	}
}

func TestCompleteImagesRoutingAndUsage(t *testing.T) {
	main, h := roleTarget("main", 100000), roleTarget("helper", 8192)
	a, _, dir := usageAgent(t, main.Provider)
	a.SetModelRoles([]ModelTarget{main}, &h, nil)
	img := llm.ImagePart{Name: "a.png", MediaType: "image/png", Data: []byte("png-bytes")}
	ctx := context.Background()

	if got, err := a.CompleteImages(ctx, "describe", []llm.ImagePart{img}); err != nil || got != "helper" {
		t.Fatalf("non-interactive CompleteImages = %q, %v", got, err)
	}
	if got, err := a.CompleteImages(plugin.WithInteractive(ctx), "describe", []llm.ImagePart{img}); err != nil || got != "main" {
		t.Fatalf("interactive CompleteImages = %q, %v", got, err)
	}
	for i, p := range []*chainProvider{main.Provider.(*chainProvider), h.Provider.(*chainProvider)} {
		if len(p.reqs) != 1 {
			t.Fatalf("provider %d reqs = %d", i, len(p.reqs))
		}
		msgs := p.reqs[0].Messages
		if len(msgs) != 1 || len(msgs[0].Images) != 1 || string(msgs[0].Images[0].Data) != "png-bytes" {
			t.Fatalf("provider %d images missing: %+v", i, msgs)
		}
	}
	entries := ledgerEntries(t, dir)
	if len(entries) != 2 || entries[0].Provider != "helper" || entries[1].Provider != "main" {
		t.Fatalf("usage entries: %+v", entries)
	}
	for _, e := range entries {
		if e.Kind != usage.KindHelper {
			t.Fatalf("unexpected usage kind %q", e.Kind)
		}
	}
}

func TestPrependTargetOrder(t *testing.T) {
	main, backup := roleTarget("main", 8192), roleTarget("backup", 8192)
	backup.Options.Model = main.Options.Model
	chain := prependTarget(&backup, []ModelTarget{main, backup, main})
	if len(chain) != 2 || chain[0].Provider != backup.Provider || chain[1].Provider != main.Provider {
		t.Fatalf("unexpected targets: %+v", chain)
	}
}

func TestRoleFallback(t *testing.T) {
	for _, status := range []int{503, 401} {
		for _, kind := range []string{"complete", "turn", "compact"} {
			t.Run(kind+strconv.Itoa(status), func(t *testing.T) {
				main, role := roleTarget("main", 100000), roleTarget("other", 8192)
				p := role.Provider.(*chainProvider)
				p.events = []llm.StreamEvent{{Type: llm.EventUsage, Usage: &llm.Usage{PromptTokens: 11}}, {Type: llm.EventError, Err: &llm.APIError{Status: status}}}
				a, id, dir := usageAgent(t, main.Provider)
				a.SetModelRoles([]ModelTarget{main, role}, &role, &role)
				ctx := context.Background()
				var err error
				switch kind {
				case "complete":
					_, err = a.Complete(ctx, "prompt")
				case "turn":
					_, err = a.RunTurn(ctx, id, "prompt")
				case "compact":
					if err := a.store.Append(id, session.StoredMessage{Message: llm.Message{Role: llm.RoleUser, Content: "test"}}); err != nil {
						t.Fatal(err)
					}
					err = a.CompactTurn(ctx, id)
				}
				entries := ledgerEntries(t, dir)
				if p.calls != 1 || len(entries) == 0 || entries[0].Provider != "other" || entries[0].Model != "other-model" {
					t.Fatalf("calls=%d entries=%+v", p.calls, entries)
				}
				if status == 503 {
					if err != nil || len(entries) != 2 || entries[1].Provider != "main" || entries[1].Model != "main-model" {
						t.Fatalf("fallback %v %+v", err, entries)
					}
				} else if err == nil || len(entries) != 1 || main.Provider.(*chainProvider).calls != 0 {
					t.Fatalf("unexpected fallback: %v %+v", err, entries)
				}
			})
		}
	}
}

func TestCompactRolePerGroup(t *testing.T) {
	main, h := roleTarget("main", 100000), roleTarget("helper", 8192)
	a, id, dir := usageAgent(t, main.Provider)
	a.SetModelRoles([]ModelTarget{main}, &h, nil)
	for _, size := range []int{40000, 8000} {
		m := session.StoredMessage{Message: llm.Message{Role: llm.RoleUser, Content: strings.Repeat("x", size)}, Tag: strconv.Itoa(size)}
		if err := a.store.Append(id, m); err != nil {
			t.Fatal(err)
		}
	}
	if err := a.CompactTurn(context.Background(), id); err != nil {
		t.Fatal(err)
	}
	if e := ledgerEntries(t, dir); len(e) != 2 || e[0].Provider != "main" || e[1].Provider != "helper" {
		t.Fatalf("wrong group routing: %+v", e)
	}
}

func TestBackgroundWindowOnlyTrimsRequest(t *testing.T) {
	main, h, b := roleTarget("main", 100000), roleTarget("helper", 0), roleTarget("bg", 4096)
	a, id, dir := usageAgent(t, main.Provider)
	a.SetModelRoles([]ModelTarget{main}, &h, &b)
	old := strings.Repeat("x", 30000)
	if err := a.store.Append(id, session.StoredMessage{Message: llm.Message{Role: llm.RoleUser, Content: old}}); err != nil {
		t.Fatal(err)
	}
	if _, err := a.RunTurn(context.Background(), id, "new"); err != nil {
		t.Fatal(err)
	}
	for _, m := range b.Provider.(*chainProvider).reqs[0].Messages {
		if strings.Contains(m.Content, old) {
			t.Fatal("old input included")
		}
	}
	_, hist, err := a.store.Get(id)
	if err != nil || len(hist) != 3 || hist[0].Message.Content != old || len(ledgerEntries(t, dir)) != 1 {
		t.Fatal("history changed", err)
	}
	main.Options.ContextLength = 4096
	a.SetModelRoles([]ModelTarget{main}, &h, &b)
	if _, err := a.RunTurn(context.Background(), id, "again"); err != nil {
		t.Fatal(err)
	}
	if e := ledgerEntries(t, dir); len(e) != 3 || e[2].Provider != "helper" || e[2].Kind != usage.KindCompact {
		t.Fatalf("auto compact: %+v", e)
	}
}

func TestBackgroundTinyWindowKeepsCurrentToolTurn(t *testing.T) {
	for _, window := range []int{2561, 2560, 1024} {
		t.Run(strconv.Itoa(window), func(t *testing.T) {
			main, bg := roleTarget("main", 100000), roleTarget("bg", window)
			p := &mockProvider{turns: []mockTurn{
				{toolCalls: []llm.ToolCall{{ID: "echo1", Name: "echo", Arguments: []byte(`{"text":"ok"}`)}}},
				{content: "done"},
			}}
			bg.Provider = p
			a, id, _ := usageAgent(t, main.Provider)
			a.plugins = newTestManager(t, echoPlugin{})
			a.SetModelRoles([]ModelTarget{main}, nil, &bg)
			for _, m := range []session.StoredMessage{
				{Kind: session.KindSummary, Message: llm.Message{Role: llm.RoleUser, Content: "pinned"}},
				{Message: llm.Message{Role: llm.RoleUser, Content: "old"}},
			} {
				if err := a.store.Append(id, m); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := a.RunTurn(context.Background(), id, "new"); err != nil {
				t.Fatal(err)
			}
			if len(p.reqs) != 2 {
				t.Fatal(p.calls)
			}
			for i, r := range p.reqs {
				msgs := r.Messages
				if len(msgs) != 3+2*i || msgs[0].Role != llm.RoleSystem || !strings.Contains(msgs[1].Content, "pinned") || msgs[2].Role != llm.RoleUser || !strings.HasSuffix(msgs[2].Content, "new") {
					t.Fatalf("attempt %d lost current input or retained old history: %+v", i, msgs)
				}
			}
			msgs := p.reqs[1].Messages
			if len(msgs[3].ToolCalls) != 1 || msgs[3].ToolCalls[0].ID != "echo1" || msgs[4].Role != llm.RoleTool || msgs[4].ToolCallID != "echo1" || msgs[4].Content != "echo: ok" {
				t.Fatalf("tool pair: %+v", msgs[3:])
			}
		})
	}
}

func TestCompactFiltersActualPromptAndFallbacks(t *testing.T) {
	for _, tc := range []struct {
		name, history, extra string
		failPrimary          bool
	}{
		{"oversize fallback", strings.Repeat("x", 24000), "extra", true},
		{"plugin prompt", "short", strings.Repeat("y", 24000), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			main, h, backup := roleTarget("main", 100000), roleTarget("helper", 8192), roleTarget("backup", 100000)
			stub := &compactPrompterStub{name: "extra", frag: tc.extra}
			a, id, _ := usageAgent(t, main.Provider)
			a.plugins = newTestManager(t, stub)
			a.SetModelRoles([]ModelTarget{main, h, backup}, &h, nil)
			p := main.Provider.(*chainProvider)
			if tc.failPrimary {
				p.syncErr = &llm.APIError{Status: 503}
			}
			if err := a.store.Append(id, session.StoredMessage{Tag: "test", Message: llm.Message{Role: llm.RoleUser, Content: tc.history}}); err != nil {
				t.Fatal(err)
			}
			if err := a.CompactTurn(context.Background(), id); err != nil {
				t.Fatal(err)
			}
			b := backup.Provider.(*chainProvider)
			if h.Provider.(*chainProvider).calls != 0 || p.calls != 1 || len(stub.scopes) != 1 || stub.scopes[0] != "test" || !strings.Contains(p.reqs[0].Messages[0].Content, tc.extra) {
				t.Fatalf("helper=%d primary=%d scopes=%v", h.Provider.(*chainProvider).calls, p.calls, stub.scopes)
			}
			if tc.failPrimary {
				if b.calls != 1 || b.reqs[0].Messages[0].Content != p.reqs[0].Messages[0].Content {
					t.Fatal("backup did not receive original prompt")
				}
			} else if b.calls != 0 {
				t.Fatal("unexpected backup")
			}
		})
	}
}

func TestCompactAllOverWindowUsesPrimary(t *testing.T) {
	main, h := roleTarget("main", 2560), roleTarget("helper", 1280)
	targets := compactTargets("", []ModelTarget{h, main}, []ModelTarget{main}, &h, 100)
	if len(targets) != 1 || targets[0].Provider != main.Provider {
		t.Fatal(targets)
	}
}

func TestCompactAllOverWindowDoesNotRetryHelper(t *testing.T) {
	main, h := roleTarget("main", 4096), roleTarget("helper", 3072)
	p := main.Provider.(*chainProvider)
	p.syncErr = &llm.APIError{Status: 503}
	a, id, _ := usageAgent(t, main.Provider)
	// 同一模型在两处可能由不同的 Provider 实例承载。
	backup := roleTarget("helper", 3072)
	a.SetModelRoles([]ModelTarget{main, backup}, &h, nil)
	if err := a.store.Append(id, session.StoredMessage{Message: llm.Message{Role: llm.RoleUser, Content: strings.Repeat("x", 12000)}}); err != nil {
		t.Fatal(err)
	}
	err := a.CompactTurn(context.Background(), id)
	if !errors.Is(err, p.syncErr) || p.calls != 1 || h.Provider.(*chainProvider).calls != 0 || backup.Provider.(*chainProvider).calls != 0 {
		t.Fatalf("err=%v main=%d helper=%d duplicate=%d", err, p.calls, h.Provider.(*chainProvider).calls, backup.Provider.(*chainProvider).calls)
	}
	// 主链只有辅助模型自身时也要保留一个兜底请求。
	targets := compactTargets("", []ModelTarget{h}, []ModelTarget{backup}, &h, 12000)
	if len(targets) != 1 || targets[0].Provider != backup.Provider {
		t.Fatal(targets)
	}
}

func TestPrependUnnamedTargets(t *testing.T) {
	a, b := roleTarget("same", 8192), roleTarget("same", 8192)
	a.ProviderName, b.ProviderName = "", ""
	c := a
	c.Options.Model = "another"
	got := prependTarget(&a, []ModelTarget{b, a, c})
	if len(got) != 3 || got[1].Provider != b.Provider || got[2].Options.Model != "another" {
		t.Fatal(got)
	}
}

func TestBackgroundFallbackRestoresPrimaryOptions(t *testing.T) {
	main, bg := roleTarget("main", 100000), roleTarget("bg", 2561)
	main.Options.Thinking = "high"
	main.Options.MaxTokens = 8192
	bg.Options.Thinking = "off"
	b := bg.Provider.(*chainProvider)
	b.syncErr = &llm.APIError{Status: 503}
	a, id, _ := usageAgent(t, main.Provider)
	a.SetModelRoles([]ModelTarget{main}, nil, &bg)
	if err := a.store.Append(id, session.StoredMessage{Message: llm.Message{Role: llm.RoleUser, Content: "old"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := a.RunTurn(context.Background(), id, "new"); err != nil {
		t.Fatal(err)
	}
	before, after := b.reqs[0], main.Provider.(*chainProvider).reqs[0]
	if before.Thinking != "off" || before.MaxTokens != 512 || len(before.Messages) != 2 || after.Thinking != "high" || after.MaxTokens != 8192 || len(after.Messages) != 3 || !strings.Contains(after.Messages[1].Content, "old") {
		t.Fatal("per-target options or request trimming not restored")
	}
}

func TestRoleFailureBudgetStopsFallbackOnce(t *testing.T) {
	for _, kind := range []string{"turn", "complete", "compact"} {
		t.Run(kind, func(t *testing.T) {
			main, role := roleTarget("main", 100000), roleTarget("role", 8192)
			p := role.Provider.(*chainProvider)
			p.events = []llm.StreamEvent{{Type: llm.EventUsage, Usage: &llm.Usage{PromptTokens: 10}}, {Type: llm.EventError, Err: &llm.APIError{Status: 503}}}
			a, id, dir := usageAgent(t, main.Provider)
			a.SetModelRoles([]ModelTarget{main}, &role, &role)
			a.SetUsageBudget(usage.NewBudget(budgetSettings(10, usage.OverBlockAll), a.usageLedger.Load(), nil, time.Now()))
			var err error
			ctx := context.Background()
			switch kind {
			case "turn":
				_, err = a.RunTurn(ctx, id, "new")
			case "complete":
				_, err = a.Complete(ctx, "new")
			case "compact":
				if err := a.store.Append(id, session.StoredMessage{Message: llm.Message{Role: llm.RoleUser, Content: "old"}}); err != nil {
					t.Fatal(err)
				}
				err = a.CompactTurn(ctx, id)
			}
			if !errors.Is(err, plugin.ErrBudgetExceeded) || p.calls != 1 || main.Provider.(*chainProvider).calls != 0 || kind == "turn" && !plugin.BudgetStoppedMidTurn(err) {
				t.Fatalf("budget gate: %v", err)
			}
			if e := ledgerEntries(t, dir); len(e) != 1 || e[0].Prompt != 10 || e[0].Provider != "role" || a.BudgetStatus(time.Now()).SpentTokens != 10 {
				t.Fatalf("usage: %+v", e)
			}
		})
	}
}
