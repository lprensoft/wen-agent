package album

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"wen/internal/atomicfile"
	"wen/internal/i18n"
	"wen/internal/imbot"
	"wen/internal/llm"
	"wen/internal/plugin"
	"wen/internal/prompt"
)

type collectTool struct{ p *Plugin }

func (*collectTool) Name() string { return "collect_photo" }

func (t *collectTool) Description() string {
	return prompt.T(t.p.settings().lang, "prompt.album.collect.desc", "把当前会话里对方发来的一张照片收进相册，之后可以用 send_photo 发回来。默认收最近一张当前人格可读的图片，也可以按会话图片文件名指定。")
}

func (t *collectTool) Schema() json.RawMessage {
	return json.RawMessage(prompt.T(t.p.settings().lang, "prompt.album.collect.schema", `{"type":"object","properties":{
 "image":{"type":"string","description":"对方发来的图片文件名（如 a1b2c3.jpg），不填则取最近一张可读的"},
 "caption":{"type":"string","maxLength":200,"description":"给这张照片写一句画面或来历说明，最多 200 字"}
 }}`))
}

func extForMediaType(mediaType string) string {
	switch mediaType {
	case "image/png":
		return ".png"
	case "image/gif":
		return ".gif"
	default:
		return ".jpg"
	}
}

// findUserImage 只在当前人格可读的用户消息里找图，找不到时不区分「不存在」与「在别的域里」。
func findUserImage(msgs []sessionMessageView, sc plugin.Scope, want string) (string, bool) {
	want = strings.TrimSpace(want)
	for i := len(msgs) - 1; i >= 0; i-- {
		m := msgs[i]
		if m.role != llm.RoleUser || m.kind != "" || !sc.CanRead(m.tag) || len(m.images) == 0 {
			continue
		}
		if want == "" {
			return m.images[len(m.images)-1], true
		}
		for _, name := range m.images {
			if name == want {
				return name, true
			}
		}
	}
	return "", false
}

type sessionMessageView struct {
	role   string
	kind   string
	tag    string
	images []string
}

func (t *collectTool) Execute(ctx context.Context, raw json.RawMessage) (string, error) {
	var a struct{ Image, Caption string }
	s := t.p.settings()
	if err := json.Unmarshal(raw, &a); err != nil {
		return "", plugin.BadArgs(s.lang, err)
	}
	a.Caption = strings.TrimSpace(a.Caption)
	if utf8.RuneCountInString(a.Caption) > maxCaptionRunes {
		return "", errors.New(prompt.Tf(s.lang, "prompt.album.caption_too_long", "照片说明最多 %d 字。", maxCaptionRunes))
	}
	sc := plugin.ScopeFrom(ctx)
	if !plugin.ValidDomainTag(sc.Write) {
		return "", errors.New(prompt.T(s.lang, "prompt.album.collect.domain", "当前人格标签不可用，未收藏照片。"))
	}
	if s.sessions == nil {
		return "", errors.New(prompt.T(s.lang, "prompt.album.collect.no_dir", "会话目录当前不可用，暂时收不了照片。"))
	}
	sid := plugin.SessionIDFrom(ctx)
	if sid == "" {
		return "", errors.New(prompt.T(s.lang, "prompt.album.collect.no_session", "当前不在对话里，找不到对方发来的照片。"))
	}
	_, stored, err := s.sessions.Get(sid)
	if err != nil {
		i18n.Logf(s.lang, "log.album.collect_read", "读取会话图片列表失败：%v", err)
		return "", errors.New(prompt.T(s.lang, "prompt.album.collect.no_session", "当前不在对话里，找不到对方发来的照片。"))
	}
	views := make([]sessionMessageView, 0, len(stored))
	for _, m := range stored {
		names := make([]string, 0, len(m.Images))
		for _, im := range m.Images {
			if im.Name != "" {
				names = append(names, im.Name)
			}
		}
		views = append(views, sessionMessageView{role: m.Role, kind: m.Kind, tag: m.Tag, images: names})
	}
	name, ok := findUserImage(views, sc, a.Image)
	if !ok {
		return "", errors.New(prompt.T(s.lang, "prompt.album.collect.missing", "在当前能看到的对话里找不到这张图片。不填 image 参数时默认收最近一张。"))
	}
	data, err := s.sessions.ReadImage(sid, name)
	if err != nil {
		return "", errors.New(prompt.T(s.lang, "prompt.album.collect.gone", "这张图片文件已经不在了，没能收进相册。"))
	}
	if len(data) > imbot.MaxImageBytes {
		return "", errors.New(prompt.T(s.lang, "prompt.album.collect.too_big", "这张图片超过 5 MB，放不下相册。"))
	}
	img, err := imbot.ImageFromBytes(data)
	if err != nil {
		return "", errors.New(prompt.T(s.lang, "prompt.album.collect.invalid", "这张图片损坏或格式不支持（只收 PNG、JPG、GIF）。"))
	}
	sum := sha256.Sum256(data)
	fileName := hex.EncodeToString(sum[:8]) + extForMediaType(img.MediaType)
	tag := sc.Write
	dir := plugin.DomainDir(s.collect, tag)
	path := filepath.Join(dir, fileName)
	id := collectedID(tag, fileName)

	// 读写全部走 storeMu 且不跨网络；并发收藏同一内容靠内容哈希文件名自然去重。
	t.p.storeMu.Lock()
	defer t.p.storeMu.Unlock()
	captions, err := load[map[string]string](s.captions)
	if err != nil {
		return "", s.stateError(s.lang, err)
	}
	if _, err := os.Stat(path); err == nil {
		if a.Caption != "" && strings.TrimSpace(captions[id]) == "" {
			if captions == nil {
				captions = make(map[string]string)
			}
			captions[id] = a.Caption
			if err := save(s.captions, captions); err != nil {
				return "", s.stateError(s.lang, err)
			}
		}
		return prompt.Tf(s.lang, "prompt.album.collect.exists", "这张图片已经在相册里了（%s），没有重复存。", fileName), nil
	} else if !os.IsNotExist(err) {
		return "", s.stateError(s.lang, err)
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return "", s.stateError(s.lang, err)
	}
	if err := atomicfile.WriteFile(path, data, 0600); err != nil {
		return "", s.stateError(s.lang, err)
	}
	if a.Caption != "" {
		if captions == nil {
			captions = make(map[string]string)
		}
		captions[id] = a.Caption
		if err := save(s.captions, captions); err != nil {
			return "", s.stateError(s.lang, err)
		}
	}
	return prompt.Tf(s.lang, "prompt.album.collect.ok", "已收进相册（%s）。它在相册清单里标记在 %s 下，之后可以用 send_photo 发出来。", fileName, collectFolder(tag)), nil
}
