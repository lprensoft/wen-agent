package server

import (
	"bytes"
	"encoding/json"
	"fmt"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"wen/internal/agent"
	"wen/internal/i18n"
	"wen/internal/llm"
	"wen/internal/plugin"
	"wen/internal/session"
	"wen/internal/version"
)

const (
	maxChatImages      = 4
	maxChatImageBytes  = 5 << 20
	maxChatImageTotal  = 10 << 20
	maxChatImagePixels = 25_000_000 // 解码前的尺寸上限，挡住压缩炸弹
	// 文件上限对齐 IM 通道（imbot.MaxFiles / MaxFileBytes / MaxFileTotal），
	// 同一个文件从网页发与从聊天软件发行为一致。
	maxChatFiles       = 4
	maxChatFileBytes   = 20 << 20
	maxChatFileTotal   = 40 << 20
	maxChatRequestSize = 80 << 20 // 图片与文件经 base64 膨胀后的余量
	// maxSessionTitleRunes 是用户手动重命名会话时允许的最大字数。
	maxSessionTitleRunes = 80
)

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}

func (s *Server) listSessions(w http.ResponseWriter, _ *http.Request) {
	metas, err := s.store.List()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, metas)
}

func (s *Server) createSession(w http.ResponseWriter, _ *http.Request) {
	meta, err := s.store.Create()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, meta)
}

func (s *Server) getSession(w http.ResponseWriter, r *http.Request) {
	meta, msgs, err := s.store.Get(r.PathValue("id"))
	if err != nil {
		status := http.StatusInternalServerError
		if os.IsNotExist(err) {
			status = http.StatusNotFound
		}
		writeError(w, status, err.Error())
		return
	}
	if msgs == nil {
		msgs = []session.StoredMessage{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"meta": meta, "messages": msgs})
}

