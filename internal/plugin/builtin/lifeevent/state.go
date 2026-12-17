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
// 才按语言译回去。Text 是模型在那一轮里经 record_life_event 记下的那件事本身；
// 没记下来时它为空，只剩性质。
//
// Domain 与 Read 是事情发生时这一轮裁决出的可见域：注入「最近发生的事」与投递
// 开口理由时据此过滤。Read 的 nil（不限制）与空列表（只读共享）语义不同，不能省。
type Event struct {
	ID      string    `json:"id"`
	At      time.Time `json:"at"`
	Kind    string    `json:"kind"`
	Text    string    `json:"text"`
	Domain  string    `json:"domain"`
	Session string    `json:"session,omitempty"`
	Read    []string  `json:"read"`
}

// state 是落盘的一份状态。
//
// NextAt 是下一次可以发生外部输入的时刻：只有心跳轮次会读它，事件就排在心跳上。
// WaitForDailyCap 表示 NextAt 因当天额度用完而推到了次日。
type state struct {
	NextAt          time.Time `json:"next_at"`
	LastCheck       time.Time `json:"last_check"`
	LastEvent       time.Time `json:"last_event"`
	Day             string    `json:"day"`
	DayCount        int       `json:"day_count"`
	Events          []Event   `json:"events"`
	WaitForDailyCap bool      `json:"wait_for_daily_cap,omitempty"`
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
// 旧版本留下的字段（如 pending、scopes）会被解码器直接忽略。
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

// saveState 把当前状态落盘。
//
// 整个过程串行：取快照、写临时文件、替换文件都在一把专门的锁里。事件收尾与排期
// 判断可能并发调它，两次保存各写各的临时文件时，旧的快照可能最后落盘把新状态盖掉。
// 保留期在统一落盘路径上生效：不管哪条分支触发保存（例如心跳概率未中、按上限
// 排到次日），写出去的文件与内存里的表都不带过期事件。
func (p *Plugin) saveState() {
	p.saveMu.Lock()
	defer p.saveMu.Unlock()

	now := p.nowTime()
	p.mu.Lock()
	p.st.Events = trimEvents(p.st.Events, now)
	b, err := json.MarshalIndent(p.st, "", "  ")
	p.mu.Unlock()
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
