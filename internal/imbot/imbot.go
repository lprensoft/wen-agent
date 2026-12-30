// Package imbot 是远程 IM 通道的公共骨架。
//
// 每条通道（QQ、微信、Telegram、飞书、Lark）都要做同一批事：把远端用户映射到一个
// 会话、按用户串行处理消息、认一套 /new /status /compact /help 命令、把危险操作的
// 确认请求发到远端再等回复、把后台轮次的结果推回去。这些与协议无关的部分放这里，
// 各插件只剩自己的协议层（鉴权、收发、错误码、格式降级）。
//
// 抽出来的直接理由是重复：QQ 与微信两个插件的确认代理曾是逐行相同的两份，命令层
// 约六成重合，会话绑定与去重完全一致。再加三条通道就是五份同构代码，改一处忘四处。
package imbot

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	"wen/internal/availability"
	"wen/internal/i18n"
	"wen/internal/llm"
	"wen/internal/plugin"
)

// 默认参数。通道可在 Config 里覆盖。
const (
	DefaultQueueSize   = 8                // 每用户待处理消息队列长度，满了直接回复稍候
	DefaultTurnTimeout = 10 * time.Minute // 单轮对话的上限
)

// Sender 是每条通道自己要实现的部分：把一段文本发给某个用户。
//
// 分段、格式转换（markdown / 纯文本 / 卡片）、失败重试与日志都由实现负责——各平台
// 的长度上限与降级策略不一样，骨架不替它们决定。因此没有返回值：发不出去是通道
// 自己的事，骨架继续往下走。
type Sender interface {
	Send(ctx context.Context, userID, text, replyTo string)
}

// ImageSender 是 Sender 的可选能力：把一张图片发给指定用户。replyTo 是本轮
// 入站消息的回复凭据，通道应尽量挂在它上面做被动回复；为空表示主动发送。
// 返回错误是因为图片发送失败时模型需要知道，不像文本那样可以静默丢弃。
type ImageSender interface {
	SendImage(ctx context.Context, userID, replyTo string, img llm.ImagePart) error
}

// FileSender 是 Sender 的可选能力：把一个普通文件发给指定用户。replyTo 的
// 含义与 ImageSender 相同。返回错误是因为发送失败时模型需要知道。
type FileSender interface {
	SendFile(ctx context.Context, userID, replyTo string, f llm.FilePart) error
}

// VoiceSender 是 Sender 的可选能力：把一条语音消息发给指定用户（原生语音气泡，
// 不是普通文件附件）。replyTo 的含义与 ImageSender 相同。只有 Telegram 实现它。
type VoiceSender interface {
	SendVoice(ctx context.Context, userID, replyTo string, v llm.FilePart) error
}

// Message 是一条已归一化的入站消息。
type Message struct {
	UserID  string // 通道内的用户标识（QQ openid / 微信 xxx@im.wechat / Telegram chat_id / 飞书 open_id）
	DedupID string // 去重键；为空表示不去重
	// ReplyTo 是通道自定义的「回复凭据」，骨架不解释内容，原样交回 Sender：
	// QQ 是 msg_id，微信是 context_token，Telegram 是 message_id，飞书是 message_id。
	ReplyTo string
	Text    string
	// Images 是随消息下载好的图片。通道负责鉴权、大小限制与 MIME 判断，
	// 骨架只把它们交给模型；为空表示没有图片。
	Images []llm.ImagePart
	// Files 是随消息下载好的普通文件。与图片一样由通道负责鉴权与大小限制，
	// 骨架交给会话层落盘并在正文里留下路径说明。
	Files []llm.FilePart
	// Audio 是待转写的语音消息音频，只在内存传给骨架做 ASR；转写后立即清空，
	// 绝不作为普通文件或会话内容落盘，也绝不直接发给模型（故 json:"-"）。
	// 唯一的例外是 busy_hold 忙时扣留：与图片/文件一样由 heldMsg 在 0600 的
	// held.json 里暂存字节，重启放行后再转写。普通音频文件仍走 Files。
	Audio []llm.FilePart `json:"-"`
	// Note 是收到了正文之外的东西时给用户的提示（如「暂不支持该消息类型」）。
	// Text 为空且 Note 非空时，骨架把 Note 回过去就结束，不进队列。
	Note string

	// 被「忙时晚点回」扣过的消息带着这三项：从何时起扣着、那时在忙什么、是不是睡着。
	// 只在骨架内部流转（放行时写、处理那一轮读），通道不必关心。
	heldSince  time.Time
	heldFor    string
	heldAsleep bool
}

