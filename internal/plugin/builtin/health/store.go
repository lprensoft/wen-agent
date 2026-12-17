package health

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

// errHistoryCorrupt 标出 history.json 内容损坏；读取时的临时 I/O 错误不带这个
// 标记，处理方式相反：临时读不到时保留原文件、等下次重试，不能从空表覆盖。
var errHistoryCorrupt = errors.New("health history corrupt")

var historyKeySeq uint64

// newHistoryKey 给一次新病程生成跨清除周期唯一的身份：清掉身体状况后序号会
// 从 1 重新开始，但旧历史可能还在，历史去重不能只看序号。
func newHistoryKey() string {
	return fmt.Sprintf("%x-%x", time.Now().UnixNano(), atomic.AddUint64(&historyKeySeq, 1))
}

const (
	// historyRetentionDays 是病程记录保留的天数，与「她的一天」回看窗口对齐。
	historyRetentionDays = 90
	maxHistoryEntries    = 600

	historyDateLayout = "2006-01-02"
	historyOnset      = "onset"
	historyRecovered  = "recovered"
)

// HistoryEntry 是一条病程记录：登记时记发作，标记痊愈或走完病程时记痊愈。
// ConditionID 是这次病程的稳定身份，与 Kind 一起确定一条记录；写入失败后重试
// 或读取路径补记时据此去重，不再依赖发生时刻。
type HistoryEntry struct {
	ConditionID string    `json:"condition_id,omitempty"`
	At          time.Time `json:"at"`
	Kind        string    `json:"kind"`
	Name        string    `json:"name"`
	Peak        int       `json:"peak,omitempty"`
	Care        string    `json:"care,omitempty"`
}

type historyFile struct {
	Entries []HistoryEntry `json:"entries"`
}

// file 是一个可见域落盘的全部内容。
type file struct {
	Seq        int         `json:"seq"`
	Conditions []Condition `json:"conditions"`
	// 上一次痊愈的时刻与那条状况的名字：冷却与「刚病好」的提示都从这里算。
	LastRecovered time.Time `json:"last_recovered"`
	LastName      string    `json:"last_name,omitempty"`
	// Pending 是已经发生在身体上、却还没确认写进 history.json 的病程记录。它与
	// 状况一起原子落盘：历史写失败时留在这里由读取路径展示、下次写入补记，写成功
	// 后再清掉，因此结算移走的状况也不会丢失发作与痊愈记录。
	Pending []HistoryEntry `json:"pending_history,omitempty"`
}

// Limits 是登记时的硬约束，来自插件配置。
type Limits struct {
	Cooldown      time.Duration
	MaxConditions int
	MaxPeak       int
}

// Snapshot 是一个可见域折算到某一时刻的全貌。
type Snapshot struct {
	Active        []View // 还没走完病程的状况（含苗头），按登记顺序
	LastRecovered time.Time
	LastName      string
}

// Update 是一次修改要改的项；nil 表示不动。
type Update struct {
	Care      *string
	Severity  *string
	Recovered bool
}

// Store 管理一个可见域的身体状况。单个 JSON 文件，每次操作重新读取不做缓存。
type Store struct {
	mu sync.Mutex
	// lang 是进程语言。这个库的错误与回执片段会经工具返回给模型，跟着语言走。
	lang string
	dir  string
	path string
}

// NewStore 建立指向 <dir>/health.json 的库。
func NewStore(lang, dir string) *Store {
	return &Store{lang: lang, dir: dir, path: filepath.Join(dir, "health.json")}
}

// Current 返回折算到 now 的全貌。读取路径只折算不回写：读一次写一次盘没有必要，
// 已走完病程的状况留到下一次写入时再清。
func (s *Store) Current(now time.Time) (Snapshot, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	f, err := s.load()
	if err != nil {
		return Snapshot{}, err
	}
	settle(&f, now)
	snap := Snapshot{LastRecovered: f.LastRecovered, LastName: f.LastName}
	for _, c := range f.Conditions {
		snap.Active = append(snap.Active, c.view(now))
	}
	return snap, nil
}

