package lifeevent

import (
	"encoding/json"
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
type Event struct {
	ID     string    `json:"id"`
	At     time.Time `json:"at"`
	Kind   string    `json:"kind"`
	Text   string    `json:"text"`
	Domain string    `json:"domain"`
}

// state 是落盘的一份状态。
//
// NextAt 是下一次检查的时刻——查询后台工作的地方读它，不另算，免得算出两个答案。
// Pending 是已经生成、还没送达的事：生成花了一次辅助调用，重试时不该再花一次。
type state struct {
	NextAt    time.Time         `json:"next_at"`
	LastCheck time.Time         `json:"last_check"`
	LastEvent time.Time         `json:"last_event"`
	Day       string            `json:"day"`
	DayCount  int               `json:"day_count"`
	Events    []Event           `json:"events"`
	Pending   *Event            `json:"pending,omitempty"`
	Scopes    map[string]string `json:"scopes,omitempty"`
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

// saveState 落盘状态。先写临时文件再改名：写到一半断电不该留下一份坏文件。
func (p *Plugin) saveState() {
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
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
	}
}