// Config 是构造 Core 所需的一切。字段在 New 之后不再变动——改配置走「重建 Core」，
// 因此 Core 内部读它们不需要加锁。
type Config struct {
	PluginName string // 插件名，用于日志前缀
	Sender     Sender
	StateDir   string // 会话绑定落在 <StateDir>/sessions.json
	// Lang 是这条通道对外说话用的语言（命令回执、错误提示、注入模型的引导）。
	// 由插件从 InitContext.Lang 原样带下来；空串按中文处理。
	//
	// 不按入站消息猜：同一个用户可能中英文混着发，而这条通道的回执与它所在服务
	// 的其它出口（Web UI 的状态行、日志）说的应该是同一门语言。
	Lang string

	// CommandDisplay 把骨架里的命令名（/new、/apply 等）换成该通道实际入口的
	// 写法，供帮助与确认提示使用。为 nil 时原样显示；Slack 用它把 /new 显示成
	// /wen new。入站解析仍走骨架的原始命令名。
	CommandDisplay func(string) string

	ConfirmTimeout time.Duration
	TurnTimeout    time.Duration // 0 表示用 DefaultTurnTimeout
	QueueSize      int           // 0 表示用 DefaultQueueSize
	// Ready 在运行时装配完成后关闭（插件已按依赖初始化、Agent 已发布）。通道在它
	// 关闭之前不处理消息、不放行扣留的消息：否则会撞上插件状态尚未恢复、Agent
	// 尚未就绪的启动窗口。为 nil 表示没有这个信号（测试或独立使用）。
	Ready <-chan struct{}

	ShowThinking bool
	ShowTools    bool
	// PushNotices 开启后把会话注记（后台工作留下的说明，如提炼的记录）推给绑定用户。
	PushNotices bool

	// MergeWindow 是入站合并窗口：同一用户在这段时间内连发的普通消息合成一轮，
	// 每来一条重新计时，总等待封顶为窗口的 mergeCapFactor 倍。0 表示关闭，逐条成轮。
	MergeWindow time.Duration
	// HumanPace 开启后，助手的回复拆成几条、带打字间隔陆续发出，并在本通道发起的
	// 轮次里注入「像发消息那样说话」的引导（见 pace.go）。命令回执、错误提示、
	// 确认请求与过程通知不受影响。
	HumanPace bool
	// HoldWhenBusy 开启后，角色忙着、睡着时把入站消息先扣住，过一阵再回（见 hold.go）。
	// WakeAfter 是睡着时攒多久算被吵醒；ReplyWindow 是平台的被动回复窗口，扣留一律
	// 不超过它（QQ 同一条消息 60 分钟内才能被动回复），0 表示不限。
	HoldWhenBusy bool
	WakeAfter    time.Duration
	ReplyWindow  time.Duration
	// sleep 是分条发送之间的等待，留空用真实计时；测试注入以免真等。
	sleep func(ctx context.Context, d time.Duration)

	// Allow 判定用户是否放行。为 nil 表示一律拒绝——白名单为空时拒绝所有人是各通道
	// 一致的既定行为，把它做成默认值可以避免某条通道忘了实现就变成对全网开放。
	Allow func(userID string) bool
	// OnAccepted 在一条消息通过去重与准入之后调用，供通道做自己的记账
	// （微信在这里记住该用户最近的 context_token，后台推送要用）。可为 nil。
	OnAccepted func(msg Message)
	// Typing 在跑一轮对话前后调用，供通道发「正在输入」状态。可为 nil。
	Typing func(ctx context.Context, msg Message, active bool)
	// Preview 在一轮进行中显示「正在写的回复」（Telegram 的草稿预览）。骨架负责节流
	// （至多每秒一次、只送最新的一份），并保证最后一次预览在正式回复之前送完。text 是
	// 当前这次模型响应到目前为止的全文。nil 表示本通道不预览（开关关着或平台不支持）。
	Preview func(ctx context.Context, msg Message, text string)
	// Push 是主动推送：没有「本轮入站消息」可回带凭据时把文本发给某个用户。
	// 返回是否真的交给了平台——微信必须回带该用户最近一次入站消息的
	// context_token，对方从没说过话时就推不出去，调用方要据此知道这段话没送达。
	// 为 nil 表示本通道不接受转投。
	Push func(ctx context.Context, userID, text string) bool
	// Notice 往会话里留一行只给人看的说明（不进模型上下文），用于报告转投失败
	// 这类「事情发生在轮次之外、没有回复渠道」的情况。可为 nil。
	Notice plugin.NoticeFunc
	// TranscribeAudio 把语音消息音频转写成文字。为 nil 或返回
	// plugin.ErrSpeechUnavailable 表示语音转写未启用，骨架走原有降级提示。
	TranscribeAudio func(ctx context.Context, data []byte, filename string) (string, error)

	RunTurn       plugin.RunTurnFunc
	RunTurnImages plugin.RunTurnImagesFunc
	// RunTurnMedia 与 RunTurnImages 相同，并额外携带普通文件。为 nil 时带文件的
	// 消息退化为纯文本。
	RunTurnMedia plugin.RunTurnMediaFunc
	NewSession   plugin.NewSessionFunc
	Compact      plugin.CompactFunc
	Status       plugin.StatusFunc
	Sessions     plugin.SessionQuery
}