// Add 登记一条新状况。冷却、同时数量、峰值封顶三条硬约束在这里把关；被拒时
// 错误文本写明规则，否则模型只会换个名字再试一次。返回的 Condition 已按上限收过。
func (s *Store) Add(name, severity string, onset time.Time, days int, care string, now time.Time, lim Limits) (Condition, error) {
	name = strings.Join(strings.Fields(name), " ")
	if name == "" {
		return Condition{}, fmt.Errorf("%s", prompt.T(s.lang, "prompt.health.result.name_empty", "状况名不能为空"))
	}
	if n := len([]rune(name)); n > maxNameRunes {
		return Condition{}, fmt.Errorf(prompt.T(s.lang, "prompt.health.result.name_long",
			"状况名过长（%d 字），最多 %d 字"), n, maxNameRunes)
	}
	peak, ok := peakFor(severity)
	if !ok {
		return Condition{}, fmt.Errorf(prompt.T(s.lang, "prompt.health.result.bad_severity",
			"严重度只能是「%s」「%s」「%s」之一"),
			sevMild.For(s.lang), sevModerate.For(s.lang), sevSevere.For(s.lang))
	}
	// 落盘的是中文规范值：英文界面下模型报的是 "tough it out"，存进去的仍是「硬扛」，
	// 于是换一次语言不会让同一个字段有两种写法，已经存下的记录也不必迁移。
	care, okCare := careKinds.Canonical(care)
	if !okCare {
		return Condition{}, fmt.Errorf(prompt.T(s.lang, "prompt.health.result.bad_care",
			"处理方式只能是「%s」「%s」「%s」之一"), careKinds.For(s.lang, careTough),
			careKinds.For(s.lang, careMeds), careKinds.For(s.lang, careDoctor))
	}
	if days < minDays || days > maxDays {
		return Condition{}, fmt.Errorf(prompt.T(s.lang, "prompt.health.result.bad_days",
			"病程天数要在 %d 到 %d 之间：拖过两周的就不是日常小恙了"), minDays, maxDays)
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	f, err := s.load()
	if err != nil {
		return Condition{}, err
	}
	recs := settle(&f, now)

	if !f.LastRecovered.IsZero() && lim.Cooldown > 0 {
		if since := now.Sub(f.LastRecovered); since >= 0 && since < lim.Cooldown {
			return Condition{}, fmt.Errorf(prompt.T(s.lang, "prompt.health.result.cooldown",
				"上次「%s」%s才好，按规则痊愈后 %d 天内不再添新状况（还差%s）。"+
					"真要演身体不适，把它当作还没完全恢复的余波，不另记一条"),
				f.LastName, agoText(s.lang, since), int(lim.Cooldown.Hours()/24),
				leftText(s.lang, lim.Cooldown-since))
		}
	}
	if lim.MaxConditions > 0 && len(f.Conditions) >= lim.MaxConditions {
		return Condition{}, fmt.Errorf(prompt.T(s.lang, "prompt.health.result.too_many",
			"同时最多记 %d 个状况，现在已有：%s。"+
				"先用 update_condition 把其中一个标记痊愈，或把新的不适并进已有的状况里"),
			lim.MaxConditions, strings.Join(names(f.Conditions), sepFor(s.lang)))
	}
	if i := indexOf(f.Conditions, name); i >= 0 {
		return Condition{}, fmt.Errorf(prompt.T(s.lang, "prompt.health.result.duplicate",
			"已有同名状况「%s」，要改它用 update_condition"), f.Conditions[i].Name)
	}

	if lim.MaxPeak > 0 {
		peak = min(peak, lim.MaxPeak)
	}
	if onset.Before(now) {
		onset = now
	}
	f.Seq++
	c := Condition{
		ID:         fmt.Sprintf("%d", f.Seq),
		HistoryKey: newHistoryKey(),
		Name:       name,
		Peak:       peak,
		Onset:      onset,
		Days:       days,
		Care:       care,
		ProgressAt: onset,
		Cued:       !onset.After(now), // 此刻就发作的不需要开口理由：模型正在这一轮里
		// 此刻就发作算已经发生，当场记历史；预计稍后发作的等到了发作时刻再记。
		OnsetRecorded: !onset.After(now),
	}
	if c.OnsetRecorded {
		recs = append(recs, onsetEntry(c))
	}
	f.Conditions = append(f.Conditions, c)
	f.Pending = trimHistoryEntries(append(f.Pending, recs...), now)
	if err := s.save(f); err != nil {
		return Condition{}, err
	}
	s.flushHistoryLocked(&f, now)
	return c, nil
}

// Apply 修改一条状况。name 为空且只有一条状况时默认指它。
// 返回修改后的状况与一组「改了什么」的说明。严重度同样受峰值封顶：登记时封住、
// 改的时候放开，上限就形同虚设。
func (s *Store) Apply(name string, u Update, now time.Time, lim Limits) (Condition, []string, error) {
	var care string
	if u.Care != nil {
		var ok bool
		if care, ok = careKinds.Canonical(*u.Care); !ok {
			return Condition{}, nil, fmt.Errorf(prompt.T(s.lang, "prompt.health.result.bad_care",
				"处理方式只能是「%s」「%s」「%s」之一"), careKinds.For(s.lang, careTough),
				careKinds.For(s.lang, careMeds), careKinds.For(s.lang, careDoctor))
		}
	}
	var newPeak int
	capped := false
	if u.Severity != nil {
		p, ok := peakFor(*u.Severity)
		if !ok {
			return Condition{}, nil, fmt.Errorf(prompt.T(s.lang, "prompt.health.result.bad_severity",
				"严重度只能是「%s」「%s」「%s」之一"),
				sevMild.For(s.lang), sevModerate.For(s.lang), sevSevere.For(s.lang))
		}
		newPeak = p
		if lim.MaxPeak > 0 && newPeak > lim.MaxPeak {
			newPeak, capped = lim.MaxPeak, true
		}
	}
	if u.Care == nil && u.Severity == nil && !u.Recovered {
		return Condition{}, nil, fmt.Errorf("%s", prompt.T(s.lang, "prompt.health.result.nothing_to_change",
			"没有要改的项：处理方式、严重度、痊愈至少给一项"))
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	f, err := s.load()
	if err != nil {
		return Condition{}, nil, err
	}
	recs := settle(&f, now)

	i, err := pick(s.lang, f.Conditions, name)
	if err != nil {
		return Condition{}, nil, err
	}
	c := f.Conditions[i]
	var changes []string

	if u.Recovered {
		// 还没发作就标记痊愈：这只是取消了还没发生的事，不记痊愈历史，也不进入
		// 病后冷却——那一场从头到尾没有发生。
		pendingCancel := now.Before(c.Onset)
		f.Conditions = append(f.Conditions[:i], f.Conditions[i+1:]...)
		if !pendingCancel {
			f.LastRecovered, f.LastName = now, c.Name
			recs = append(recs, recoveryEntry(c, now))
		}
		f.Pending = trimHistoryEntries(append(f.Pending, recs...), now)
		if err := s.save(f); err != nil {
			return Condition{}, nil, err
		}
		s.flushHistoryLocked(&f, now)
		c.Progress, c.ProgressAt = 1, now
		return c, []string{prompt.T(s.lang, "prompt.health.change.recovered", "已痊愈")}, nil
	}

	// 先把进度折算到此刻，之后的改动都从这里起算。还没发作的不折算：基准仍是发作时刻。
	if now.After(c.ProgressAt) {
		c.Progress, c.ProgressAt = c.progressAt(now), now
	}
	if care != "" && care != c.Care {
		changes = append(changes, prompt.Tf(s.lang, "prompt.health.change.care", "处理方式 %s→%s",
			careKinds.For(s.lang, c.Care), careKinds.For(s.lang, care)))
		c.Care = care
	}
	if u.Severity != nil {
		cur := severityAt(c.Peak, c.Progress)
		switch {
		case now.Before(c.Onset):
			// 还没发作：改的是预计会有多重
			c.Peak = newPeak
		case newPeak >= cur:
			// 加重：从此刻起以新的峰值重新起算好转段
			c.Peak, c.Progress = newPeak, riseEnd
		default:
			// 好转：峰值不变，把进度拨到严重度恰好等于新档的位置
			c.Progress = 1 - float64(newPeak)/float64(c.Peak)*(1-riseEnd)
		}
		changes = append(changes, prompt.Tf(s.lang, "prompt.health.change.severity",
			"严重度改为%s", band(s.lang, newPeak)))
		// 拦截生效时要把规则告诉模型，否则它只会换个说法再报一次
		if capped {
			changes = append(changes, prompt.Tf(s.lang, "prompt.health.change.capped",
				"按上限收成「%s」（原报「%s」），只演绎日常小恙", band(s.lang, newPeak), *u.Severity))
		}
	}
	f.Conditions[i] = c
	f.Pending = trimHistoryEntries(append(f.Pending, recs...), now)
	if err := s.save(f); err != nil {
		return Condition{}, nil, err
	}
	s.flushHistoryLocked(&f, now)
	return c, changes, nil
}

// MarkCued 记下某条状况的发作理由已经投递（或已错过）。
func (s *Store) MarkCued(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	f, err := s.load()
	if err != nil {
		return err
	}
	for i := range f.Conditions {
		if f.Conditions[i].ID == id {
			if f.Conditions[i].Cued {
				return nil
			}
			f.Conditions[i].Cued = true
			return s.save(f)
		}
	}
	return nil
}

// Clear 抹掉本库的全部记录，返回被清掉的状况 id 供调用方撤回开口理由。
// 文件不存在时不算错误。
func (s *Store) Clear() ([]string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	f, err := s.load()
	if err != nil {
		return nil, err
	}
	ids := make([]string, 0, len(f.Conditions))
	for _, c := range f.Conditions {
		ids = append(ids, c.ID)
	}
	if err := os.Remove(s.path); err != nil && !os.IsNotExist(err) {
		return nil, fmt.Errorf(prompt.T(s.lang, "prompt.health.store.clear_failed", "清除身体状况失败: %w"), err)
	}
	// 病程历史也属于「全部身体状况」：清除后「她的一天」里不该还留着之前的病程。
	if err := os.Remove(s.historyPath()); err != nil && !os.IsNotExist(err) {
		// 身体状况文件已经删掉：仍把 ids 交回去，调用方要撤回这些状况的开口理由。
		return ids, fmt.Errorf(prompt.T(s.lang, "prompt.health.store.clear_failed", "清除身体状况失败: %w"), err)
	}
	return ids, nil
}

// onsetEntry 把一条已发作状况的发作记录做成历史条目，严重度与处理方式取发作
// 当下的值，之后改动处理方式也不会改写已经发生的这一条。
func onsetEntry(c Condition) HistoryEntry {
	return HistoryEntry{ConditionID: historyKeyOf(c), At: c.Onset, Kind: historyOnset, Name: c.Name, Peak: c.Peak, Care: c.Care}
}

// recoveryEntry 把一条状况的痊愈记录做成历史条目。
func recoveryEntry(c Condition, at time.Time) HistoryEntry {
	return HistoryEntry{ConditionID: historyKeyOf(c), At: at, Kind: historyRecovered, Name: c.Name, Peak: c.Peak, Care: c.Care}
}

// historyKeyOf 是这次病程在历史里的身份；旧文件没有 HistoryKey 时退回状况 ID。
func historyKeyOf(c Condition) string {
	if c.HistoryKey != "" {
		return c.HistoryKey
	}
	return c.ID
}

// settle 把到点发作的状况记成发生（返回发作记录），把已走完病程的状况折进
// 「上次痊愈」并移出列表（返回痊愈记录）。返回的条目由调用方并入待写队列，与
// 状况一起保存后再写历史。调用方持锁，且只在写入路径上落盘。
func settle(f *file, now time.Time) []HistoryEntry {
	var done []HistoryEntry
	kept := f.Conditions[:0]
	for i := range f.Conditions {
		c := f.Conditions[i]
		if !c.OnsetRecorded && !now.Before(c.Onset) {
			done = append(done, onsetEntry(c))
			c.OnsetRecorded = true
		}
		if c.progressAt(now) >= 1 {
			at := c.recoveryAt()
			if at.After(f.LastRecovered) {
				f.LastRecovered, f.LastName = at, c.Name
			}
			done = append(done, recoveryEntry(c, at))
			continue
		}
		kept = append(kept, c)
	}
	f.Conditions = kept
	return done
}

// pick 按名字找状况；名字为空且只有一条时默认指它。
func pick(lang string, cs []Condition, name string) (int, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		switch len(cs) {
		case 0:
			return -1, fmt.Errorf("%s", prompt.T(lang, "prompt.health.result.none", "当前没有记下的身体状况"))
		case 1:
			return 0, nil
		}
		return -1, fmt.Errorf(prompt.T(lang, "prompt.health.result.ambiguous",
			"有多个状况，要指明改哪个：%s"), strings.Join(names(cs), sepFor(lang)))
	}
	if i := indexOf(cs, name); i >= 0 {
		return i, nil
	}
	if len(cs) == 0 {
		return -1, fmt.Errorf("%s", prompt.T(lang, "prompt.health.result.none", "当前没有记下的身体状况"))
	}
	return -1, fmt.Errorf(prompt.T(lang, "prompt.health.result.no_such",
		"没有叫「%s」的状况，现有：%s"), name, strings.Join(names(cs), sepFor(lang)))
}

func indexOf(cs []Condition, name string) int {
	for i, c := range cs {
		if strings.EqualFold(c.Name, name) {
			return i
		}
	}
	return -1
}

func names(cs []Condition) []string {
	out := make([]string, 0, len(cs))
	for _, c := range cs {
		out = append(out, c.Name)
	}
	return out
}

// sepFor 是候选名之间的分隔。
func sepFor(lang string) string { return prompt.T(lang, "prompt.health.sep", "、") }

// agoText 把「多久以前」说成话。不满一小时的说「刚刚」，其余走全程序共用的时长口径。
func agoText(lang string, d time.Duration) string {
	if d < time.Hour {
		return prompt.T(lang, "prompt.health.ago.just_now", "刚刚")
	}
	return prompt.Tf(lang, "prompt.health.ago.before", "%s前", prompt.Duration(lang, d))
}

// leftText 把「还差多久」说成话。这里向上取整（还差一点也要说成「约 1 天」），
// 与 prompt.Duration 的截断口径相反，故不共用。
func leftText(lang string, d time.Duration) string {
	switch h := d.Hours(); {
	case h < 1:
		return prompt.T(lang, "prompt.health.left.within_hour", "不到一小时")
	case h < 24:
		return prompt.Tf(lang, "prompt.health.left.hours", "约 %d 小时", int(h)+1)
	default:
		return prompt.Tf(lang, "prompt.health.left.days", "约 %d 天", int(h/24)+1)
	}
}

func (s *Store) load() (file, error) {
	raw, err := os.ReadFile(s.path)
	if err != nil {
		if os.IsNotExist(err) {
			return file{}, nil
		}
		return file{}, fmt.Errorf(prompt.T(s.lang, "prompt.health.store.read_failed", "读取身体状况失败: %w"), err)
	}
	var f file
	if err := json.Unmarshal(raw, &f); err != nil {
		return file{}, fmt.Errorf(prompt.T(s.lang, "prompt.health.store.corrupt", "身体状况记录文件损坏: %w"), err)
	}
	for i := range f.Conditions {
		c := &f.Conditions[i]
		c.Peak = min(max(c.Peak, 1), 100) // 手改过的文件不该把量程撑破
		c.Days = min(max(c.Days, minDays), maxDays)
		if !validCare(c.Care) {
			c.Care = careTough
		}
		if c.ProgressAt.IsZero() {
			c.ProgressAt = c.Onset
		}
	}
	return f, nil
}

// save 原子写回，权限 0600：身体状况属于对话内容的一部分。
func (s *Store) save(f file) error {
	raw, err := json.MarshalIndent(f, "", "  ")
	if err != nil {
		return fmt.Errorf(prompt.T(s.lang, "prompt.health.store.save_failed", "保存身体状况失败: %w"), err)
	}
	if err := os.MkdirAll(s.dir, 0o700); err != nil {
		return fmt.Errorf(prompt.T(s.lang, "prompt.health.store.mkdir_failed", "创建身体状况目录失败: %w"), err)
	}
	tmp := s.path + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return fmt.Errorf(prompt.T(s.lang, "prompt.health.store.save_failed", "保存身体状况失败: %w"), err)
	}
	if err := atomicfile.Rename(tmp, s.path); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf(prompt.T(s.lang, "prompt.health.store.save_failed", "保存身体状况失败: %w"), err)
	}
	return nil
}

