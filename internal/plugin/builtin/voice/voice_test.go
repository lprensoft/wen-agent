package voice

import (
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"
	"unicode/utf8"

	"wen/internal/imbot"
	"wen/internal/llm"
	"wen/internal/plugin"
)

var hanRe = regexp.MustCompile(`\p{Han}`)

func initVoice(t *testing.T, lang string, cfg map[string]any, synth plugin.SynthesizeSpeechFunc) *Plugin {
	t.Helper()
	p := New()
	if err := p.Init(plugin.InitContext{Lang: lang, SynthesizeSpeech: synth}, cfg); err != nil {
		t.Fatal(err)
	}
	return p
}

func execVoice(p *Plugin, ctx context.Context, args string) (string, error) {
	return p.Tools()[0].Execute(ctx, json.RawMessage(args))
}

func TestVoiceMetadataAndPromptStable(t *testing.T) {
	p := initVoice(t, "zh", nil, nil)
	if p.Name() != "voice" || p.Category() != plugin.CategoryPersona {
		t.Fatalf("插件名或分组不符: %s %s", p.Name(), p.Category())
	}
	if req := p.Requires(); len(req) != 1 || req[0] != "roleplay" {
		t.Fatalf("Requires 只能依赖 roleplay: %v", req)
	}
	fields := p.ConfigFields()
	if len(fields) != 2 || fields[0].Key != "max_per_turn" || fields[0].Default != 1 ||
		*fields[0].Min != 1 || *fields[0].Max != 3 || fields[1].Key != "max_chars" ||
		fields[1].Default != 500 || *fields[1].Min != 50 || *fields[1].Max != 2000 {
		t.Fatalf("ConfigFields 声明不符: %+v", fields)
	}
	a, b := p.SystemPrompt(), p.SystemPrompt()
	if a == "" || a != b || !strings.HasPrefix(a, "[语音]") {
		t.Fatalf("SystemPrompt 必须稳定且以 [语音] 开头: %q", a)
	}
	for _, forbidden := range []string{"[心情]", "[身体", "[健康", "[天气"} {
		if strings.Contains(a, forbidden) {
			t.Fatalf("提示词不得引用非依赖插件块名: %s", forbidden)
		}
	}

	// Init 重入安全
	if err := p.Init(plugin.InitContext{Lang: "zh", SynthesizeSpeech: nil}, map[string]any{"max_per_turn": 2, "max_chars": 120}); err != nil {
		t.Fatal(err)
	}
	if s := p.settings(); s.maxPerTurn != 2 || s.maxChars != 120 {
		t.Fatalf("重载配置未生效: %+v", s)
	}
}

func TestSpokenTextCleaning(t *testing.T) {
	got, err := spokenText("【笑着凑近】 早上好呀，\n  昨晚睡得好吗？【摸头】", "zh")
	if err != nil || got != "早上好呀， 昨晚睡得好吗？" {
		t.Fatalf("剥【】与压缩换行不符: %q %v", got, err)
	}
	for _, bad := range []string{"", "【只有动作】", "【没闭合的声音", "落单的】括号", "   \n "} {
		if _, err := spokenText(bad, "zh"); err == nil {
			t.Fatalf("应拒绝输入 %q", bad)
		}
	}
}

func TestSendVoiceValidationLimitsAndTurnCounter(t *testing.T) {
	var synthCalls atomic.Int32
	synth := func(context.Context, string) ([]byte, error) {
		synthCalls.Add(1)
		return []byte("mp3"), nil
	}
	p := initVoice(t, "zh", map[string]any{"max_per_turn": 1, "max_chars": 50}, synth)
	ctx := plugin.WithSessionID(context.Background(), "s1")

	// 超长拒绝且不调用合成
	longArgs, _ := json.Marshal(map[string]string{"text": strings.Repeat("字", 51)})
	if _, err := execVoice(p, ctx, string(longArgs)); err == nil || !strings.Contains(err.Error(), "50 字") {
		t.Fatalf("超字数应拒绝并说明上限: %v", err)
	}
	if synthCalls.Load() != 0 {
		t.Fatal("校验失败不应调用合成")
	}

	// 每轮上限：第一条成功（Web 已记录），第二条拒绝；轮次结束清理后可再发
	tool := p.Tools()[0].(*sendVoiceTool)
	tool.deliver = func(context.Context, llm.FilePart) error { return imbot.ErrNoMediaChannel }
	ctxRec := plugin.WithReplyAudio(ctx, func(llm.FilePart) error { return nil })
	out, err := tool.Execute(ctxRec, json.RawMessage(`{"text":"你好呀"}`))
	if err != nil || !strings.Contains(out, "网页") {
		t.Fatalf("Web 无通道但已落盘应视为成功: %q %v", out, err)
	}
	if _, err := tool.Execute(ctxRec, json.RawMessage(`{"text":"第二句"}`)); err == nil || !strings.Contains(err.Error(), "上限") {
		t.Fatalf("每轮上限应拒绝: %v", err)
	}
	p.OnTurnEnd(context.Background(), plugin.TurnEndEvent{SessionID: "s1"})
	if _, err := tool.Execute(ctxRec, json.RawMessage(`{"text":"下一轮"}`)); err != nil {
		t.Fatalf("轮次收尾清理后应可再发: %v", err)
	}
}

