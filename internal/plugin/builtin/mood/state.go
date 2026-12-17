// Package mood 提供心情的系统插件：角色有一个此刻的心情值，由模型按互动的演绎
// 增减，并随时间向平静回归；当前心情每轮注入上下文，影响表达方式。
//
// 插件只维护数值与回归，不写台词——心情怎么体现在说话与动作上由模型按角色决定。
//
// 本插件依赖 roleplay：没有角色，就没有「谁的心情」。
package mood

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"wen/internal/atomicfile"
	"wen/internal/i18n"
	"wen/internal/prompt"
)

// errHistoryCorrupt 标出 history.json 内容损坏；临时 I/O 错误不带这个标记，
// 读不到时保留原文件、等下次重试，不能从空表覆盖。
var errHistoryCorrupt = errors.New("mood history corrupt")

var historyIDSeq uint64

// newHistoryIdentity 给一次心情变化生成唯一身份与持久化的发生顺序。手动时钟下
// 同一时刻可能发生多次变化：ID 用于去重，Order 由真实时间与进程内序号组成，
// 时间戳相同的事件按实际发生先后排序。
func newHistoryIdentity() (id, order string) {
	seq := atomic.AddUint64(&historyIDSeq, 1)
	nano := time.Now().UnixNano()
	return fmt.Sprintf("%x-%x", nano, seq), fmt.Sprintf("%020d-%020d", nano, seq)
}

const (
	// 心情的量程。0 为平静，越高越开心、越低越沮丧。
	moodMin = -100
	moodMax = 100

	// maxReasonRunes 限制起因的长度。它由模型写入又逐轮进 system 消息，
	// 是一条从工具参数直通系统提示词的通路，必须压掉换行并限死长度。
	maxReasonRunes = 40

	// historyRetentionDays 是心情历史保留的天数，与「她的一天」回看窗口对齐。
	historyRetentionDays = 90
	// maxHistoryEntries 兜住总条数：分档变化通常不多，但不能无限长。
	maxHistoryEntries = 600

	historyDateLayout = "2006-01-02"
)

// State 是一个可见域里角色此刻的心情。
type State struct {
	Value   int       `json:"value"`
	Reason  string    `json:"reason,omitempty"`
	Updated time.Time `json:"updated"`
}

// HistoryEntry 是心情分档变化的一条记录：记变化前后的数值与新的起因，
// 展示时再按语言换成「平静 → 愉快」。
type HistoryEntry struct {
	ID     string    `json:"id,omitempty"`
	Order  string    `json:"order,omitempty"`
	At     time.Time `json:"at"`
	From   int       `json:"from"`
	To     int       `json:"to"`
	Reason string    `json:"reason,omitempty"`
}

type historyFile struct {
	Entries []HistoryEntry `json:"entries"`
}

// Store 管理一个可见域的心情。单个 JSON 文件，每次操作重新读取不做缓存。
type Store struct {
	mu sync.Mutex
	// lang 是进程语言。这个库的错误会经工具返回给模型，因此要跟着语言走。
	lang string
	dir  string
	path string
}

// NewStore 建立指向 <dir>/mood.json 的心情库。
func NewStore(lang, dir string) *Store {
	return &Store{lang: lang, dir: dir, path: filepath.Join(dir, "mood.json")}
}

// Current 返回按回归速率折算到此刻的心情。第二个返回值表示是否有过记录——
// 没有记录时不注入，由提示词里的「按平静起算」兜住。
func (s *Store) Current(decayPerHour int, now time.Time) (State, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	st, ok, err := s.load()
	if err != nil || !ok {
		return State{}, false, err
	}
	return decay(st, decayPerHour, now), true, nil
}

