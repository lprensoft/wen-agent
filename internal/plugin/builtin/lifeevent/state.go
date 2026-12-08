package lifeevent

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

// dateLayout 是日期的写法，与身体状况那边同一套。
const dateLayout = "2006-01-02"

// Event 是发生过的一件事。
//
// Kind 是中文规范值（prompt.Enum 的规范形式），落盘与比对都按它；给模型看的时候
// 才按语言译回去。Text 是模型写下的那件事本身；生成失败时它为空，只剩性质。
//
// Session 是这件事的归属会话：生成时定下，重试时仍送回同一个会话——最近活跃的
// 会话可能已经换了人，把旧事送到新会话里就是串了人格。
//
// Read 是生成正文时那份可读范围：正文里可能出现那一份里的任何名字，投递时要核对
// 现在的范围还盖得住它。nil 表示「不限制」，与空列表不同，不能省。
type Event struct {
	ID      string    `json:"id"`
	At      time.Time `json:"at"`
	Kind    string    `json:"kind"`
	Text    string    `json:"text"`
	Domain  string    `json:"domain"`
	Session string    `json:"session,omitempty"`
	Read    []string  `json:"read"`
}

// ScopeRecord 是一个会话最近一轮裁决出的可见域。
//
// Read 不能省：nil（不限制）与空列表（只读共享）语义不同，落盘时省掉就分不出来了。
type ScopeRecord struct {
	Write string   `json:"write"`
	Read  []string `json:"read"`
}

// state 是落盘的一份状态。
//
// NextAt 是下一次检查的时刻——查询后台工作的地方读它，不另算，免得算出两个答案。
// Pending 是已经生成、还没送达的事：生成花了一次辅助调用，重试时不该再花一次。
type state struct {
	NextAt    time.Time              `json:"next_at"`
	LastCheck time.Time              `json:"last_check"`
	LastEvent time.Time              `json:"last_event"`
	Day       string                 `json:"day"`
	DayCount  int                    `json:"day_count"`
	Events    []Event                `json:"events"`
	Pending   *Event                 `json:"pending,omitempty"`
	Scopes    map[string]ScopeRecord `json:"scopes,omitempty"`

	// WaitForDailyCap 表示 NextAt 因当天额度用完而推到了次日。
	WaitForDailyCap bool `json:"wait_for_daily_cap,omitempty"`
}

// dayCount 报今天已经发生了几件。跨过日界就重新数。
func (s state) dayCount(now time.Time) int {
	if s.Day != now.Format(dateLayout) {
		return 0
	}
	return s.DayCount
}

// statePath 是状态文件的位置。
func (p *Plugin) statePath() string {
	return filepath.Join(p.base, "state.json")
}

// loadState 读回状态。读不出来就当作没有——一份坏文件不该让这个插件起不来。
func (p *Plugin) loadState() {
	b, err := os.ReadFile(p.statePath())
	if err != nil {
		return
	}
	var st state
	if err := json.Unmarshal(b, &st); err != nil {
		return
	}
	p.mu.Lock()
	p.st = st
	p.mu.Unlock()
}

// saveState 落盘状态。
//
// 整个过程串行：取快照、写临时文件、替换文件都在一把专门的锁里。前台的 TurnPrompt
// 记人格与后台任务更新待办都会调它，两次保存并发时若各写各的临时文件，旧的快照可能
// 最后落盘，把新状态盖掉——重启后域记录丢失，待办重发。
func (p *Plugin) saveState() {
	p.saveMu.Lock()
	defer p.saveMu.Unlock()

	p.mu.RLock()
	b, err := json.MarshalIndent(p.st, "", "  ")
	p.mu.RUnlock()
	if err != nil {
		return
	}
	path := p.statePath()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return
	}
	// 临时文件带进程号：两个进程各写各的，不会抢同一个文件。
	tmp := fmt.Sprintf("%s.tmp.%d", path, os.Getpid())
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
	}
}