func TestSendVoiceResultMatrix(t *testing.T) {
	synthOK := func(context.Context, string) ([]byte, error) { return []byte("mp3"), nil }
	synthUnavailable := func(context.Context, string) ([]byte, error) { return nil, plugin.ErrSpeechUnavailable }
	synthBudget := func(context.Context, string) ([]byte, error) { return nil, plugin.ErrBudgetExceeded }

	cases := []struct {
		name     string
		synth    plugin.SynthesizeSpeechFunc
		recorded bool
		deliver  func(context.Context, llm.FilePart) error
		wantErr  bool
		wantSub  string
	}{
		{"sent_ok", synthOK, true, func(context.Context, llm.FilePart) error { return nil }, false, "不要再调用任何工具"},
		{"no_channel_recorded", synthOK, true, func(context.Context, llm.FilePart) error { return imbot.ErrNoMediaChannel }, false, "不要原样重复"},
		{"no_channel_not_recorded", synthOK, false, func(context.Context, llm.FilePart) error { return imbot.ErrNoMediaChannel }, true, "投递失败"},
		{"unknown", synthOK, true, func(context.Context, llm.FilePart) error { return imbot.ErrMediaDeliveryUnknown }, true, "请勿重复调用重发"},
		{"unsupported", synthOK, true, func(context.Context, llm.FilePart) error { return imbot.ErrMediaUnsupported }, true, "不支持发送语音"},
		{"target_unavailable", synthOK, true, func(context.Context, llm.FilePart) error { return imbot.ErrMediaTargetUnavailable }, true, "不可用"},
		{"tts_unavailable", synthUnavailable, false, nil, true, "未启用"},
		{"tts_budget", synthBudget, false, nil, true, "请勿重试"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := initVoice(t, "zh", nil, tc.synth)
			tool := p.Tools()[0].(*sendVoiceTool)
			if tc.deliver != nil {
				tool.deliver = tc.deliver
			}
			ctx := context.Background()
			if tc.recorded {
				ctx = plugin.WithReplyAudio(ctx, func(f llm.FilePart) error {
					if f.MediaType != "audio/mpeg" || !strings.HasSuffix(f.Name, ".mp3") || string(f.Data) != "mp3" {
						t.Errorf("FilePart 构造不符: %+v", f)
					}
					return nil
				})
			}
			out, err := tool.Execute(ctx, json.RawMessage(`{"text":"【笑】早点休息"}`))
			if (err != nil) != tc.wantErr {
				t.Fatalf("err=%v wantErr=%v out=%q", err, tc.wantErr, out)
			}
			text := out
			if err != nil {
				text = err.Error()
			}
			if !strings.Contains(text, tc.wantSub) {
				t.Fatalf("文本 %q 应包含 %q", text, tc.wantSub)
			}
		})
	}
}

func TestSendVoiceDeliverErrorNeverEchoesRawURLToModel(t *testing.T) {
	const rawToken = "123456:TelegramBotTokenSecret"
	p := initVoice(t, "zh", nil, func(context.Context, string) ([]byte, error) { return []byte("mp3"), nil })
	tool := p.Tools()[0].(*sendVoiceTool)
	tool.deliver = func(context.Context, llm.FilePart) error {
		return errors.New(`Post "https://api.telegram.org/bot` + rawToken + `/sendVoice": connection refused`)
	}
	_, err := tool.Execute(context.Background(), json.RawMessage(`{"text":"语音一句话"}`))
	if err == nil {
		t.Fatal("投递失败应返回错误")
	}
	if strings.Contains(err.Error(), rawToken) {
		t.Fatalf("工具回执不得把含 Bot Token 的原始投递错误带给模型: %v", err)
	}
}

func TestSendVoiceEnglishOutputsHaveNoChinese(t *testing.T) {
	p := initVoice(t, "en", map[string]any{"max_per_turn": 1, "max_chars": 50}, func(context.Context, string) ([]byte, error) {
		return []byte("mp3"), nil
	})
	tool := p.Tools()[0].(*sendVoiceTool)

	checkNoHan := func(label, s string) {
		if hanRe.MatchString(s) || !utf8.ValidString(s) {
			t.Fatalf("%s 英文工具输出含汉字: %q", label, s)
		}
	}
	checkNoHan("prompt", p.SystemPrompt())
	checkNoHan("desc", tool.Description())
	checkNoHan("schema", string(tool.Schema()))

	// 参数错误、超字数、成功回执、失败回执逐一验证
	for _, args := range []string{`{"text":""}`, `{"text":"` + strings.Repeat("a", 60) + `"}`, `{"text":"【unclosed"}`} {
		_, err := tool.Execute(context.Background(), json.RawMessage(args))
		if err == nil {
			t.Fatalf("预期错误: %s", args)
		}
		checkNoHan("arg err", err.Error())
	}

	tool.deliver = func(context.Context, llm.FilePart) error { return nil }
	ctx := plugin.WithReplyAudio(context.Background(), func(llm.FilePart) error { return nil })
	out, err := tool.Execute(ctx, json.RawMessage(`{"text":"Good night, sleep tight."}`))
	if err != nil {
		t.Fatal(err)
	}
	checkNoHan("sent ok", out)
	if !strings.Contains(out, "do not call any more tools") {
		t.Fatalf("成功回执必须说明不要再调用工具: %q", out)
	}

	tool.deliver = func(context.Context, llm.FilePart) error { return imbot.ErrMediaUnsupported }
	if _, err := tool.Execute(ctx, json.RawMessage(`{"text":"Hi"}`)); err == nil {
		t.Fatal("不支持语音应报错")
	} else {
		checkNoHan("unsupported err", err.Error())
	}

	tool.deliver = func(context.Context, llm.FilePart) error { return imbot.ErrMediaDeliveryUnknown }
	if _, err := tool.Execute(ctx, json.RawMessage(`{"text":"Hi again"}`)); err == nil {
		t.Fatal("unknown 应报错")
	} else {
		checkNoHan("unknown err", err.Error())
	}
}