// Apply 先把心情按回归速率折算到此刻，再叠加这一次的变化量。
// 折算放在叠加之前：不然隔了一天再调整，会从一天前那个还没回落的值上继续加。
//
// 折算的结果只在写入时落盘，读取路径不回写——读一次写一次盘没有必要，
// 而且会让并发的读把彼此的时间戳覆盖掉。
func (s *Store) Apply(delta, maxDelta, decayPerHour int, reason string, now time.Time) (State, int, error) {
	if delta == 0 {
		return State{}, 0, fmt.Errorf("%s", prompt.T(s.lang, "prompt.mood.result.zero_delta", "变化量不能为 0"))
	}
	applied := clamp(delta, -maxDelta, maxDelta)

	s.mu.Lock()
	defer s.mu.Unlock()
	st, ok, err := s.load()
	if err != nil {
		return State{}, 0, err
	}
	before := 0
	if ok {
		before = decay(st, decayPerHour, now).Value
	}

	out := State{
		Value:   clamp(before+applied, moodMin, moodMax),
		Reason:  clipReason(reason),
		Updated: now,
	}
	if err := s.save(out); err != nil {
		return State{}, 0, err
	}
	s.recordHistoryLocked(before, out.Value, out.Reason, now)
	return out, applied, nil
}

// Clear 抹掉本库的心情记录。文件不存在时不算错误。
// 重置前先把心情按回归速率折算到此刻：已经自然回落至平静的，不该凭空多记一条
// 「愉快 → 平静」的分档变化。
func (s *Store) Clear(decayPerHour int, now time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	st, had, _ := s.load()
	if err := os.Remove(s.path); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf(prompt.T(s.lang, "prompt.mood.store.reset_failed", "重置心情失败: %w"), err)
	}
	if had {
		before := decay(st, decayPerHour, now).Value
		s.recordHistoryLocked(before, 0, "", now)
	}
	return nil
}

// Set 把心情直接设成给定值：这是人从状态页修正用的绝对设值，不是模型的增量。
// 设成 0 且没有起因时清掉记录——「平静」本来就是没有记录时的默认。
func (s *Store) Set(value int, reason string, now time.Time) (State, error) {
	return s.SetFields(&value, &reason, 0, now)
}

// SetFields 只改传了的项（nil 表示没改），在锁内先按回落速率折算到此刻再合并。
// 两个窗口分别改数值和起因时，各自只提交自己动过的那一项。
func (s *Store) SetFields(value *int, reason *string, decayPerHour int, now time.Time) (State, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	st, ok, err := s.load()
	if err != nil {
		return State{}, err
	}
	before := 0
	if ok {
		st = decay(st, decayPerHour, now)
		before = st.Value
	}
	if value != nil {
		st.Value = clamp(*value, moodMin, moodMax)
	}
	if reason != nil {
		st.Reason = clipReason(*reason)
	}
	st.Updated = now
	if st.Value == 0 && st.Reason == "" {
		if err := os.Remove(s.path); err != nil && !os.IsNotExist(err) {
			return State{}, fmt.Errorf(prompt.T(s.lang, "prompt.mood.store.reset_failed", "重置心情失败: %w"), err)
		}
		s.recordHistoryLocked(before, 0, "", now)
		return State{}, nil
	}
	if err := s.save(st); err != nil {
		return State{}, err
	}
	s.recordHistoryLocked(before, st.Value, st.Reason, now)
	return st, nil
}

func (s *Store) load() (State, bool, error) {
	raw, err := os.ReadFile(s.path)
	if err != nil {
		if os.IsNotExist(err) {
			return State{}, false, nil
		}
		return State{}, false, fmt.Errorf(prompt.T(s.lang, "prompt.mood.store.read_failed", "读取心情失败: %w"), err)
	}
	var st State
	if err := json.Unmarshal(raw, &st); err != nil {
		return State{}, false, fmt.Errorf(prompt.T(s.lang, "prompt.mood.store.corrupt", "心情记录文件损坏: %w"), err)
	}
	st.Value = clamp(st.Value, moodMin, moodMax) // 手改过的文件不该把量程撑破
	return st, true, nil
}

