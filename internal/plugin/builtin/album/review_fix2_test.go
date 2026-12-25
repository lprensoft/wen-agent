package album

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"wen/internal/llm"
	"wen/internal/plugin"
)

// 复审问题 1：caption_auto.json 损坏（含语法错、null、非对象）时立即停止批次、不进模型，
// 并进入独立于磁盘的内存退避，绝不在三个模拟秒内反复调用三次模型且返回 nil。
func TestCaptionBookCorruptNeverBurnsModelCalls(t *testing.T) {
	for _, corrupt := range []string{`{"last_run":`, `null`, `[1,2]`} {
		t.Run(corrupt, func(t *testing.T) {
			calls := 0
			env := setupWithSession(t, map[string]any{"auto_caption": true}, func(_ context.Context, _ string, _ []llm.ImagePart) (string, error) {
				calls++
				return "不应被调用的说明", nil
			})
			p, s := env.p, env.p.settings()
			put(t, s.root, "hot.png", pngData)
			if err := os.WriteFile(s.captionState, []byte(corrupt), 0600); err != nil {
				t.Fatal(err)
			}

			now := env.m.Now()
			next, ok := p.NextBackgroundAt(now)
			if !ok || !next.After(now.Add(time.Minute)) {
				t.Fatalf("NextBackgroundAt with corrupt book = %v (must be well in future to avoid 1s loop)", next)
			}

			// 第一次到点执行：直接报错返回、不调用模型、写入内存退避。
			err := p.RunBackground(context.Background(), now)
			if err == nil || !errors.Is(err, errCaptionBookRead) {
				t.Fatalf("first RunBackground want errCaptionBookRead, got %v", err)
			}
			// 连续五个模拟秒反复触发：退避期内返回 nil 但绝不再碰模型。
			for sec := 1; sec <= 5; sec++ {
				if err := p.RunBackground(context.Background(), now.Add(time.Duration(sec)*time.Second)); err != nil {
					t.Fatalf("RunBackground inside backoff sec=%d returned err: %v", sec, err)
				}
			}
			if calls != 0 {
				t.Fatalf("model called %d times despite corrupt progress file", calls)
			}

			// 手动按钮同样在读进度处停住，不调用模型并给出指向进度文件的明确错误。
			_ = p.StartAction(context.Background(), captionNow)
			st := waitAlbumAction(t, p, captionNow)
			if st.Status != plugin.ActionError || !strings.Contains(st.Message, "caption_auto.json") {
				t.Fatalf("manual action on corrupt book state = %+v", st)
			}
			if calls != 0 {
				t.Fatalf("manual action called model %d times", calls)
			}

			// 退避过后磁盘仍坏：依旧零调用；修好磁盘后退避结束能正常恢复生成。
			late := now.Add(captionFailureBackoff + time.Minute)
			if err := p.RunBackground(context.Background(), late); err == nil {
				t.Fatal("corrupt book still present after backoff should error again")
			}
			if err := os.Remove(s.captionState); err != nil {
				t.Fatal(err)
			}
			// 上一步 late 失败按防重试设计把退避续到了 late+15min，所以等它过完再验证恢复。
			recoverAt := late.Add(captionFailureBackoff + time.Second)
			if err := p.RunBackground(context.Background(), recoverAt); err != nil {
				t.Fatalf("RunBackground after repairing file: %v", err)
			}
			if calls != 1 {
				t.Fatalf("expected 1 model call after repair, got %d", calls)
			}
			captions, err := load[map[string]string](s.captions)
			check(t, err)
			if captions["hot.png"] != "不应被调用的说明" {
				t.Fatalf("caption after recovery = %q", captions["hot.png"])
			}
			book, bErr := p.readCaptionBook(s)
			check(t, bErr)
			if book.LastRun.IsZero() {
				t.Fatal("LastRun not persisted after successful recovery")
			}
		})
	}
}

func waitAlbumAction(t *testing.T, p *Plugin, key string) plugin.ActionState {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		st, err := p.ActionState(key)
		if err != nil {
			t.Fatal(err)
		}
		if st.Status != plugin.ActionPending {
			return st
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("action did not settle")
	return plugin.ActionState{}
}

// 复审问题 2：检查输出明确「本域与共享」口径并给出提示；里人格跨域可读时的真实清单走 Scope.Read。
func TestInspectCountScopeExplicit(t *testing.T) {
	env := setupWithSession(t, nil, nil)
	p := env.p
	env.putUserImage(t, "outer", distinctPNG(41))
	env.putUserImage(t, "inner", distinctPNG(141))
	if _, err := collectExec(t, p, scopedCtx("outer", []string{"outer"}, env.sid), `{}`); err != nil {
		t.Fatal(err)
	}
	if _, err := collectExec(t, p, scopedCtx("inner", []string{"inner"}, env.sid), `{}`); err != nil {
		t.Fatal(err)
	}
	// 表里人格各收藏一张：inner 域的「本域与共享」口径计数为 1，且输出里写明这个口径。
	msg, err := p.inspect(context.Background(), p.settings())
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"inner：可发 1 张，冷却中 0 张。", "本域与共享照片", "实际可发清单以对话内列表为准"} {
		if !strings.Contains(msg, want) {
			t.Fatalf("inspect missing %q:\n%s", want, msg)
		}
	}
	// 而里人格真实轮次的 Scope.Read 含 outer 时，list_photos 列出全部 2 张（口径提示与实际机制不矛盾）。
	realInnerList, err := p.Tools()[0].Execute(scopedCtx("inner", []string{"outer", "inner"}, env.sid), []byte(`{"include_cooldown":true}`))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(realInnerList, "共 2 张") {
		t.Fatalf("inner actual list should contain 2 photos: %s", realInnerList)
	}
}
