package album

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"wen/internal/i18n"
	"wen/internal/imbot"
	"wen/internal/llm"
	"wen/internal/pathsafe"
	"wen/internal/plugin"
)

// 收藏照片的 ID 用 @ 开头的保留前缀，避免与 photos/ 下的相对路径撞名；
// 扫描 photos/ 时跳过顶层同名目录，保证 ID 在两类来源之间唯一。
const collectedPrefix = "@"

type photo struct {
	ID, folder, title, caption string
	dir, rel                   string // 所在目录与该目录内的文件名
	collectTag                 string
	stamp                      fileStamp
	hasCaption                 bool
	collected                  bool
}

type catalog struct {
	photos []photo
	issues []string
}

// 每一级都先解析联接，再检查真实路径。打开文件时再走一次，不能信任扫描时的结果。
func resolve(root, id string) (string, error) {
	real, err := pathsafe.Real(filepath.Join(root, filepath.FromSlash(id)))
	if err != nil {
		return "", err
	}
	if !pathsafe.Within(root, real) {
		return "", os.ErrPermission
	}
	rel, err := filepath.Rel(root, real)
	if err != nil {
		return "", err
	}
	parts := strings.Split(filepath.ToSlash(rel), "/")
	if len(parts) > 2 || strings.HasPrefix(parts[0], ".") || strings.HasPrefix(parts[len(parts)-1], ".") {
		return "", os.ErrPermission
	}
	return rel, nil
}

var errTooBig = errors.New("image exceeds size limit")

type fileStamp struct {
	size     int64
	modified time.Time
}

func stamp(info os.FileInfo) fileStamp { return fileStamp{info.Size(), info.ModTime()} }

func (p *Plugin) knownBad(id string, info os.FileInfo) bool {
	p.scanMu.Lock()
	defer p.scanMu.Unlock()
	old, ok := p.badCache[id]
	if ok && old != stamp(info) {
		delete(p.badCache, id)
		return false
	}
	return ok
}

func (p *Plugin) readPhoto(ctx context.Context, root, id string) (llm.ImagePart, error) {
	return p.readPhotoCache(ctx, root, id, id)
}

func (p *Plugin) readAny(ctx context.Context, s settings, ph photo) (llm.ImagePart, error) {
	root := ph.dir
	if root == "" {
		root = s.root
	}
	rel := ph.rel
	if rel == "" {
		rel = ph.ID
	}
	return p.readPhotoCache(ctx, root, rel, ph.ID)
}

func (p *Plugin) readPhotoCache(ctx context.Context, root, id, cacheKey string) (llm.ImagePart, error) {
	var empty llm.ImagePart
	if err := ctx.Err(); err != nil {
		return empty, err
	}
	rel, err := resolve(root, id)
	if err != nil {
		return empty, err
	}
	f, err := os.OpenInRoot(root, rel)
	if err != nil {
		return empty, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return empty, err
	}
	if !info.Mode().IsRegular() {
		return empty, os.ErrInvalid
	}
	if info.Size() > imbot.MaxImageBytes {
		return empty, errTooBig
	}
	data, err := io.ReadAll(io.LimitReader(f, imbot.MaxImageBytes+1))
	if err != nil {
		return empty, err
	}
	if len(data) > imbot.MaxImageBytes {
		return empty, errTooBig
	}
	if err := ctx.Err(); err != nil {
		return empty, err
	}
	img, err := imbot.ImageFromBytes(data)
	if ctx.Err() != nil {
		return empty, ctx.Err()
	}
	// 只记解码确认的坏图，临时读失败不应让文件一直消失。
	if err != nil {
		p.scanMu.Lock()
		if p.badCache == nil {
			p.badCache = make(map[string]fileStamp)
		}
		p.badCache[cacheKey] = stamp(info)
		p.scanMu.Unlock()
	}
	img.Name = filepath.Base(id)
	return img, err
}

func (s settings) invalidImage() string {
	return i18n.T(s.lang, "plugin.album.invalid", "图片损坏或无法解码")
}