// save 原子写回，权限 0600：心情记录属于对话内容的一部分。
func (s *Store) save(st State) error {
	raw, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return fmt.Errorf(prompt.T(s.lang, "prompt.mood.store.save_failed", "保存心情失败: %w"), err)
	}
	if err := os.MkdirAll(s.dir, 0o700); err != nil {
		return fmt.Errorf(prompt.T(s.lang, "prompt.mood.store.mkdir_failed", "创建心情目录失败: %w"), err)
	}
	tmp := s.path + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return fmt.Errorf(prompt.T(s.lang, "prompt.mood.store.save_failed", "保存心情失败: %w"), err)
	}
	if err := atomicfile.Rename(tmp, s.path); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf(prompt.T(s.lang, "prompt.mood.store.save_failed", "保存心情失败: %w"), err)
	}
	return nil
}

// ---------- 心情历史 ----------

func (s *Store) historyPath() string { return filepath.Join(s.dir, "history.json") }

// historyPendingPath 是历史写不进时的待补写文件。history.json 被短暂占用时，
// 本次变化先落在这里：读取路径照样展示，下次写入成功或启动时补进历史。
// 单独一个文件而不是塞进 mood.json：心情归零时状态文件会被删掉，待写记录不能跟着丢。
func (s *Store) historyPendingPath() string {
	return filepath.Join(s.dir, "history_pending.json")
}

func (s *Store) loadHistoryFile(path string) (historyFile, error) {
	var f historyFile
	raw, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return f, nil
		}
		return f, err
	}
	if err := json.Unmarshal(raw, &f); err != nil {
		return historyFile{}, fmt.Errorf("%w: %v", errHistoryCorrupt, err)
	}
	return f, nil
}

func (s *Store) loadHistory() (historyFile, error) {
	return s.loadHistoryFile(s.historyPath())
}

func (s *Store) loadPendingHistory() (historyFile, error) {
	return s.loadHistoryFile(s.historyPendingPath())
}

