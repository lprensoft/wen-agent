package session

import (
	"bufio"
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"

	"wen/internal/atomicfile"
	"wen/internal/llm"
	"wen/internal/privatefs"
)

// Store 以 JSONL 文件形式管理 session：<dir>/<id>.jsonl，
// 第一行为 Meta，其后每行一条 StoredMessage。
type Store struct {
	dir string

	mu    sync.Mutex
	locks map[string]*sync.Mutex // 每 session 一把锁，防并发写
}

func NewStore(dir string) (*Store, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("create session dir: %w", err)
	}
	// 升级前留下的正文与附件可能还是 0644 / 0755。只收紧本插件认识的会话文件与
	// images/files 附件目录：dir 允许指向用户已有的目录，不能把旁边的脚本也改掉。
	hardenSessions(dir)
	return &Store{dir: dir, locks: map[string]*sync.Mutex{}}, nil
}

// sessionIDPattern 是 CreateAt 生成的会话 ID 形状：20060102-150405 + 3 字节十六进制。
// 迁移只认这个形状，避免把用户目录里同名的普通文件当成会话。
var sessionIDPattern = regexp.MustCompile(`^\d{8}-\d{6}-[0-9a-f]{6}$`)

// hardenSessions 收紧一个会话目录里已有的会话正文、附件目录与附件文件。
// 不递归整棵树：dir 可能是用户指定的项目目录。只有当目录里全部是本插件认识的
// 会话文件/目录时，才顺带把根目录收紧到 0700；混有普通项目文件就保持原样。
func hardenSessions(dir string) {
	if runtime.GOOS == "windows" {
		return // Windows 没有 Unix 权限位，os.Chmod 只会把只读属性清掉
	}
	// 末尾分隔符会让 Unix 的 Lstat 跟随最后的符号链接；先清掉再判断根节点。
	// Clean 是字面计算，若路径里有 link/../ 这种组合，清理后的路径可能指向另一
	// 个目录；身份不一致时跳过，避免改动另一套会话。
	orig := dir
	dir = filepath.Clean(dir)
	if dir != orig && !privatefs.SameObject(orig, dir) {
		return
	}
	root, err := os.Lstat(dir)
	if err != nil || root.Mode()&os.ModeSymlink != 0 || !root.IsDir() {
		// 根路径本身是链接时整棵树都不碰：它可能指向共享目录。
		return
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	allManaged := true
	managed := false
	for _, e := range entries {
		name := e.Name()
		if e.Type()&os.ModeSymlink != 0 {
			allManaged = false // 链接指向的可能是别处的文件，不能改它的权限
			continue
		}
		if e.IsDir() {
			if !sessionIDPattern.MatchString(name) {
				allManaged = false
				continue
			}
			managed = true
			base := filepath.Join(dir, name)
			hardenDir(base)
			for _, sub := range []string{"images", "files"} {
				privatefs.Harden(filepath.Join(base, sub))
			}
			continue
		}
		info, err := e.Info()
		if err != nil || !info.Mode().IsRegular() {
			allManaged = false
			continue
		}
		if strings.HasSuffix(name, ".jsonl") {
			if !sessionIDPattern.MatchString(strings.TrimSuffix(name, ".jsonl")) {
				allManaged = false
				continue
			}
			managed = true
			_ = os.Chmod(filepath.Join(dir, name), 0o600)
			continue
		}
		if strings.HasSuffix(name, ".jsonl.tmp") {
			// 原子回写留下的临时文件；只有去掉后缀后仍是会话 ID 才认。
			if !sessionIDPattern.MatchString(strings.TrimSuffix(name, ".jsonl.tmp")) {
				allManaged = false
				continue
			}
			managed = true
			_ = os.Chmod(filepath.Join(dir, name), 0o600)
			continue
		}
		allManaged = false
	}
	if allManaged && managed {
		hardenDir(dir)
	}
}

// hardenDir 只处理真实目录，跳过链接与普通文件。
func hardenDir(path string) {
	info, err := os.Lstat(path)
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return
	}
	if info.Mode().Perm() != 0o700 {
		_ = os.Chmod(path, 0o700)
	}
}

func (s *Store) lock(id string) *sync.Mutex {
	s.mu.Lock()
	defer s.mu.Unlock()
	l, ok := s.locks[id]
	if !ok {
		l = &sync.Mutex{}
		s.locks[id] = l
	}
	return l
}