// ---------- 病程历史 ----------

func (s *Store) historyPath() string { return filepath.Join(s.dir, "history.json") }

func (s *Store) loadHistory() (historyFile, error) {
	var f historyFile
	raw, err := os.ReadFile(s.historyPath())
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

func (s *Store) saveHistory(f historyFile) error {
	raw, err := json.MarshalIndent(f, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(s.dir, 0o700); err != nil {
		return err
	}
	path := s.historyPath()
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

// flushHistoryLocked 把状态文件里待写的病程记录并入历史，成功后再清掉这批记录。
// 调用方需持有 s.mu。历史写失败时待写记录仍留在已保存的状态里，读取路径继续
// 展示，下一次写入或启动时重试；历史按病程身份去重，重试不会产生重复条目。
func (s *Store) flushHistoryLocked(f *file, now time.Time) {
	if len(f.Pending) == 0 {
		return
	}
	hf, err := s.loadHistory()
	if err != nil {
		i18n.Logf(s.lang, "log.health.history_corrupt", "health: 读取健康状况历史失败: %v", err)
		if !errors.Is(err, errHistoryCorrupt) {
			// 文件被短暂占用等 I/O 错误：原文件还在，这次先不写，待写队列留到下次。
			return
		}
		hf = historyFile{}
	}
	for _, e := range f.Pending {
		if historyHas(hf.Entries, e) {
			continue
		}
		hf.Entries = append(hf.Entries, e)
	}
	hf.Entries = trimHistoryEntries(hf.Entries, now)
	if err := s.saveHistory(hf); err != nil {
		i18n.Logf(s.lang, "log.health.history_save_failed", "health: 保存健康状况历史失败: %v", err)
		return
	}
	// 历史已经落盘：从磁盘上的最新状态里只删掉刚写成功的这批待写记录。不能直接
	// 保存手里的 f——配置重载或另一个实例可能已经改过状态（比如标记痊愈），
	// 拿旧快照整份覆盖会把新状态退回去。
	flushed := f.Pending
	cur, err := s.load()
	if err != nil {
		i18n.Logf(s.lang, "log.health.pending_clear_failed", "health: 清理待写病程记录失败: %v", err)
		return
	}
	cur.Pending = trimHistoryEntries(removeHistoryEntries(cur.Pending, flushed), now)
	if err := s.save(cur); err != nil {
		i18n.Logf(s.lang, "log.health.pending_clear_failed", "health: 清理待写病程记录失败: %v", err)
		return
	}
	*f = cur
}

// removeHistoryEntries 从列表里去掉与 drop 中按病程身份匹配的条目。
func removeHistoryEntries(entries, drop []HistoryEntry) []HistoryEntry {
	if len(entries) == 0 || len(drop) == 0 {
		return entries
	}
	kept := make([]HistoryEntry, 0, len(entries))
	for _, e := range entries {
		if !historyHas(drop, e) {
			kept = append(kept, e)
		}
	}
	return kept
}

// FlushPending 在启动或配置重载时补写上次没写成功的病程记录。
// 先把过期待写条目从状态文件里裁掉并落盘：即使历史仍不可写，过期记录也不会
// 一直积在 health.json 里。
func (s *Store) FlushPending(now time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	f, err := s.load()
	if err != nil || len(f.Pending) == 0 {
		return
	}
	trimmed := trimHistoryEntries(f.Pending, now)
	if len(trimmed) != len(f.Pending) {
		f.Pending = trimmed
		if err := s.save(f); err != nil {
			i18n.Logf(s.lang, "log.health.pending_clear_failed", "health: 清理待写病程记录失败: %v", err)
		}
	}
	if len(f.Pending) > 0 {
		s.flushHistoryLocked(&f, now)
	}
}

// historyHas 判断同一条病程记录是否已经出现在列表里：同一个 ConditionID 的
// 同种记录唯一，重试发生在不同时刻也认得出来；旧数据没有 ConditionID 时退回
// 同名且同发生时刻。
func historyHas(entries []HistoryEntry, e HistoryEntry) bool {
	for _, x := range entries {
		if x.Kind != e.Kind {
			continue
		}
		if x.ConditionID != "" && e.ConditionID != "" {
			if x.ConditionID == e.ConditionID {
				return true
			}
			continue
		}
		if x.Name == e.Name && x.At.Equal(e.At) {
			return true
		}
	}
	return false
}

// History 只读地返回本域的病程记录副本。
func (s *Store) History() ([]HistoryEntry, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	f, err := s.loadHistory()
	if err != nil {
		return nil, err
	}
	out := make([]HistoryEntry, len(f.Entries))
	copy(out, f.Entries)
	return out, nil
}

// DayEntries 在同一把锁内取出一份一致的病程快照：已写入历史、状态文件里待写的
// 队列，以及磁盘上还没落盘的发作与自然痊愈。三次分开读取会在写入发生时漏掉事件。
// 读取路径不写盘，返回的条目由调用方按当天过滤。
func (s *Store) DayEntries(now time.Time) (entries []HistoryEntry, historyErr, stateErr error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	hf, err := s.loadHistory()
	if err != nil {
		historyErr = err
	} else {
		entries = append(entries, hf.Entries...)
	}
	f, err := s.load()
	if err != nil {
		stateErr = err
		return entries, historyErr, stateErr
	}
	entries = appendHistoryEntries(entries, f.Pending...)
	for _, c := range f.Conditions {
		if !c.OnsetRecorded && !now.Before(c.Onset) {
			entries = appendHistoryEntries(entries, onsetEntry(c))
		}
		if c.progressAt(now) >= 1 {
			entries = appendHistoryEntries(entries, recoveryEntry(c, c.recoveryAt()))
		}
	}
	return entries, historyErr, stateErr
}

// Completed 只读地给出磁盘上已走完病程、但还没被写入路径折算掉的状况，
// 按预计痊愈时刻变成痊愈记录。
func (s *Store) Completed(now time.Time) ([]HistoryEntry, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	f, err := s.load()
	if err != nil {
		return nil, err
	}
	var out []HistoryEntry
	for _, c := range f.Conditions {
		if c.progressAt(now) >= 1 {
			out = append(out, recoveryEntry(c, c.recoveryAt()))
		}
	}
	return out, nil
}

// retentionCutoffDay 返回按本地自然日算的保留期截止日。查询与清理共用同一口径：
// 边界那天整天的记录都保留，不会出现「重启前看得到、重启后消失」。
func retentionCutoffDay(now time.Time) string {
	return now.AddDate(0, 0, -historyRetentionDays).Format(historyDateLayout)
}

// withinHistoryRetention 判断一条记录是否还在保留期内（按自然日）。
func withinHistoryRetention(e HistoryEntry, cutoffDay string) bool {
	return !e.At.IsZero() && e.At.Format(historyDateLayout) >= cutoffDay
}

// trimHistoryEntries 按保留期与条数上限裁剪病程记录；历史文件与待写队列共用
// 同一口径，避免长期写不进历史时队列在磁盘上无限堆积。
func trimHistoryEntries(entries []HistoryEntry, now time.Time) []HistoryEntry {
	cutoffDay := retentionCutoffDay(now)
	kept := make([]HistoryEntry, 0, len(entries))
	for _, e := range entries {
		if !withinHistoryRetention(e, cutoffDay) {
			continue
		}
		kept = append(kept, e)
	}
	sort.SliceStable(kept, func(i, j int) bool { return kept[i].At.Before(kept[j].At) })
	if len(kept) > maxHistoryEntries {
		kept = kept[len(kept)-maxHistoryEntries:]
	}
	return kept
}

// UnrecordedOnsets 只读地给出已经到点发作、但还没写进历史的状况对应的发作记录。
// 读取路径不写盘：延迟发作刚发生时靠它补上那一条，等写入路径补记后不再重复。
func (s *Store) UnrecordedOnsets(now time.Time) ([]HistoryEntry, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	f, err := s.load()
	if err != nil {
		return nil, err
	}
	var out []HistoryEntry
	for _, c := range f.Conditions {
		if !c.OnsetRecorded && !now.Before(c.Onset) {
			out = append(out, onsetEntry(c))
		}
	}
	return out, nil
}

// PruneHistory 清掉保留期外的病程记录；文件损坏时保留原样并返回错误。
func (s *Store) PruneHistory(now time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	f, err := s.loadHistory()
	if err != nil {
		return err
	}
	kept := trimHistoryEntries(f.Entries, now)
	if len(kept) == len(f.Entries) {
		return nil
	}
	f.Entries = kept
	return s.saveHistory(f)
}