// Core 是通道无关的那一半：分发、命令、会话绑定、确认代理、串行 worker。
type Core struct {
	cfg     Config
	binding *Binding
	dedup   *Deduper
	broker  *confirmBroker
	merge   *merger // 入站合并窗口；MergeWindow 为 0 时为 nil
	hold    *holder // 忙时扣住的消息；开关关着也在，好把重启前扣下的放出去

	mu      sync.Mutex
	ctx     context.Context
	cancel  context.CancelFunc
	unsub   func() // 撤销对忙碌公告板的订阅
	workers map[string]chan Message
	wg      sync.WaitGroup
}

// New 构造 Core 并加载已有的会话绑定。
func New(cfg Config) (*Core, error) {
	if cfg.Sender == nil {
		return nil, fmt.Errorf("imbot: 需要 Sender")
	}
	if cfg.StateDir == "" {
		return nil, fmt.Errorf("imbot: 需要持久化目录")
	}
	if cfg.RunTurn == nil || cfg.NewSession == nil {
		return nil, fmt.Errorf("%s", i18n.T(cfg.Lang, "imbot.err.no_run_turn",
			"当前环境不支持插件发起对话轮次"))
	}
	if cfg.Sessions == nil {
		return nil, fmt.Errorf("%s", i18n.T(cfg.Lang, "imbot.err.no_sessions",
			"当前环境不支持会话查询"))
	}
	binding, err := loadBinding(cfg.StateDir)
	if err != nil {
		return nil, fmt.Errorf(i18n.T(cfg.Lang, "imbot.err.load_bindings",
			"加载会话映射失败: %w"), err)
	}
	if cfg.TurnTimeout <= 0 {
		cfg.TurnTimeout = DefaultTurnTimeout
	}
	if cfg.QueueSize <= 0 {
		cfg.QueueSize = DefaultQueueSize
	}
	c := &Core{
		cfg:     cfg,
		binding: binding,
		dedup:   NewDeduper(),
		broker:  newConfirmBroker(),
		hold:    newHolder(cfg.StateDir),
		workers: map[string]chan Message{},
	}
	if cfg.MergeWindow > 0 {
		// 到期冲刷发生在计时器 goroutine 上，没有入站的 ctx 可用，拿 Core 自己的生命周期 ctx
		c.merge = newMerger(cfg.MergeWindow, func(msgs []Message) {
			for _, group := range splitByMediaBudget(msgs) {
				c.enqueue(c.lifeCtx(context.Background()), mergeMessages(group))
			}
		})
	}
	return c, nil
}