func (s *Store) path(id string) (string, error) {
	if id == "" || strings.ContainsAny(id, `/\`) || strings.Contains(id, "..") {
		return "", fmt.Errorf("invalid session id %q", id)
	}
	return filepath.Join(s.dir, id+".jsonl"), nil
}

// Create 新建 session，返回其 Meta。ID 为时间戳+随机后缀，天然按时间排序。
func (s *Store) Create() (Meta, error) {
	return s.CreateAt(time.Now())
}

// CreateAt 用给定时刻新建 session。评测用它让会话时间跟随虚拟时间线，
// 而不是系统时间；生产路径走 Create。
func (s *Store) CreateAt(now time.Time) (Meta, error) {
	buf := make([]byte, 3)
	if _, err := rand.Read(buf); err != nil {
		return Meta{}, err
	}
	meta := Meta{
		Type:      "meta",
		ID:        now.Format("20060102-150405") + "-" + hex.EncodeToString(buf),
		CreatedAt: now,
	}
	p, err := s.path(meta.ID)
	if err != nil {
		return Meta{}, err
	}
	line, _ := json.Marshal(meta)
	if err := os.WriteFile(p, append(line, '\n'), 0o600); err != nil {
		return Meta{}, fmt.Errorf("create session: %w", err)
	}
	_ = os.Chmod(p, 0o600)
	return meta, nil
}

// List 返回全部 session 的 Meta，按最近活跃倒序（新的在前）：最近一次真人交互
// 的时间，旧会话没有该字段时回落创建时间；同一时刻再按 id 倒序，使顺序稳定。
// 只认真人交互而不看最后一次写入——心跳在某个会话里自言自语，不该把它顶到最前。
func (s *Store) List() ([]Meta, error) {
	entries, err := os.ReadDir(s.dir)
	if err != nil {
		return nil, err
	}
	metas := make([]Meta, 0, len(entries))
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".jsonl") {
			continue
		}
		m, err := s.readMeta(filepath.Join(s.dir, e.Name()))
		if err != nil {
			continue // 跳过损坏文件，不让单个坏文件拖垮列表
		}
		metas = append(metas, m)
	}
	sort.Slice(metas, func(i, j int) bool {
		ai, aj := metas[i].activeAt(), metas[j].activeAt()
		if !ai.Equal(aj) {
			return ai.After(aj)
		}
		return metas[i].ID > metas[j].ID
	})
	return metas, nil
}

func (s *Store) readMeta(p string) (Meta, error) {
	f, err := os.Open(p)
	if err != nil {
		return Meta{}, err
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	if !sc.Scan() {
		return Meta{}, fmt.Errorf("empty session file %s", p)
	}
	var m Meta
	if err := json.Unmarshal(sc.Bytes(), &m); err != nil || m.Type != "meta" {
		return Meta{}, fmt.Errorf("bad meta line in %s", p)
	}
	return m, nil
}

// Get 返回指定 session 的 Meta 与全部消息。
func (s *Store) Get(id string) (Meta, []StoredMessage, error) {
	p, err := s.path(id)
	if err != nil {
		return Meta{}, nil, err
	}
	l := s.lock(id)
	l.Lock()
	defer l.Unlock()

	f, err := os.Open(p)
	if err != nil {
		return Meta{}, nil, err
	}
	defer f.Close()

	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 16*1024*1024)
	var meta Meta
	var msgs []StoredMessage
	first := true
	for sc.Scan() {
		line := sc.Bytes()
		if len(line) == 0 {
			continue
		}
		if first {
			first = false
			if err := json.Unmarshal(line, &meta); err != nil {
				return Meta{}, nil, fmt.Errorf("bad meta line: %w", err)
			}
			continue
		}
		var m StoredMessage
		if err := json.Unmarshal(line, &m); err != nil {
			continue // 跳过损坏行
		}
		msgs = append(msgs, m)
	}
	return meta, msgs, sc.Err()
}

// Append 追加一条消息。
func (s *Store) Append(id string, msg StoredMessage) error {
	p, err := s.path(id)
	if err != nil {
		return err
	}
	l := s.lock(id)
	l.Lock()
	defer l.Unlock()

	if _, err := os.Stat(p); err != nil {
		return fmt.Errorf("session %s: %w", id, err)
	}
	f, err := os.OpenFile(p, os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	// 正文与附件同级：收紧升级前留下的 0644，别让会话内容比密钥更松。
	_ = os.Chmod(p, 0o600)
	line, err := json.Marshal(msg)
	if err != nil {
		return err
	}
	_, err = f.Write(append(line, '\n'))
	return err
}

// PutImage 把一张聊天图片写进该会话的附件目录，返回可安全放进消息的名字。
// 图片不进 JSONL：会话行保持轻量，读取历史时只按需加载。
func (s *Store) PutImage(id, mediaType string, data []byte) (string, error) {
	if _, err := s.path(id); err != nil {
		return "", err
	}
	ext := imageExt(mediaType)
	if ext == "" {
		return "", fmt.Errorf("unsupported image media type %q", mediaType)
	}
	var buf [8]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return "", err
	}
	name := hex.EncodeToString(buf[:]) + ext
	dir := filepath.Join(s.dir, id, "images")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	if err := os.WriteFile(filepath.Join(dir, name), data, 0o600); err != nil {
		return "", err
	}
	return name, nil
}

// ImagePath 返回会话图片的落盘路径。名字只允许 PutImage 生成的形式，
// 防止 API 里带路径穿越。
func (s *Store) ImagePath(id, name string) (string, error) {
	if _, err := s.path(id); err != nil {
		return "", err
	}
	if name == "" || strings.ContainsAny(name, `/\`) || strings.Contains(name, "..") {
		return "", fmt.Errorf("invalid image name %q", name)
	}
	return filepath.Join(s.dir, id, "images", name), nil
}

// ReadImage 读取会话图片的原始字节。
func (s *Store) ReadImage(id, name string) ([]byte, error) {
	p, err := s.ImagePath(id, name)
	if err != nil {
		return nil, err
	}
	return os.ReadFile(p)
}

// PutFile 把一个普通文件写进该会话的附件目录，返回可安全放进消息的名字。
// 落盘名用随机前缀加原扩展名，避免重名与路径穿越；原始文件名只出现在正文说明里。
func (s *Store) PutFile(id, name string, data []byte) (string, error) {
	if _, err := s.path(id); err != nil {
		return "", err
	}
	var buf [8]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return "", err
	}
	stored := hex.EncodeToString(buf[:]) + safeExt(name)
	dir := filepath.Join(s.dir, id, "files")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	if err := os.WriteFile(filepath.Join(dir, stored), data, 0o600); err != nil {
		return "", err
	}
	return stored, nil
}

// ReadFile 读取会话里一份普通文件的原始字节。
func (s *Store) ReadFile(id, name string) ([]byte, error) {
	p, err := s.FilePath(id, name)
	if err != nil {
		return nil, err
	}
	return os.ReadFile(p)
}

// FilePath 返回会话文件的绝对落盘路径。名字只允许 PutFile 生成的形式。
func (s *Store) FilePath(id, name string) (string, error) {
	if _, err := s.path(id); err != nil {
		return "", err
	}
	if name == "" || strings.ContainsAny(name, `/\`) || strings.Contains(name, "..") {
		return "", fmt.Errorf("invalid file name %q", name)
	}
	return filepath.Abs(filepath.Join(s.dir, id, "files", name))
}

func safeExt(name string) string {
	ext := strings.ToLower(filepath.Ext(name))
	if len(ext) < 2 || len(ext) > 17 {
		return ""
	}
	for _, r := range ext[1:] {
		if (r < 'a' || r > 'z') && (r < '0' || r > '9') {
			return ""
		}
	}
	return ext
}

func imageExt(mediaType string) string {
	switch strings.ToLower(strings.TrimSpace(mediaType)) {
	case "image/png":
		return ".png"
	case "image/jpeg":
		return ".jpg"
	case "image/gif":
		return ".gif"
	case "image/webp":
		return ".webp"
	}
	return ""
}

// SetTitle 更新 meta 行的标题。
func (s *Store) SetTitle(id, title string) error {
	return s.updateMeta(id, func(m *Meta) { m.Title = title })
}

// SetCreatedBy 记下新建该会话的插件名。只在为空时写入：会话一旦有了主人，
// 后续新建路径不会把前台新建的会话改标成后台的。
//
// 它不是 SessionQuery 的一部分：那条接口刻意只读，写元数据由 Manager 包装
// InitContext.NewSession 时调用，插件本身看不到这个方法。
func (s *Store) SetCreatedBy(id, origin string) error {
	return s.updateMeta(id, func(m *Meta) {
		if m.CreatedBy == "" {
			m.CreatedBy = origin
		}
	})
}

// SetPinned 设置或取消会话置顶。只记界面的整理状态，不参与「最近活跃」排序。
func (s *Store) SetPinned(id string, pinned bool) error {
	return s.updateMeta(id, func(m *Meta) {
		if pinned {
			now := time.Now()
			m.PinnedAt = &now
		} else {
			m.PinnedAt = nil
		}
	})
}

// SetArchived 设置或取消会话归档。归档只在侧栏默认隐藏，不删除任何内容。
func (s *Store) SetArchived(id string, archived bool) error {
	return s.updateMeta(id, func(m *Meta) {
		if archived {
			now := time.Now()
			m.ArchivedAt = &now
		} else {
			m.ArchivedAt = nil
		}
	})
}

// DropTrailingUserMessage 删掉会话末尾恰好匹配给定用户输入的那条消息：正文、
// 图片数与文件数都一致，且它是最后一条有效消息。不匹配时什么都不做。读改写
// 在同一把会话锁内完成，避免与并发追加竞争时覆盖别的消息。
func (s *Store) DropTrailingUserMessage(id, text string, imageCount, fileCount int) error {
	p, err := s.path(id)
	if err != nil {
		return err
	}
	l := s.lock(id)
	l.Lock()
	defer l.Unlock()

	raw, err := os.ReadFile(p)
	if err != nil {
		return err
	}
	lines := bytes.Split(raw, []byte("\n"))
	idx := -1
	var last StoredMessage
	for i := len(lines) - 1; i >= 1; i-- {
		line := bytes.TrimSpace(lines[i])
		if len(line) == 0 {
			continue
		}
		var m StoredMessage
		if err := json.Unmarshal(line, &m); err != nil {
			continue // 与 Get 一样跳过损坏行
		}
		idx, last = i, m
		break
	}
	if idx < 0 || last.Role != llm.RoleUser || last.Kind != "" || last.Origin != "" {
		return nil
	}
	if last.Content != text || len(last.Images) != imageCount || len(last.Files) != fileCount {
		return nil
	}
	out := make([][]byte, 0, len(lines)-1)
	out = append(out, lines[:idx]...)
	out = append(out, lines[idx+1:]...)
	data := bytes.Join(out, []byte("\n"))
	if len(data) > 0 && data[len(data)-1] != '\n' {
		data = append(data, '\n')
	}
	tmp := p + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	_ = os.Chmod(tmp, 0o600)
	return atomicfile.Rename(tmp, p)
}

// SetTitleTagged 更新标题并记下它所属的可见域标签。
// 标题取自首条用户消息，不带归属的话它会成为绕过可见域的旁路。
func (s *Store) SetTitleTagged(id, title, tag string) error {
	return s.updateMeta(id, func(m *Meta) {
		m.Title = title
		m.Tag = tag
	})
}

// SetUsage 更新 meta 行记录的最近一次实测 token 用量（nil 表示清除）。
func (s *Store) SetUsage(id string, u *Usage) error {
	return s.updateMeta(id, func(m *Meta) { m.LastUsage = u })
}

// SetLastMessage 更新 meta 行记录的最近一条消息时间（含机器轮次与注记）。
func (s *Store) SetLastMessage(id string, t time.Time) error {
	return s.updateMeta(id, func(m *Meta) { m.LastMessageAt = &t })
}

// SetLastActive 更新 meta 行记录的最近真人交互时间。
func (s *Store) SetLastActive(id string, t time.Time) error {
	return s.updateMeta(id, func(m *Meta) { m.LastActiveAt = &t })
}

// updateMeta 读取并修改 meta 行后原子回写，消息内容不动。
func (s *Store) updateMeta(id string, mutate func(*Meta)) error {
	p, err := s.path(id)
	if err != nil {
		return err
	}
	l := s.lock(id)
	l.Lock()
	defer l.Unlock()

	raw, err := os.ReadFile(p)
	if err != nil {
		return err
	}
	idx := strings.IndexByte(string(raw), '\n')
	if idx < 0 {
		idx = len(raw)
	}
	var meta Meta
	if err := json.Unmarshal(raw[:idx], &meta); err != nil {
		return fmt.Errorf("bad meta line: %w", err)
	}
	mutate(&meta)
	line, _ := json.Marshal(meta)

	tmp := p + ".tmp"
	out := append(line, raw[idx:]...)
	if err := os.WriteFile(tmp, out, 0o600); err != nil {
		return err
	}
	_ = os.Chmod(tmp, 0o600)
	return atomicfile.Rename(tmp, p)
}

// Replace 用给定消息整体替换 session 内容（meta 行保留，原子写入）。
func (s *Store) Replace(id string, msgs []StoredMessage) error {
	p, err := s.path(id)
	if err != nil {
		return err
	}
	l := s.lock(id)
	l.Lock()
	defer l.Unlock()

	meta, err := s.readMeta(p)
	if err != nil {
		return err
	}
	var buf []byte
	line, _ := json.Marshal(meta)
	buf = append(buf, line...)
	buf = append(buf, '\n')
	for _, m := range msgs {
		line, err := json.Marshal(m)
		if err != nil {
			return err
		}
		buf = append(buf, line...)
		buf = append(buf, '\n')
	}
	tmp := p + ".tmp"
	if err := os.WriteFile(tmp, buf, 0o600); err != nil {
		return err
	}
	_ = os.Chmod(tmp, 0o600)
	return atomicfile.Rename(tmp, p)
}

// Delete 删除 session 文件。
func (s *Store) Delete(id string) error {
	p, err := s.path(id)
	if err != nil {
		return err
	}
	l := s.lock(id)
	l.Lock()
	defer l.Unlock()
	if err := os.Remove(p); err != nil {
		return err
	}
	// 会话附件与正文同生命周期；删除会话时一并不能留下孤儿图片。
	_ = os.RemoveAll(filepath.Join(s.dir, id))
	s.mu.Lock()
	delete(s.locks, id)
	s.mu.Unlock()
	return nil
}