// updateSession 修改会话的界面整理信息：标题、置顶或归档。只改 meta 行，
// 不动消息；未提供（为 null/省略）的字段保持原值。
func (s *Server) updateSession(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var req struct {
		Title    *string `json:"title"`
		Pinned   *bool   `json:"pinned"`
		Archived *bool   `json:"archived"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 16<<10)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, i18n.T(reqLang(r), "server.err.bad_body", "请求体解析失败或超过大小上限"))
		return
	}
	if req.Title == nil && req.Pinned == nil && req.Archived == nil {
		writeError(w, http.StatusBadRequest, i18n.T(reqLang(r), "server.err.bad_request", "请求参数不完整"))
		return
	}
	if _, _, err := s.store.Get(id); err != nil {
		status := http.StatusInternalServerError
		if os.IsNotExist(err) {
			status = http.StatusNotFound
		}
		writeError(w, status, err.Error())
		return
	}
	if req.Title != nil {
		title := strings.TrimSpace(*req.Title)
		if title == "" {
			writeError(w, http.StatusBadRequest, i18n.T(reqLang(r), "server.err.title_empty", "标题不能为空"))
			return
		}
		if utf8.RuneCountInString(title) > maxSessionTitleRunes {
			writeError(w, http.StatusBadRequest, i18n.Tf(reqLang(r), "server.err.title_too_long", "标题不能超过 %d 个字", maxSessionTitleRunes))
			return
		}
		if err := s.store.SetTitle(id, title); err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
	}
	if req.Pinned != nil {
		if err := s.store.SetPinned(id, *req.Pinned); err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
	}
	if req.Archived != nil {
		if err := s.store.SetArchived(id, *req.Archived); err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
	}
	meta, _, err := s.store.Get(id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, meta)
}

func (s *Server) deleteSession(w http.ResponseWriter, r *http.Request) {
	if err := s.store.Delete(r.PathValue("id")); err != nil {
		status := http.StatusInternalServerError
		if os.IsNotExist(err) {
			status = http.StatusNotFound
		}
		writeError(w, status, err.Error())
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// cleanupBackground 删除确认框里列出、且此刻仍满足「由插件创建、从未有真人
// 交互、未归档」的会话。名单由界面提交，但删除前由 Store 在会话锁内重新读取
// meta 复核：确认期间有新消息落进的会话会被跳过，不会按过期名单误删。
func (s *Server) cleanupBackground(w http.ResponseWriter, r *http.Request) {
	var req struct {
		IDs []string `json:"ids"`
	}
	r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, i18n.T(reqLang(r), "server.err.bad_body", "请求体解析失败或超过大小上限"))
		return
	}
	deleted := []string{}
	failed := 0
	seen := make(map[string]bool, len(req.IDs))
	for _, id := range req.IDs {
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		deletedOK := false
		// 与 Agent 共用会话轮次锁：正在跑轮次的会话直接跳过，不能一边追加
		// 真人消息一边把会话删掉。
		ran, err := s.agent.TryWithSessionIdle(id, func() error {
			ok, derr := s.store.DeleteBackground(id)
			if derr != nil {
				return derr
			}
			deletedOK = ok
			return nil
		})
		if err != nil {
			failed++
			continue
		}
		if ran && deletedOK {
			deleted = append(deleted, id)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"deleted": deleted, "failed": failed})
}

// chat 处理一条用户消息，以 SSE 流返回 Agent 事件。
func (s *Server) chat(w http.ResponseWriter, r *http.Request) {
	var req struct {
		SessionID string      `json:"session_id"`
		Message   string      `json:"message"`
		Images    []chatImage `json:"images"`
		Files     []chatFile  `json:"files"`
		// RetryOf 是界面对某个出错轮次点的重试：传回那轮用户消息的时间戳
		// （error 事件里的 retry_of）。服务端在轮次锁内确认末尾仍是同一条
		// 用户消息后复用它与原附件重跑，不删除、不重发、不重复落盘。
		RetryOf string `json:"retry_of"`
		// DebugPrompt 打开时逐次发回实际提交给模型的请求体，供界面调试查看。
		// 默认关闭：整轮的完整上下文可能有数 MB，不看的时候不该付这份代价。
		DebugPrompt bool `json:"debug_prompt"`
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxChatRequestSize)
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, i18n.T(reqLang(r), "server.err.bad_body", "请求体解析失败或超过大小上限"))
		return
	}
	retryOf := strings.TrimSpace(req.RetryOf)
	var images []llm.ImagePart
	var files []llm.FilePart
	if retryOf == "" {
		var errMsg string
		images, errMsg = normalizeChatImages(reqLang(r), req.Images)
		if errMsg != "" {
			writeError(w, http.StatusBadRequest, errMsg)
			return
		}
		files, errMsg = normalizeChatFiles(reqLang(r), req.Files)
		if errMsg != "" {
			writeError(w, http.StatusBadRequest, errMsg)
			return
		}
		if req.SessionID == "" || (req.Message == "" && len(images) == 0 && len(files) == 0) {
			writeError(w, http.StatusBadRequest, i18n.T(reqLang(r), "server.err.empty_message", "消息、图片与文件不能同时为空"))
			return
		}
	} else if req.SessionID == "" {
		writeError(w, http.StatusBadRequest, i18n.T(reqLang(r), "server.err.empty_message", "消息、图片与文件不能同时为空"))
		return
	}
	if _, _, err := s.store.Get(req.SessionID); err != nil {
		writeError(w, http.StatusNotFound, fmt.Sprintf("session not found: %s", req.SessionID))
		return
	}

	emit, emitRaw, ok := startSSE(w)
	if !ok {
		return
	}
	// 工具要请求用户确认时经这条 SSE 流问、经 /api/confirmations/{id} 收答复。
	// 按请求注入而不是放进 InitContext：确认必须回到发起这轮对话的那个界面。
	ctx := plugin.WithConfirmer(r.Context(), s.confirmerFor(emitRaw))
	// 前台界面的轮次有真人在交互：更新会话活跃时间，供后台功能判定「最近活跃会话」
	ctx = plugin.WithInteractive(ctx)
	if req.DebugPrompt {
		ctx = agent.WithPromptTrace(ctx)
	}
	if retryOf != "" {
		s.agent.RunRetry(ctx, req.SessionID, retryOf, emit)
		return
	}
	if len(images) > 0 || len(files) > 0 {
		s.agent.RunWithMedia(ctx, req.SessionID, req.Message, images, files, emit)
		return
	}
	s.agent.Run(ctx, req.SessionID, req.Message, emit)
}

type chatImage struct {
	MediaType string `json:"media_type"`
	Data      []byte `json:"data"`
}

type chatFile struct {
	Name      string `json:"name"`
	MediaType string `json:"media_type"`
	Data      []byte `json:"data"`
}

// normalizeChatFiles 校验并归一化界面传来的普通文件。大小与数量上限对齐 IM
// 通道；文件名去掉路径与危险字符，类型与 IM 同口径：优先用通道给的，其次
// 按扩展名推断，最后嗅探内容。
func normalizeChatFiles(lang string, in []chatFile) ([]llm.FilePart, string) {
	if len(in) > maxChatFiles {
		return nil, i18n.Tf(lang, "server.err.files_too_many", "一次最多发送 %d 个文件", maxChatFiles)
	}
	total := 0
	out := make([]llm.FilePart, 0, len(in))
	for _, f := range in {
		if len(f.Data) == 0 {
			return nil, i18n.T(lang, "server.err.file_empty", "文件内容为空")
		}
		if len(f.Data) > maxChatFileBytes {
			return nil, i18n.Tf(lang, "server.err.file_too_large", "单个文件不能超过 %d MB", maxChatFileBytes>>20)
		}
		total += len(f.Data)
		if total > maxChatFileTotal {
			return nil, i18n.Tf(lang, "server.err.files_total_too_large", "文件总大小不能超过 %d MB", maxChatFileTotal>>20)
		}
		part := llm.FilePart{Name: f.Name, Size: len(f.Data), Data: f.Data}
		part.Name = part.FileName()
		part.MediaType = chatFileMediaType(f.MediaType, part.Name, f.Data)
		out = append(out, part)
	}
	return out, ""
}

func chatFileMediaType(raw, name string, data []byte) string {
	raw = strings.TrimSpace(raw)
	if raw != "" && raw != "application/octet-stream" {
		return raw
	}
	if ext := filepath.Ext(name); ext != "" {
		if mt := mime.TypeByExtension(strings.ToLower(ext)); mt != "" {
			return mt
		}
	}
	return http.DetectContentType(data)
}

// normalizeChatImages 校验并归一化界面传来的图片。MIME 以实际字节为准，
// 不信任浏览器给的 media_type；只接受三家模型都支持的格式。
func normalizeChatImages(lang string, in []chatImage) ([]llm.ImagePart, string) {
	if len(in) > maxChatImages {
		return nil, i18n.Tf(lang, "server.err.images_too_many", "一次最多发送 %d 张图片", maxChatImages)
	}
	total := 0
	out := make([]llm.ImagePart, 0, len(in))
	for _, img := range in {
		if len(img.Data) == 0 {
			return nil, i18n.T(lang, "server.err.image_empty", "图片内容为空")
		}
		if len(img.Data) > maxChatImageBytes {
			return nil, i18n.Tf(lang, "server.err.image_too_large", "单张图片不能超过 %d MB", maxChatImageBytes>>20)
		}
		total += len(img.Data)
		if total > maxChatImageTotal {
			return nil, i18n.Tf(lang, "server.err.images_total_too_large", "图片总大小不能超过 %d MB", maxChatImageTotal>>20)
		}
		// 只看文件头不够：签名字节对、后面全是垃圾的图片能通过 MIME 检查，
		// 但模型会在解码时拒绝，而这张图已经随消息落盘、后续每一轮都会重发。
		// 因此完整解码一次；先读尺寸，避免几 MB 的压缩炸弹把内存打满。
		cfg, format, err := image.DecodeConfig(bytes.NewReader(img.Data))
		if err != nil || cfg.Width <= 0 || cfg.Height <= 0 {
			return nil, i18n.T(lang, "server.err.image_corrupt", "图片无法解码或已损坏")
		}
		if cfg.Width*cfg.Height > maxChatImagePixels {
			return nil, i18n.T(lang, "server.err.image_too_large_pixels", "图片尺寸过大")
		}
		if _, _, err := image.Decode(bytes.NewReader(img.Data)); err != nil {
			return nil, i18n.T(lang, "server.err.image_corrupt", "图片无法解码或已损坏")
		}
		var mediaType string
		switch format {
		case "png":
			mediaType = "image/png"
		case "jpeg":
			mediaType = "image/jpeg"
		case "gif":
			mediaType = "image/gif"
		default:
			return nil, i18n.T(lang, "server.err.image_unsupported", "只支持 PNG、JPEG 与 GIF 图片")
		}
		out = append(out, llm.ImagePart{MediaType: mediaType, Size: len(img.Data), Data: img.Data})
	}
	return out, ""
}

// sessionImage 以原样字节返回会话里的一张聊天图片。
func (s *Server) sessionImage(w http.ResponseWriter, r *http.Request) {
	data, err := s.store.ReadImage(r.PathValue("id"), r.PathValue("name"))
	if err != nil {
		status := http.StatusInternalServerError
		if os.IsNotExist(err) {
			status = http.StatusNotFound
		}
		writeError(w, status, err.Error())
		return
	}
	w.Header().Set("Content-Type", http.DetectContentType(data))
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "private, max-age=3600")
	_, _ = w.Write(data)
}

// sessionFile 默认按附件下载会话里的普通文件，不强制浏览器猜测执行。
// 仅 `.mp3` 带 ?inline=1 时按音频内联返回（供语音气泡播放，支持 Range）。
func (s *Server) sessionFile(w http.ResponseWriter, r *http.Request) {
	// inline 只放行固定出站的 .mp3 音频：其它扩展名（如 .html/.svg）若去掉 attachment
	// 会构成同源脚本执行面，一律回落下面的 attachment 下载分支。
	if r.URL.Query().Get("inline") == "1" && strings.EqualFold(filepath.Ext(r.PathValue("name")), ".mp3") {
		// 内联播放（语音气泡的 <audio src>）：走 ServeContent 支持 HTTP Range 拖动进度，
		// 不强制 attachment。文件名仍只走 FilePath 的白名单校验，拒绝目录穿越。
		p, err := s.store.FilePath(r.PathValue("id"), r.PathValue("name"))
		if err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		f, err := os.Open(p)
		if err != nil {
			status := http.StatusInternalServerError
			if os.IsNotExist(err) {
				status = http.StatusNotFound
			}
			writeError(w, status, err.Error())
			return
		}
		defer f.Close()
		info, err := f.Stat()
		if err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		ctype := mime.TypeByExtension(filepath.Ext(r.PathValue("name")))
		if strings.EqualFold(filepath.Ext(r.PathValue("name")), ".mp3") {
			ctype = "audio/mpeg"
		}
		if ctype == "" {
			ctype = "application/octet-stream"
		}
		w.Header().Set("Content-Type", ctype)
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Cache-Control", "private, max-age=3600")
		http.ServeContent(w, r, info.Name(), info.ModTime(), f)
		return
	}
	data, err := s.store.ReadFile(r.PathValue("id"), r.PathValue("name"))
	if err != nil {
		status := http.StatusInternalServerError
		if os.IsNotExist(err) {
			status = http.StatusNotFound
		}
		writeError(w, status, err.Error())
		return
	}
	ctype := mime.TypeByExtension(filepath.Ext(r.PathValue("name")))
	if ctype == "" {
		ctype = http.DetectContentType(data)
	}
	w.Header().Set("Content-Type", ctype)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Disposition", "attachment")
	w.Header().Set("Cache-Control", "private, max-age=3600")
	_, _ = w.Write(data)
}

// startSSE 设置 SSE 响应头，返回 Agent 事件写入函数与一个原始帧写入函数
// （Agent 与工具执行同在一个 goroutine 上，无需加锁）。
// 原始帧留给不属于 Agent 事件模型的东西，如工具的确认请求。
func startSSE(w http.ResponseWriter) (func(agent.Event), func(string, any), bool) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeError(w, http.StatusInternalServerError, "streaming unsupported")
		return nil, nil, false
	}
	w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	flusher.Flush()

	emitRaw := func(name string, v any) {
		data, err := json.Marshal(v)
		if err != nil {
			return
		}
		fmt.Fprintf(w, "event: %s\ndata: %s\n\n", name, data)
		flusher.Flush()
	}
	emit := func(ev agent.Event) {
		emitRaw(string(ev.Type), ev)
	}
	return emit, emitRaw, true
}

// status 返回 Agent 配置与（可选的）当前会话上下文用量。
func (s *Server) status(w http.ResponseWriter, r *http.Request) {
	st := s.models.StatusSnapshot()
	resp := map[string]any{
		"version":        version.Version,
		"provider":       st.Provider,
		"model":          st.Model,
		"thinking":       st.Thinking,
		"context_length": st.ContextLength,
	}
	if st.HelperModel != "" {
		resp["helper_model"] = st.HelperModel
	}
	if st.BackgroundModel != "" {
		resp["background_model"] = st.BackgroundModel
	}
	// 插件贡献的状态行（如心跳节奏）：无插件可报时不下发该字段，界面据此不占版面
	if lines := s.plugins.StatusLines(reqLang(r)); len(lines) > 0 {
		resp["plugin_lines"] = lines
	}
	// 本月用量预算：没有账本（装了不记账）时不下发该字段
	if b := s.agent.BudgetStatus(time.Now()); b != nil {
		resp["budget"] = b
	}
	if sid := r.URL.Query().Get("session_id"); sid != "" {
		if meta, msgs, err := s.store.Get(sid); err == nil {
			sess := map[string]any{
				"id":            sid,
				"message_count": len(msgs),
				"est_tokens":    agent.EstimateStoredTokens(msgs),
			}
			if meta.LastUsage != nil {
				// 实测值：最近一次请求的完整上下文 + 本次输出
				sess["measured_tokens"] = meta.LastUsage.PromptTokens + meta.LastUsage.CompletionTokens
				// 缓存命中：只在真的命中或写入过时下发，界面据此不占版面
				if meta.LastUsage.CachedTokens > 0 || meta.LastUsage.CacheWriteTokens > 0 {
					sess["cached_tokens"] = meta.LastUsage.CachedTokens
					sess["cache_write_tokens"] = meta.LastUsage.CacheWriteTokens
					sess["prompt_tokens"] = meta.LastUsage.PromptTokens
				}
			}
			resp["session"] = sess
		}
	}
	writeJSON(w, http.StatusOK, resp)
}

// state 返回启用插件贡献的角色状态快照。
//
// 它只经内存下发：不落盘、不进模型上下文、不经 IM 转发。内容里有记忆、
// 心里话这类私人文本，因此显式禁掉缓存，别让浏览器或中间层留着。
func (s *Server) state(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	q := r.URL.Query()
	// plugin / domain / section / row 用来按身份定向取一条记录（「她的一天」跳转定位用）：
	// 整页快照被上限截断时目标可能不在里面，收窄后的查询不受整页截断影响。
	// domain 出现即为限定（空串代表共享域），不出现才是不限域。
	focus := plugin.StateFocus{Plugin: q.Get("plugin"), Section: q.Get("section"), RowID: q.Get("row")}
	if q.Has("domain") {
		d := q.Get("domain")
		focus.Domain = &d
	}
	// pinned 先于定向收窄生效：pinned=1 与定向参数组合时仍只返回置顶块，
	// 且行身份与编辑描述照样裁掉（与不带定向参数的 pinned 查询一致）。
	pinned := q.Get("pinned")
	pinnedOnly := pinned == "1" || pinned == "true"
	if !focus.Empty() {
		writeJSON(w, http.StatusOK, s.plugins.StateFocused(reqLang(r), pinnedOnly, focus))
		return
	}
	writeJSON(w, http.StatusOK, s.plugins.State(reqLang(r), pinnedOnly))
}

// day 返回启用插件贡献的某一天记录（「她的一天」）。
//
// 和 state 一样只经内存下发、显式禁缓存：日记与生活事件里是私人文本。
// date 缺省按服务器本地日期算今天；给了就必须是 YYYY-MM-DD，避免把任意串
// 传给每个插件自己再判一次。
func (s *Server) day(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	today := time.Now().Format("2006-01-02")
	date := r.URL.Query().Get("date")
	if date == "" {
		date = today
	}
	if parsed, err := time.Parse("2006-01-02", date); err != nil || parsed.Format("2006-01-02") != date {
		writeError(w, http.StatusBadRequest, i18n.T(reqLang(r), "server.err.bad_date", "日期格式应为 YYYY-MM-DD"))
		return
	}
	snap := s.plugins.DayTimeline(reqLang(r), date)
	snap.Today = today
	writeJSON(w, http.StatusOK, snap)
}

// reqLang 判定这一次请求要用哪种语言展示插件元数据。
//
// 按请求判定而不是存在服务端：同一个服务可能同时连着一个中文浏览器和一个英文
// 的 wen config，服务端记住「当前语言」就等于让后到的人改掉先到的人的界面。
// 显式的 ?lang= 优先于 Accept-Language——前者是用户在界面上选的，后者只是
// 浏览器的默认偏好，用户选了中文界面却装着英文浏览器是完全正常的组合。
func reqLang(r *http.Request) string {
	if v := r.URL.Query().Get("lang"); v != "" {
		if i18n.Supported(v) {
			return v
		}
	}
	if h := r.Header.Get("Accept-Language"); h != "" {
		if lang := i18n.Match(acceptLanguages(h)...); lang != "" {
			return lang
		}
	}
	return i18n.Default
}

// acceptLanguages 把 Accept-Language 拆成按 q 值排好的语言标识。
// 只做到「按 q 降序」为止，不实现完整的 RFC 4647 匹配——这里要挑的是两三种
// 语言里的一种，把标准实现全了也不会挑得更准。
func acceptLanguages(h string) []string {
	type item struct {
		tag string
		q   float64
	}
	var items []item
	for _, part := range strings.Split(h, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		tag, q := part, 1.0
		if i := strings.Index(part, ";"); i >= 0 {
			tag = strings.TrimSpace(part[:i])
			if v := strings.TrimSpace(part[i+1:]); strings.HasPrefix(v, "q=") {
				if f, err := strconv.ParseFloat(v[2:], 64); err == nil {
					q = f
				}
			}
		}
		items = append(items, item{tag, q})
	}
	sort.SliceStable(items, func(i, j int) bool { return items[i].q > items[j].q })
	out := make([]string, 0, len(items))
	for _, it := range items {
		out = append(out, it.tag)
	}
	return out
}

// listPlugins 返回全部插件状态。
func (s *Server) listPlugins(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, plugin.Localize(reqLang(r), s.plugins.List()))
}

// setPlugin 运行时启用/禁用插件。
func (s *Server) setPlugin(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Enabled bool `json:"enabled"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	if err := s.plugins.SetEnabled(r.PathValue("name"), req.Enabled); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, plugin.Localize(reqLang(r), s.plugins.List()))
}