// 同步查询只读文件元数据和已知的解码失败记录。
func (p *Plugin) scan(ctx context.Context, s settings) (catalog, error) {
	var out catalog
	if s.root == "" {
		return out, os.ErrNotExist
	}
	root, err := pathsafe.Real(s.root)
	if err != nil {
		return out, err
	}
	captions, err := load[map[string]string](s.captions)
	if err != nil {
		return out, err
	}
	issue := func(id, reason string) { out.issues = append(out.issues, id+" · "+reason) }
	unreadable := i18n.T(s.lang, "plugin.album.unreadable", "无法读取")
	tooBig := i18n.T(s.lang, "plugin.album.too_big", "超过 5 MB")
	var walk func(string, string) error
	walk = func(dir, folder string) error {
		entries, err := os.ReadDir(dir)
		if err != nil {
			return err
		}
		for _, entry := range entries {
			if err := ctx.Err(); err != nil {
				return err
			}
			name := entry.Name()
			if strings.HasPrefix(name, ".") || (folder == "" && name == collectedPrefix) {
				continue
			}
			id := filepath.ToSlash(filepath.Join(folder, name))
			rel, err := resolve(root, id)
			if err != nil {
				if errors.Is(err, os.ErrPermission) {
					issue(id, i18n.T(s.lang, "plugin.album.outside", "链接指向相册范围之外"))
				} else {
					issue(id, unreadable)
				}
				continue
			}
			path := filepath.Join(root, rel)
			info, err := os.Stat(path)
			if err != nil {
				issue(id, unreadable)
				continue
			}
			if info.IsDir() {
				if folder == "" && walk(path, name) != nil {
					issue(id, unreadable)
				}
				continue
			}
			if !info.Mode().IsRegular() {
				issue(id, i18n.T(s.lang, "plugin.album.irregular", "非常规文件"))
				continue
			}
			ext := filepath.Ext(name)
			switch strings.ToLower(ext) {
			case ".jpg", ".jpeg", ".png", ".gif":
			default:
				issue(id, i18n.T(s.lang, "plugin.album.unsupported", "不支持的格式"))
				continue
			}
			if info.Size() > imbot.MaxImageBytes {
				issue(id, tooBig)
				continue
			}
			if p.knownBad(id, info) {
				issue(id, s.invalidImage())
				continue
			}
			title := strings.TrimSuffix(name, ext)
			caption := strings.TrimSpace(captions[id])
			hasCaption := caption != ""
			if !hasCaption {
				caption = title
			}
			out.photos = append(out.photos, photo{
				ID: id, folder: folder, title: title, caption: caption,
				dir: root, rel: rel, stamp: stamp(info), hasCaption: hasCaption,
			})
		}
		return nil
	}
	if err := walk(root, ""); err != nil {
		return out, err
	}
	if err := ctx.Err(); err != nil {
		return out, err
	}

	return out, nil
}

// 仅供异步检查使用。每次只保留一张图片，解码时不占用缓存锁。
func (p *Plugin) verify(ctx context.Context, s settings) (catalog, error) {
	c, err := p.scan(ctx, s)
	if err != nil {
		return c, err
	}
	root, err := pathsafe.Real(s.root)
	if err != nil {
		return c, err
	}
	good := c.photos[:0]
	for _, ph := range c.photos {
		if err := ctx.Err(); err != nil {
			return c, err
		}
		if _, err := p.readPhoto(ctx, root, ph.ID); err != nil {
			if ctx.Err() != nil {
				return c, ctx.Err()
			}
			reason := s.invalidImage()
			if errors.Is(err, errTooBig) {
				reason = i18n.T(s.lang, "plugin.album.too_big", "超过 5 MB")
			}
			c.issues = append(c.issues, ph.ID+" · "+reason)
			continue
		}
		good = append(good, ph)
	}
	c.photos = good
	return c, ctx.Err()
}

func collectedID(tag, name string) string {
	if tag == "" {
		return collectedPrefix + "/" + name
	}
	return collectedPrefix + tag + "/" + name
}

func collectFolder(tag string) string {
	if tag == "" {
		return collectedPrefix
	}
	return collectedPrefix + tag
}