// Start 记下生命周期 ctx，并起扣留的放行循环（worker 是惰性启动的）。
// 公告板一有变化（活动提前结束、人被叫醒）就叫醒放行循环重算；回调只投一下，不取锁。
func (c *Core) Start(ctx context.Context) {
	c.mu.Lock()
	c.ctx, c.cancel = context.WithCancel(ctx)
	c.unsub = availability.Subscribe(c.hold.poke)
	c.wg.Add(1)
	go c.holdLoop(c.ctx)
	c.mu.Unlock()
	registerLive(c) // 登记为「活着的通道」，别的通道才能把回复转投过来
}

// Stop 停掉全部 worker 并等它们退出。可重复调用。扣着的消息留在盘上，下次启动接着算。
func (c *Core) Stop() {
	unregisterLive(c)
	c.mu.Lock()
	cancel, unsub := c.cancel, c.unsub
	c.cancel, c.unsub = nil, nil
	c.mu.Unlock()
	if unsub != nil {
		unsub()
	}
	if c.merge != nil {
		c.merge.stop()
	}
	if cancel != nil {
		cancel()
		c.wg.Wait()
	}
}

// Running 报告 Core 是否处于启动状态，供通道在推送前自检。
func (c *Core) Running() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.cancel != nil
}

// waitReady 等到运行时装配完成。语义见 plugin.WaitReady：nil 视为已就绪，
// ctx 结束返回 false 让调用方退出而不是继续消费。
func (c *Core) waitReady(ctx context.Context) bool {
	return plugin.WaitReady(ctx, c.cfg.Ready)
}

// UsersFor 反查绑定到某会话的全部用户：后台轮次落在该会话上时要推给他们。
func (c *Core) UsersFor(sessionID string) []string { return c.binding.UsersFor(sessionID) }

// SessionFor 返回该用户的当前会话，没有（或已被删除）时新建并落映射。
func (c *Core) SessionFor(userID string) (string, error) {
	// 装了分通道路由时，组内共用一个当前会话，本通道的绑定与它不一致就加入它。
	// 不这么做的话，你在另一条通道上打的字会落进那条通道自己的会话，两个人格就此
	// 分家，而回表时的自动接管又会把人从原会话拖走（见 group.go）。
	if sid := groupAnchor(); sid != "" && c.cfg.Sessions.Exists(sid) {
		if c.binding.Get(userID) != sid {
			if err := c.binding.Set(userID, sid); err != nil {
				return "", err
			}
			i18n.Logf(c.cfg.Lang, "log.imbot.joined_anchor", "%s: 用户 %s 加入分通道的当前会话 %s", c.cfg.PluginName, userID, sid)
		}
		return sid, nil
	}
	if sid := c.binding.Get(userID); sid != "" {
		if c.cfg.Sessions.Exists(sid) {
			setGroupAnchor(sid)
			return sid, nil
		}
		// 会话文件已被删除，重建
	}
	sid, err := c.cfg.NewSession()
	if err != nil {
		return "", err
	}
	if err := c.binding.Set(userID, sid); err != nil {
		return "", err
	}
	setGroupAnchor(sid)
	return sid, nil
}