func (s *Store) saveHistoryFile(path string, f historyFile) error {
	raw, err := json.MarshalIndent(f, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(s.dir, 0o700); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return err
	}
	if err := atomicfile.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

func (s *Store) saveHistory(f historyFile) error {
	return s.saveHistoryFile(s.historyPath(), f)
}

// trimMoodHistory 按事件时间稳定排序、按保留期与条数上限裁剪；历史与待写文件
// 共用同一口径。先排序再截断，合并待写记录时不会因追加顺序把较早的记录留下、
// 把稍晚的记录淘汰。
func trimMoodHistory(entries []HistoryEntry, now time.Time) []HistoryEntry {
	cutoff := now.AddDate(0, 0, -historyRetentionDays)
	kept := make([]HistoryEntry, 0, len(entries))
	for _, e := range entries {
		if e.At.IsZero() || e.At.Before(cutoff) {
			continue
		}
		kept = append(kept, e)
	}
	sortMoodHistory(kept)
	if len(kept) > maxHistoryEntries {
		kept = kept[len(kept)-maxHistoryEntries:]
	}
	return kept
}

// sortMoodHistory 按事件时间排序；时间相同时按持久化的发生顺序排，
// 旧数据没有顺序时保持原有追加顺序。
func sortMoodHistory(entries []HistoryEntry) {
	sort.SliceStable(entries, func(i, j int) bool {
		a, b := entries[i], entries[j]
		if !a.At.Equal(b.At) {
			return a.At.Before(b.At)
		}
		if a.Order == b.Order {
			return false
		}
		if a.Order == "" {
			return true
		}
		if b.Order == "" {
			return false
		}
		return a.Order < b.Order
	})
}

// sameHistoryEntry 判断两条记录是否是同一次变化：待写记录补进历史时据此去重，
// 避免写入成功后清理待写文件失败导致重启后重复。任一方带 ID 就只认 ID，避免新
// 事件与没有 ID 的旧事件按字段误合并；只有双方都没有 ID 的旧数据才退回比较字段。
func sameHistoryEntry(a, b HistoryEntry) bool {
	if a.ID != "" || b.ID != "" {
		return a.ID == b.ID
	}
	return a.At.Equal(b.At) && a.From == b.From && a.To == b.To && a.Reason == b.Reason
}

func moodHistoryHas(entries []HistoryEntry, e HistoryEntry) bool {
	for _, x := range entries {
		if sameHistoryEntry(x, e) {
			return true
		}
	}
	return false
}

// mergePendingLocked 把待写文件里的记录并入 f（去重），返回是否确实有待写条目。
// 待写文件暂时读不到时保持原样，不拿空表覆盖，也不影响本次历史读写。
// 调用方需持有 s.mu。
func (s *Store) mergePendingLocked(f *historyFile) bool {
	pf, err := s.loadPendingHistory()
	if err != nil {
		i18n.Logf(s.lang, "log.mood.history_corrupt", "mood: 读取心情历史失败: %v", err)
		if !errors.Is(err, errHistoryCorrupt) {
			return false
		}
		pf = historyFile{}
	}
	if len(pf.Entries) == 0 {
		return false
	}
	for _, e := range pf.Entries {
		if !moodHistoryHas(f.Entries, e) {
			f.Entries = append(f.Entries, e)
		}
	}
	return true
}

// clearPendingLocked 在待写条目已经写进历史后清空待写文件。调用方需持有 s.mu。
func (s *Store) clearPendingLocked() {
	if err := s.saveHistoryFile(s.historyPendingPath(), historyFile{}); err != nil {
		i18n.Logf(s.lang, "log.mood.history_save_failed", "mood: 保存心情历史失败: %v", err)
	}
}

// queuePendingLocked 把一条还没写进历史的记录追加进待写文件。调用方需持有 s.mu。
func (s *Store) queuePendingLocked(entry HistoryEntry, now time.Time) {
	pf, err := s.loadPendingHistory()
	if err != nil {
		i18n.Logf(s.lang, "log.mood.history_corrupt", "mood: 读取心情历史失败: %v", err)
		if !errors.Is(err, errHistoryCorrupt) {
			return // 待写文件也被占用：不能拿空表覆盖，留待下次
		}
		pf = historyFile{}
	}
	if !moodHistoryHas(pf.Entries, entry) {
		pf.Entries = append(pf.Entries, entry)
	}
	pf.Entries = trimMoodHistory(pf.Entries, now)
	if err := s.saveHistoryFile(s.historyPendingPath(), pf); err != nil {
		i18n.Logf(s.lang, "log.mood.history_save_failed", "mood: 保存心情历史失败: %v", err)
	}
}

// prunePendingLocked 只裁剪并持久化待写文件：历史仍写不进时，启动清理照样
// 去掉过期待写条目，避免它们在盘上无限累积。调用方需持有 s.mu。
func (s *Store) prunePendingLocked(now time.Time) {
	pf, err := s.loadPendingHistory()
	corrupt := false
	if err != nil {
		i18n.Logf(s.lang, "log.mood.history_corrupt", "mood: 读取心情历史失败: %v", err)
		if !errors.Is(err, errHistoryCorrupt) {
			return
		}
		pf = historyFile{}
		corrupt = true
	}
	trimmed := trimMoodHistory(pf.Entries, now)
	if !corrupt && len(trimmed) == len(pf.Entries) {
		return
	}
	pf.Entries = trimmed
	if err := s.saveHistoryFile(s.historyPendingPath(), pf); err != nil {
		i18n.Logf(s.lang, "log.mood.history_save_failed", "mood: 保存心情历史失败: %v", err)
	}
}

// moodBandIndex 与 band / moodBandLabel 的分档线一致，只用来判断是不是真的换了档。
func moodBandIndex(v int) int {
	switch {
	case v <= -70:
		return 0
	case v <= -40:
		return 1
	case v <= -15:
		return 2
	case v < 15:
		return 3
	case v < 40:
		return 4
	case v < 70:
		return 5
	default:
		return 6
	}
}

// recordHistoryLocked 只在分档变化时追加一条，档内的小幅波动不落盘。
// 调用方需持有 s.mu。
func (s *Store) recordHistoryLocked(from, to int, reason string, now time.Time) {
	if moodBandIndex(from) == moodBandIndex(to) {
		return
	}
	id, order := newHistoryIdentity()
	entry := HistoryEntry{ID: id, Order: order, At: now, From: from, To: to, Reason: clipReason(reason)}
	f, err := s.loadHistory()
	if err != nil {
		i18n.Logf(s.lang, "log.mood.history_corrupt", "mood: 读取心情历史失败: %v", err)
		if !errors.Is(err, errHistoryCorrupt) {
			// 文件被短暂占用等 I/O 错误：原文件还在，不能从空表覆盖；
			// 先把这条记进待写文件，等历史可写时补回去。
			s.queuePendingLocked(entry, now)
			return
		}
		f = historyFile{}
	}
	hadPending := s.mergePendingLocked(&f)
	f.Entries = append(f.Entries, entry)
	f.Entries = trimMoodHistory(f.Entries, now)
	if err := s.saveHistory(f); err != nil {
		i18n.Logf(s.lang, "log.mood.history_save_failed", "mood: 保存心情历史失败: %v", err)
		s.queuePendingLocked(entry, now)
		return
	}
	if hadPending {
		s.clearPendingLocked()
	}
}

// History 只读地返回本域的心情历史副本，含尚未写进历史文件的待补写条目。
func (s *Store) History() ([]HistoryEntry, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	f, err := s.loadHistory()
	if err != nil {
		return nil, err
	}
	// 只读路径不写盘：待写条目直接并进返回结果，展示同样不丢；合并后同样按
	// 事件时间排序并只保留最近 maxHistoryEntries 条，不会超过上限。
	s.mergePendingLocked(&f)
	sortMoodHistory(f.Entries)
	if len(f.Entries) > maxHistoryEntries {
		f.Entries = f.Entries[len(f.Entries)-maxHistoryEntries:]
	}
	out := make([]HistoryEntry, len(f.Entries))
	copy(out, f.Entries)
	return out, nil
}

// PruneHistory 清掉保留期外的历史，并尽量把待写记录补进历史；
// 文件损坏时保留原样并返回错误。
func (s *Store) PruneHistory(now time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	f, err := s.loadHistory()
	if err != nil {
		// 历史暂时读不到：待写文件仍先独立裁剪，避免长期写不进历史时过期条目积在盘上。
		s.prunePendingLocked(now)
		return err
	}
	hadPending := s.mergePendingLocked(&f)
	trimmed := trimMoodHistory(f.Entries, now)
	if hadPending || len(trimmed) != len(f.Entries) {
		f.Entries = trimmed
		if err := s.saveHistory(f); err != nil {
			if hadPending {
				s.prunePendingLocked(now)
			}
			return err
		}
		if hadPending {
			s.clearPendingLocked()
		}
		return nil
	}
	s.prunePendingLocked(now)
	return nil
}

// decay 把心情按每小时若干点向 0 靠拢。真人不会把一次不快原样带到三天以后。
//
// 回归量由落盘时记下的时间戳与当前时间作差算得，不含推测；时间戳缺失或倒流
// （改过系统时钟）时原样返回，不猜。回落到 0 时连起因一起丢掉——心情都平了，
// 那件事就不该再挂在提示词里。
func decay(st State, perHour int, now time.Time) State {
	if perHour <= 0 || st.Value == 0 || st.Updated.IsZero() {
		return st
	}
	elapsed := now.Sub(st.Updated)
	if elapsed <= 0 {
		return st
	}
	drop := int(float64(perHour) * elapsed.Hours())
	if drop <= 0 {
		return st
	}
	if st.Value > 0 {
		st.Value = max(st.Value-drop, 0)
	} else {
		st.Value = min(st.Value+drop, 0)
	}
	if st.Value == 0 {
		st.Reason = ""
	}
	return st
}

// clipReason 规整起因：压掉换行与连续空白，超长截断。
// 这里截断而不报错——起因只是给演绎承接用的辅助信息，为它中断一次调整不值得。
func clipReason(reason string) string {
	reason = strings.Join(strings.Fields(reason), " ")
	if r := []rune(reason); len(r) > maxReasonRunes {
		return string(r[:maxReasonRunes])
	}
	return reason
}

func clamp(v, lo, hi int) int { return min(max(v, lo), hi) }
