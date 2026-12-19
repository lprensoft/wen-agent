package session

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"wen/internal/llm"
)

func TestSetPinnedAndArchivedPreserveMessages(t *testing.T) {
	s := newTestStore(t)
	meta, err := s.Create()
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Append(meta.ID, StoredMessage{Message: llm.Message{Role: llm.RoleUser, Content: "你好"}, TS: time.Now()}); err != nil {
		t.Fatal(err)
	}

	if err := s.SetPinned(meta.ID, true); err != nil {
		t.Fatal(err)
	}
	got, msgs, err := s.Get(meta.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.PinnedAt == nil {
		t.Fatal("置顶后 pinned_at 应非空")
	}
	if len(msgs) != 1 || msgs[0].Content != "你好" {
		t.Fatalf("置顶不应改动消息: %+v", msgs)
	}

	if err := s.SetArchived(meta.ID, true); err != nil {
		t.Fatal(err)
	}
	got, _, err = s.Get(meta.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.ArchivedAt == nil || got.PinnedAt == nil {
		t.Fatalf("归档后两项都应保留: %+v", got)
	}

	if err := s.SetPinned(meta.ID, false); err != nil {
		t.Fatal(err)
	}
	if err := s.SetArchived(meta.ID, false); err != nil {
		t.Fatal(err)
	}
	got, _, err = s.Get(meta.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.PinnedAt != nil || got.ArchivedAt != nil {
		t.Fatalf("取消后应为空: %+v", got)
	}
}

func TestReadFileRoundTrip(t *testing.T) {
	s := newTestStore(t)
	meta, err := s.Create()
	if err != nil {
		t.Fatal(err)
	}
	stored, err := s.PutFile(meta.ID, "报告.txt", []byte("hello 文件"))
	if err != nil {
		t.Fatal(err)
	}
	got, err := s.ReadFile(meta.ID, stored)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "hello 文件" {
		t.Fatalf("ReadFile = %q", got)
	}
	if _, err := s.ReadFile(meta.ID, "../evil.txt"); err == nil {
		t.Fatal("路径穿越的文件名应被拒绝")
	}
}

func TestDeleteBackground(t *testing.T) {
	s := newTestStore(t)
	// 通道判定由装配层注入，测试里只认 qq_bot。
	s.SetChannelOrigin(func(origin string) bool { return origin == "qq_bot" })
	cases := []struct {
		name     string
		setup    func(id string)
		wantDone bool
	}{
		{
			name:  "前台创建的会话不删",
			setup: func(string) {},
		},
		{
			name: "已有真人交互的后台会话不删",
			setup: func(id string) {
				if err := s.SetCreatedBy(id, "heartbeat"); err != nil {
					t.Fatal(err)
				}
				if err := s.SetLastActive(id, time.Now()); err != nil {
					t.Fatal(err)
				}
			},
		},
		{
			name: "已归档的后台会话不删",
			setup: func(id string) {
				if err := s.SetCreatedBy(id, "heartbeat"); err != nil {
					t.Fatal(err)
				}
				if err := s.SetArchived(id, true); err != nil {
					t.Fatal(err)
				}
			},
		},
		{
			name: "已有真人消息但活跃时间缺失的后台会话不删",
			setup: func(id string) {
				if err := s.SetCreatedBy(id, "heartbeat"); err != nil {
					t.Fatal(err)
				}
				if err := s.Append(id, StoredMessage{Message: llm.Message{Role: llm.RoleUser, Content: "真人消息"}, TS: time.Now()}); err != nil {
					t.Fatal(err)
				}
			},
		},
		{
			name: "通道来源的真人消息不删",
			setup: func(id string) {
				if err := s.SetCreatedBy(id, "heartbeat"); err != nil {
					t.Fatal(err)
				}
				if err := s.Append(id, StoredMessage{Message: llm.Message{Role: llm.RoleUser, Content: "在吗"}, Origin: "qq_bot", TS: time.Now()}); err != nil {
					t.Fatal(err)
				}
			},
		},
		{
			name: "非通道插件来源的用户消息仍可清理",
			setup: func(id string) {
				if err := s.SetCreatedBy(id, "heartbeat"); err != nil {
					t.Fatal(err)
				}
				if err := s.Append(id, StoredMessage{Message: llm.Message{Role: llm.RoleUser, Content: "机器输入"}, Origin: "heartbeat", TS: time.Now()}); err != nil {
					t.Fatal(err)
				}
			},
			wantDone: true,
		},
		{
			name: "后台创建且从未交互的会话删除",
			setup: func(id string) {
				if err := s.SetCreatedBy(id, "heartbeat"); err != nil {
					t.Fatal(err)
				}
			},
			wantDone: true,
		},
	}
	for _, tc := range cases {
		meta, err := s.Create()
		if err != nil {
			t.Fatal(err)
		}
		// 后台会话自己留下的消息带来源，不算真人交互。
		if err := s.Append(meta.ID, StoredMessage{Message: llm.Message{Role: llm.RoleAssistant, Content: "内容"}, Origin: "heartbeat", TS: time.Now()}); err != nil {
			t.Fatal(err)
		}
		stored, err := s.PutFile(meta.ID, "a.txt", []byte("附件"))
		if err != nil {
			t.Fatal(err)
		}
		tc.setup(meta.ID)
		done, err := s.DeleteBackground(meta.ID)
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		if done != tc.wantDone {
			t.Fatalf("%s: done = %v, want %v", tc.name, done, tc.wantDone)
		}
		if tc.wantDone {
			if _, _, err := s.Get(meta.ID); err == nil {
				t.Errorf("%s: 会话文件应已删除", tc.name)
			}
			if _, err := os.Stat(filepath.Join(s.dir, meta.ID)); !os.IsNotExist(err) {
				t.Errorf("%s: 附件目录应一并删除（err=%v）", tc.name, err)
			}
			continue
		}
		if _, msgs, err := s.Get(meta.ID); err != nil || len(msgs) < 1 {
			t.Errorf("%s: 会话应原样保留（%d 条, %v）", tc.name, len(msgs), err)
		}
		if got, err := s.ReadFile(meta.ID, stored); err != nil || string(got) != "附件" {
			t.Errorf("%s: 附件应原样保留（%q, %v）", tc.name, got, err)
		}
	}
	// 已经不存在的会话按「没删」返回，不报错。
	if done, err := s.DeleteBackground("20200101-000000-abcdef"); err != nil || done {
		t.Fatalf("不存在的会话: done=%v err=%v", done, err)
	}
}

func TestAppendInteractiveUpdatesLastActive(t *testing.T) {
	s := newTestStore(t)
	meta, err := s.Create()
	if err != nil {
		t.Fatal(err)
	}
	at := time.Date(2026, 12, 19, 10, 0, 0, 0, time.Local)
	msg := StoredMessage{Message: llm.Message{Role: llm.RoleUser, Content: "在吗"}, TS: at}
	if err := s.AppendInteractive(meta.ID, msg, at); err != nil {
		t.Fatal(err)
	}
	got, msgs, err := s.Get(meta.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.LastActiveAt == nil || !got.LastActiveAt.Equal(at) {
		t.Fatalf("LastActiveAt = %v, want %v", got.LastActiveAt, at)
	}
	if len(msgs) != 1 || msgs[0].Content != "在吗" {
		t.Fatalf("消息未追加: %+v", msgs)
	}
}