// Handle 是入站消息的分发层：去重 → 准入 → /apply /deny 直投确认代理 → 其余进队列。
//
// /apply 与 /deny 不能进队列：worker 此刻正阻塞在等确认上，排队就是自锁。
func (c *Core) Handle(ctx context.Context, msg Message) {
	if msg.UserID == "" {
		return
	}
	// 启动窗口里先不消费：插件状态（如 agenda 的忙碌恢复）与 Agent 都还没就绪。
	// 这里等一等而不是丢弃——通道的读循环只是晚几毫秒继续，消息本身不会丢。
	if !c.waitReady(ctx) {
		return
	}
	if c.dedup.IsDuplicate(msg.DedupID) {
		return
	}
	if !c.allowed(msg.UserID) {
		i18n.Logf(c.cfg.Lang, "log.imbot.rejected", "%s: 拒绝了白名单之外的用户 %s（如需放行请加入白名单）", c.cfg.PluginName, msg.UserID)
		return
	}
	if c.cfg.OnAccepted != nil {
		c.cfg.OnAccepted(msg)
	}

	text := strings.TrimSpace(msg.Text)
	if text == "" && len(msg.Images) == 0 && len(msg.Files) == 0 && len(msg.Audio) == 0 {
		if msg.Note != "" {
			c.send(ctx, msg, msg.Note)
		}
		return
	}
	// 图片下载失败等附件问题即使带了文字也要告诉用户，否则他会以为图片已经送到。
	if msg.Note != "" {
		c.send(ctx, msg, msg.Note)
	}

	// 命令不参与合并、立即处理；窗口里已经攒着的先作为一轮入队，顺序才与到达一致
	if c.merge != nil && strings.HasPrefix(text, "/") {
		c.merge.flushUser(msg.UserID)
	}

	switch text {
	case "/apply", "/deny":
		approved := text == "/apply"
		ch, ok := c.broker.take(msg.UserID)
		if !ok {
			c.send(ctx, msg, i18n.T(c.cfg.Lang, "imbot.confirm.none", "当前没有等待确认的操作。"))
			return
		}
		// 先回执、再投答复：反过来的话，被解开的那一轮可能抢在回执前面把结果发出去，
		// 用户会先看到执行结果再看到「已允许」
		if approved {
			c.send(ctx, msg, i18n.T(c.cfg.Lang, "imbot.confirm.applied", "✅ 已允许，继续执行。"))
		} else {
			c.send(ctx, msg, i18n.T(c.cfg.Lang, "imbot.confirm.denied", "🚫 已拒绝该操作。"))
		}
		ch <- approved
		return
	}

	if c.merge != nil && !strings.HasPrefix(text, "/") {
		c.merge.add(msg)
		return
	}
	c.enqueue(ctx, msg)
}

func (c *Core) allowed(userID string) bool {
	if c.cfg.Allow == nil {
		return false
	}
	return c.cfg.Allow(userID)
}

func (c *Core) send(ctx context.Context, msg Message, text string) {
	c.cfg.Sender.Send(ctx, msg.UserID, text, msg.ReplyTo)
}

// enqueue 把消息放进该用户的串行队列，worker 不存在时惰性启动。队列满说明上一条
// 还在处理，直接告知稍候而不是无限堆积。角色忙着时普通消息先扣住（见 hold.go），
// 不进队列——扣着的时候自然也不会回「上一条还在处理中」。
func (c *Core) enqueue(ctx context.Context, msg Message) {
	if c.holdOrPass(msg) {
		return
	}
	c.enqueueNow(ctx, msg)
}

// enqueueNow 跳过扣留直接入队：扣留到点放行时用。
func (c *Core) enqueueNow(ctx context.Context, msg Message) {
	_ = c.tryEnqueueNow(ctx, msg, true)
}

// tryEnqueueNow 尝试入队，队列满时返回 false。扣留放行用 notify=false：
// 那一批已经离开 held.json，入不了队时要原样扣回去，而不是让用户重发。
func (c *Core) tryEnqueueNow(ctx context.Context, msg Message, notify bool) bool {
	c.mu.Lock()
	if c.cancel == nil { // 尚未 Start 或已 Stop
		c.mu.Unlock()
		return false
	}
	q, ok := c.workers[msg.UserID]
	if !ok {
		q = make(chan Message, c.cfg.QueueSize)
		c.workers[msg.UserID] = q
		c.wg.Add(1)
		go c.worker(c.ctx, q)
	}
	c.mu.Unlock()

	select {
	case q <- msg:
		return true
	default:
		if notify {
			c.send(ctx, msg, i18n.T(c.cfg.Lang, "imbot.queue_full", "上一条消息还在处理中，请稍候再发。"))
		}
		return false
	}
}

