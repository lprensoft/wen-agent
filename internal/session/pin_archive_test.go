package session

import (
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

func TestDropTrailingUserMessage(t *testing.T) {
	s := newTestStore(t)
	meta, err := s.Create()
	if err != nil {
		t.Fatal(err)
	}
	user := StoredMessage{Message: llm.Message{Role: llm.RoleUser, Content: "重试我"}, TS: time.Now()}
	if err := s.Append(meta.ID, user); err != nil {
		t.Fatal(err)
	}
	// 内容或附件数对不上时原样保留。
	for _, tc := range []struct {
		name  string
		text  string
		imgs  int
		files int
	}{
		{"正文不同", "别的", 0, 0},
		{"图片数不同", "重试我", 1, 0},
		{"文件数不同", "重试我", 0, 1},
	} {
		if err := s.DropTrailingUserMessage(meta.ID, tc.text, tc.imgs, tc.files); err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		if _, msgs, err := s.Get(meta.ID); err != nil || len(msgs) != 1 {
			t.Fatalf("%s: 不应删除消息（%d 条, %v）", tc.name, len(msgs), err)
		}
	}
	// 匹配时删掉最后那条用户消息，Meta 仍保留。
	if err := s.DropTrailingUserMessage(meta.ID, "重试我", 0, 0); err != nil {
		t.Fatal(err)
	}
	got, msgs, err := s.Get(meta.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(msgs) != 0 || got.ID != meta.ID {
		t.Fatalf("匹配时只应删掉那条用户消息并保留 Meta（%d 条, %+v）", len(msgs), got)
	}
	// 末尾是助手回复时不动：重试不会越过已经完成的回复。
	if err := s.Append(meta.ID, user); err != nil {
		t.Fatal(err)
	}
	assistant := StoredMessage{Message: llm.Message{Role: llm.RoleAssistant, Content: "回了"}, TS: time.Now()}
	if err := s.Append(meta.ID, assistant); err != nil {
		t.Fatal(err)
	}
	if err := s.DropTrailingUserMessage(meta.ID, "重试我", 0, 0); err != nil {
		t.Fatal(err)
	}
	if _, msgs, err := s.Get(meta.ID); err != nil || len(msgs) != 2 {
		t.Fatalf("末尾是助手消息时不应删除（%d 条, %v）", len(msgs), err)
	}
}
