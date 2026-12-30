package server

import (
	"embed"
	"io/fs"
	"net/http"
	"sync"

	"wen/internal/agent"
	"wen/internal/modelcfg"
	"wen/internal/plugin"
	"wen/internal/session"
	"wen/internal/usage"
)

//go:embed webui
var webuiFS embed.FS

// Options 是 Server 的访问控制参数。
type Options struct {
	// Auth 保管访问口令；为 nil 表示不设防（仅用于测试）。
	Auth *AuthStore
	// TrustLoopback 决定回环来源是否免认证。套反向代理时必须关掉：
	// 那种部署下所有请求源都是回环地址。
	TrustLoopback bool
	// Exposed 表示实际监听地址覆盖了本机以外的网卡，供界面提示与清除口令的守卫判断。
	Exposed bool
	// Lang 是进程语言，只用在**没有请求可依附**的地方：模型 provider 建出来之后
	// 要为每个人报错，那份文本不能跟着某一次请求走。界面文案仍按 reqLang 判定。
	Lang string
	// Usage 是运行时那份用量账本；为 nil 表示这次运行没有账本（打开失败、评测没接上），
	// /api/usage 据此返回空报告并标降级，而不是报错——用量是旁路数据。
	Usage *usage.Ledger
	// UsageBudget 是同一个运行时里的预算判定，供 /api/usage 与设置保存共用。
	UsageBudget *usage.Budget
	// UsageSettings 是 usage.json 的路径；界面保存预算设置时写它。
	UsageSettings string
}

type Server struct {
	agent    *agent.Agent
	store    *session.Store
	plugins  *plugin.Manager
	models   *modelcfg.Store
	modelsMu sync.Mutex // 串行化模型持久化、预算刷新、热发布与响应快照
	confirms *confirmBroker
	notices  *noticeHub

	// 用量账本、预算与设置落点。三者可以各自为 nil / 空串：账本打不开时接口返回
	// 降级报告，没有预算时只读不写。
	usage         *usage.Ledger
	usageBudget   *usage.Budget
	usageSettings string
	// usageSettingsMu 串行化「读底稿 → 合并 → 落盘 → 热更新」。保存是读-改-写的整段，
	// 两个窗口（或同一页面连点）同时保存时，后一方若读到前一方写之前的文件，就会把
	// 对方刚设的那一项按缺省值清掉——用户看到两次「保存成功」，上限却只剩一个。
	usageSettingsMu sync.Mutex

	auth          *AuthStore
	tokens        *tokenStore
	gate          *failGate
	trustLoopback bool
	exposed       bool
	lang          string
}

func New(a *agent.Agent, store *session.Store, plugins *plugin.Manager, models *modelcfg.Store, opts Options) *Server {
	auth := opts.Auth
	if auth == nil {
		auth = &AuthStore{} // 无口令 = 不设防
	}
	s := &Server{
		agent: a, store: store, plugins: plugins, models: models,
		confirms: newConfirmBroker(), notices: newNoticeHub(),
		usage: opts.Usage, usageBudget: opts.UsageBudget, usageSettings: opts.UsageSettings,
		auth: auth, tokens: newTokenStore(), gate: newFailGate(),
		trustLoopback: opts.TrustLoopback, exposed: opts.Exposed, lang: opts.Lang,
	}
	// 接上会话注记的实时出口。后台工作产生的注记本来只能进日志——轮次的事件流
	// 在它跑完之前就关了。
	a.SetNoticeSink(s.notices.publish)
	// 轮次结束也推一条：会话列表据此标未读，页面不可见时弹通知。
	a.SetTurnSink(func(sid string, ev plugin.TurnEndEvent) {
		s.notices.publishTurn(sid, ev.EndedAt, ev.Interactive, ev.FinalText)
	})
	return s
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()

	static, _ := fs.Sub(webuiFS, "webui")
	mux.Handle("GET /", http.FileServerFS(static))

	mux.HandleFunc("GET /api/sessions", s.listSessions)
	mux.HandleFunc("POST /api/sessions", s.createSession)
	mux.HandleFunc("POST /api/sessions/cleanup-background", s.cleanupBackground)
	mux.HandleFunc("GET /api/sessions/{id}", s.getSession)
	mux.HandleFunc("PUT /api/sessions/{id}", s.updateSession)
	mux.HandleFunc("GET /api/sessions/{id}/images/{name}", s.sessionImage)
	mux.HandleFunc("GET /api/sessions/{id}/files/{name}", s.sessionFile)
	mux.HandleFunc("DELETE /api/sessions/{id}", s.deleteSession)
	mux.HandleFunc("POST /api/chat", s.chat)
	mux.HandleFunc("POST /api/confirmations/{id}", s.confirmResolve)
	mux.HandleFunc("GET /api/status", s.status)
	mux.HandleFunc("GET /api/state", s.state)
	mux.HandleFunc("GET /api/day", s.day)
	mux.HandleFunc("GET /api/events", s.events)
	mux.HandleFunc("POST /api/sessions/{id}/compact", s.compact)
	mux.HandleFunc("GET /api/plugins", s.listPlugins)
	mux.HandleFunc("PUT /api/plugins/{name}", s.setPlugin)
	mux.HandleFunc("PUT /api/plugins/{name}/config", s.setPluginConfig)
	mux.HandleFunc("POST /api/plugins/{name}/state/edit", s.editPluginState)
	mux.HandleFunc("POST /api/plugins/{name}/actions/{key}", s.startPluginAction)
	mux.HandleFunc("POST /api/plugins/{name}/actions/{key}/file", s.startPluginFileAction)
	mux.HandleFunc("GET /api/plugins/{name}/actions/{key}", s.pluginActionState)
	mux.HandleFunc("GET /api/models", s.listModels)
	mux.HandleFunc("PUT /api/models", s.saveModels)
	mux.HandleFunc("PUT /api/models/current", s.setCurrentModel)
	mux.HandleFunc("POST /api/models/test", s.testModel)
	mux.HandleFunc("GET /api/embedding", s.getEmbedding)
	mux.HandleFunc("PUT /api/embedding", s.saveEmbedding)
	mux.HandleFunc("POST /api/embedding/test", s.testEmbedding)
	mux.HandleFunc("GET /api/speech", s.getSpeech)
	mux.HandleFunc("PUT /api/speech", s.saveSpeech)
	mux.HandleFunc("POST /api/speech/tts/test", s.testSpeechTTS)
	mux.HandleFunc("POST /api/speech/asr/test", s.testSpeechASR)
	// 用量与预算：GET 读报告，PUT 存预算设置（保存后热更新到运行中的那份预算）。
	// 认证与同源保护由最外层的 guard 统一处理，这里不另开旁路。
	mux.HandleFunc("GET /api/usage", s.usageReport)
	mux.HandleFunc("PUT /api/usage/settings", s.saveUsageSettings)

	mux.HandleFunc("GET /api/auth/status", s.authStatus)
	mux.HandleFunc("POST /api/auth/login", s.authLogin)
	mux.HandleFunc("POST /api/auth/logout", s.authLogout)
	mux.HandleFunc("PUT /api/auth/password", s.authSetPassword)

	return s.guard(mux)
}