// worker 串行处理单个用户的消息。开着合并窗口时，一次把队里已有的都取出来：
// 上一轮跑着的时候攒下的几条，出队时同样合成一轮（命令仍各自独立）。
func (c *Core) worker(ctx context.Context, q chan Message) {
	defer c.wg.Done()
	for {
		select {
		case <-ctx.Done():
			return
		case msg := <-q:
			// 队列腾出一格，扣留放行可能正等着重试（见 releaseDue 的 requeue）。
			c.hold.poke()
			if c.merge == nil {
				c.process(ctx, msg)
				continue
			}
			batch := []Message{msg}
		drain:
			for {
				select {
				case m := <-q:
					batch = append(batch, m)
				default:
					break drain
				}
			}
			c.processBatch(ctx, batch)
		}
	}
}

// PushNotice 把一条会话注记推给绑定该会话的用户（「推送后台通知」开关，经 Push 通道，
// 推送本身不产生任何会话记录）。只推**插件后台工作**留下的注记（来源非空且不是
// IM 通道），其余一律不推：
//   - 来源为空的（前台轮次里写下的，如失败转译留下的报错原文）：那轮对话发生在
//     别的界面上，把它的旁注推到 IM 只会是一条没头没尾的内部信息——失败转译藏起
//     报错原文正是为了沉浸感，从注记这条边路推出去等于前门挡住后门漏；
//   - 带可见域标签的：它属于某一面人格，而路由只认「会话→通道」不认标签，拿不准
//     归属就不送——宁可少推，不把一面人格的动静泄漏到另一面的窗口里；
//   - IM 通道自己发的（如转投失败的说明）：那是给操作者看的旁注，推给用户只会暴露
//     另一条通道的存在；
//   - 装了分通道路由且本会话不归本通道服务的：注记跟着回复走同一条出口。
//
// 与转投用的 pushTo 不同，这里只推给**已经绑定**该会话的用户，刻意不做「自动把
// 唯一已知用户接入会话」：注记是旁注，不值得为它建立会话绑定。
func (c *Core) PushNotice(ev plugin.NoticeEvent) {
	if !c.cfg.PushNotices || c.cfg.Push == nil {
		return
	}
	if strings.TrimSpace(ev.Text) == "" || ev.Tag != "" || ev.Origin == "" || IsChannel(ev.Origin) {
		return
	}
	if !ServedBy(c.cfg.PluginName, ev.SessionID) {
		return
	}
	users := c.binding.UsersFor(ev.SessionID)
	if len(users) == 0 {
		return
	}
	// 广播发生在注记写入方的路径上，发送工作放 goroutine；用 Core 的生命周期 ctx，
	// 写入方的 ctx 可能在广播返回后立即被取消。
	c.mu.Lock()
	if c.cancel == nil {
		c.mu.Unlock()
		return
	}
	ctx := c.ctx
	c.wg.Add(len(users))
	c.mu.Unlock()
	for _, userID := range users {
		go func(userID string) {
			defer c.wg.Done()
			if !c.cfg.Push(ctx, userID, ev.Text) {
				i18n.Logf(c.cfg.Lang, "log.imbot.notice_undelivered", "%s: 注记推送未送达 %s", c.cfg.PluginName, userID)
			}
		}(userID)
	}
}

// Bind 把用户改绑到指定会话（/new 之外，通道自己也可能需要，如测试与迁移）。
func (c *Core) Bind(userID, sessionID string) error { return c.binding.Set(userID, sessionID) }

// BoundSession 返回该用户当前绑定的会话 ID，未绑定时为空串。
// 与 SessionFor 不同，它不会新建会话，只是查一眼。
func (c *Core) BoundSession(userID string) string { return c.binding.Get(userID) }