// setPluginConfig 保存插件配置，保存成功后立即生效。
func (s *Server) setPluginConfig(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Config map[string]any `json:"config"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	if err := s.plugins.SetConfig(r.PathValue("name"), req.Config); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, plugin.Localize(reqLang(r), s.plugins.List()))
}

// startPluginAction 触发插件的一个操作入口（长流程在插件后台进行，本请求立即返回）。
//
// 请求体可选，形如 {"config": {...}, "token": "..."}：config 是配置弹窗里当前填写、尚未
// 保存的值，随 ctx 交给插件（见 plugin.WithActionValues），使「测试」类操作能验证还没保存
// 的配置；token 是按钮展示时插件给的凭据（见 plugin.ActionDef.Token），原样交回，插件据此
// 核对用户点的是哪一个。空 body 合法，解析失败也只当作两样都没带——操作本身不该因为这个
// 失败，需要凭据的插件自己会拒绝。
func (s *Server) startPluginAction(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Config map[string]any `json:"config"`
		Token  string         `json:"token"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)
	ctx := plugin.WithActionValues(r.Context(), req.Config)
	ctx = plugin.WithActionToken(ctx, req.Token)
	if err := s.plugins.StartAction(ctx, r.PathValue("name"), r.PathValue("key")); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "started"})
}