// collectTagsFor 返回当前可见域能读到的收藏目录标签。ReadDomains 为「读全部」枚举
// 已存在的目录，再经 CanRead 过滤，保证只读标签与消息历史的 CanRead 语义一致。
func collectTagsFor(s settings, sc plugin.Scope) []string {
	var out []string
	for _, tag := range plugin.ReadDomains(s.collect, sc) {
		if plugin.ValidDomainTag(tag) && sc.CanRead(tag) {
			out = append(out, tag)
		}
	}
	return out
}

// scanCollected 只扫各收藏域目录的扁平图片文件，目录不存在视为空。
func (p *Plugin) scanCollected(ctx context.Context, s settings, tags []string) (catalog, error) {
	var out catalog
	if s.collect == "" {
		return out, nil
	}
	captions, err := load[map[string]string](s.captions)
	if err != nil {
		return out, err
	}
	for _, tag := range tags {
		if err := ctx.Err(); err != nil {
			return out, err
		}
		if !plugin.ValidDomainTag(tag) {
			continue
		}
		rawDir := plugin.DomainDir(s.collect, tag)
		if _, err := os.Stat(rawDir); errors.Is(err, os.ErrNotExist) {
			continue
		}
		dir, err := pathsafe.Real(rawDir)
		if err != nil {
			return out, err
		}
		entries, err := os.ReadDir(dir)
		if err != nil {
			return out, err
		}
		for _, entry := range entries {
			if err := ctx.Err(); err != nil {
				return out, err
			}
			name := entry.Name()
			if strings.HasPrefix(name, ".") || entry.IsDir() {
				continue
			}
			switch strings.ToLower(filepath.Ext(name)) {
			case ".jpg", ".jpeg", ".png", ".gif":
			default:
				continue
			}
			rel, err := resolve(dir, name)
			if err != nil {
				continue
			}
			info, err := os.Stat(filepath.Join(dir, rel))
			if err != nil || !info.Mode().IsRegular() {
				continue
			}
			id := collectedID(tag, name)
			if info.Size() > imbot.MaxImageBytes {
				out.issues = append(out.issues, id+" · "+i18n.T(s.lang, "plugin.album.too_big", "超过 5 MB"))
				continue
			}
			if p.knownBad(id, info) {
				out.issues = append(out.issues, id+" · "+s.invalidImage())
				continue
			}
			caption := strings.TrimSpace(captions[id])
			hasCaption := caption != ""
			if !hasCaption {
				caption = i18n.T(s.lang, "plugin.album.collected_caption", "对方发来的照片")
			}
			out.photos = append(out.photos, photo{
				ID: id, folder: collectFolder(tag), title: strings.TrimSuffix(name, filepath.Ext(name)),
				caption: caption, dir: dir, rel: rel, collectTag: tag, stamp: stamp(info),
				hasCaption: hasCaption, collected: true,
			})
		}
	}
	return out, ctx.Err()
}

// photosFor 汇总当前可见域可读的全部照片：共享根目录 + 当前域可读到的收藏目录。
func (p *Plugin) photosFor(ctx context.Context, s settings, sc plugin.Scope) (catalog, error) {
	c, err := p.scan(ctx, s)
	if err != nil {
		return c, err
	}
	cc, err := p.scanCollected(ctx, s, collectTagsFor(s, sc))
	c.photos = append(c.photos, cc.photos...)
	c.issues = append(c.issues, cc.issues...)
	if err != nil {
		return c, err
	}
	return c, ctx.Err()
}

// photosForDomain 给设置页按人格展示：共享收藏与本人格名下的收藏都归本人格可见，
// 不替人格猜测跨人格可读白名单。
func (p *Plugin) photosForDomain(ctx context.Context, s settings, tag string) (catalog, error) {
	c, err := p.scan(ctx, s)
	if err != nil {
		return c, err
	}
	tags := []string{""}
	if tag != "" {
		tags = append(tags, tag)
	}
	cc, err := p.scanCollected(ctx, s, tags)
	c.photos = append(c.photos, cc.photos...)
	c.issues = append(c.issues, cc.issues...)
	return c, err
}

// allPhotoIDs 列出所有域的收藏与根照片，供「她的一天」判断原照片是否还在。
func (p *Plugin) allPhotos(ctx context.Context, s settings) ([]photo, error) {
	c, err := p.photosFor(ctx, s, plugin.Scope{})
	return c.photos, err
}