// startPluginFileAction 接收浏览器上传的文件并交给支持文件操作的插件。
// 文件流只在本次请求内有效：插件必须在 StartFileAction 返回前把内容读走或落到临时文件。
func (s *Server) startPluginFileAction(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, plugin.MaxFileActionBodyBytes)
	if err := r.ParseMultipartForm(8 << 20); err != nil {
		writeError(w, http.StatusBadRequest, i18n.T(reqLang(r), "server.err.bad_request", "请求格式错误"))
		return
	}
	if r.MultipartForm != nil {
		defer r.MultipartForm.RemoveAll()
	}
	f, hdr, err := r.FormFile("file")
	if err != nil {
		writeError(w, http.StatusBadRequest, i18n.T(reqLang(r), "server.err.bad_request", "请求格式错误"))
		return
	}
	defer f.Close()
	ctx := r.Context()
	if token := r.FormValue("token"); token != "" {
		ctx = plugin.WithActionToken(ctx, token)
	}
	if err := s.plugins.StartFileAction(ctx, r.PathValue("name"), r.PathValue("key"), f, hdr.Filename); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "started"})
}

// pluginActionState 查询插件操作的进展，供界面轮询。
func (s *Server) pluginActionState(w http.ResponseWriter, r *http.Request) {
	st, err := s.plugins.ActionState(r.PathValue("name"), r.PathValue("key"))
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, st)
}

// editPluginState 把状态页上的一次修正交给插件。
//
// 请求体形如 {"domain":"", "section":"people", "row":"林舟", "op":"edit",
// "values":{"relation":"同事"}}。各字段都来自客户端，插件负责核对自己那一行/那一块
// 是否真的存在；这里只限体量与长度，避免一次请求把页面状态撑爆。语言按请求取，
// 插件返回的错误因此是看得到的语言。
func (s *Server) editPluginState(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Domain    string            `json:"domain"`
		Section   string            `json:"section"`
		Row       string            `json:"row"`
		Op        string            `json:"op"`
		Values    map[string]string `json:"values"`
		Originals map[string]string `json:"originals"`
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, plugin.MaxStateEditBodyBytes))
	if err := dec.Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, i18n.T(reqLang(r), "server.err.bad_request", "请求格式错误"))
		return
	}
	const (
		maxDomain  = 64
		maxSection = 64
		// maxRow 要容得下最长的行身份：记忆标题不截断，只截文件名，长标题可能到几百字节。
		maxRow   = 4096
		maxOp    = 64
		maxValue = 8 << 10
	)
	bad := len(req.Domain) > maxDomain || len(req.Section) > maxSection ||
		len(req.Row) > maxRow || len(req.Op) > maxOp ||
		!plugin.ValidDomainTag(req.Domain) || len(req.Values) > plugin.MaxStateEditValues ||
		len(req.Originals) > plugin.MaxStateEditValues
	if !bad {
		for _, v := range req.Values {
			if len(v) > maxValue {
				bad = true
				break
			}
		}
	}
	if !bad {
		for _, v := range req.Originals {
			if len(v) > maxValue {
				bad = true
				break
			}
		}
	}
	if bad {
		writeError(w, http.StatusBadRequest, i18n.T(reqLang(r), "server.err.bad_request", "请求格式错误"))
		return
	}
	if err := s.plugins.EditState(r.PathValue("name"), plugin.StateEditRequest{
		Lang:      reqLang(r),
		Domain:    req.Domain,
		Section:   req.Section,
		Row:       req.Row,
		Op:        req.Op,
		Values:    req.Values,
		Originals: req.Originals,
	}); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// compact 压缩指定会话，过程以 SSE 流返回。
func (s *Server) compact(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if _, _, err := s.store.Get(id); err != nil {
		writeError(w, http.StatusNotFound, fmt.Sprintf("session not found: %s", id))
		return
	}
	emit, _, ok := startSSE(w)
	if !ok {
		return
	}
	// 手动压缩是用户在界面上点的一次操作：带上交互标记，skip_background 策略
	// 才不会被当成后台工作而拦下——用户在场时该由他说了算。
	s.agent.Compact(plugin.WithInteractive(r.Context()), id, emit)
}
