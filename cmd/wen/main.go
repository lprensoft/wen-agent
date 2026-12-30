// 版本资源与程序图标：改动 internal/version 或 logo 图源后执行 go generate ./cmd/wen
// 重新生成 .syso（生成器说明见 tools/genwinres 与 tools/genicon），go build 会自动
// 链入本目录的 .syso。两条指令有先后依赖——genicon 先出 .ico，genwinres 才编得进去。
//go:generate go run wen/tools/genicon
//go:generate go run wen/tools/genwinres

package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"wen/internal/agentplugin"
	"wen/internal/config"
	"wen/internal/plugin"
	"wen/internal/plugin/builtin/agenda"
	"wen/internal/plugin/builtin/album"
	"wen/internal/plugin/builtin/belongings"
	"wen/internal/plugin/builtin/bodysense"
	"wen/internal/plugin/builtin/bookshelf"
	"wen/internal/plugin/builtin/bundles"
	"wen/internal/plugin/builtin/dingtalkbot"
	"wen/internal/plugin/builtin/discordbot"
	"wen/internal/plugin/builtin/dualpersona"
	"wen/internal/plugin/builtin/execcmd"
	"wen/internal/plugin/builtin/festival"
	"wen/internal/plugin/builtin/growth"
	"wen/internal/plugin/builtin/health"
	"wen/internal/plugin/builtin/heartbeat"
	"wen/internal/plugin/builtin/larkbot"
	"wen/internal/plugin/builtin/lifeevent"
	"wen/internal/plugin/builtin/media"
	"wen/internal/plugin/builtin/memory"
	"wen/internal/plugin/builtin/mood"
	"wen/internal/plugin/builtin/people"
	"wen/internal/plugin/builtin/phone"
	"wen/internal/plugin/builtin/presence"
	"wen/internal/plugin/builtin/qqbot"
	"wen/internal/plugin/builtin/reaction"
	"wen/internal/plugin/builtin/readfile"
	"wen/internal/plugin/builtin/relationship"
	"wen/internal/plugin/builtin/roleplay"
	"wen/internal/plugin/builtin/scene"
	"wen/internal/plugin/builtin/scheduler"
	"wen/internal/plugin/builtin/selfupdate"
	"wen/internal/plugin/builtin/sessionsearch"
	"wen/internal/plugin/builtin/skills"
	"wen/internal/plugin/builtin/slackbot"
	"wen/internal/plugin/builtin/stylewatch"
	"wen/internal/plugin/builtin/telegrambot"
	"wen/internal/plugin/builtin/unspoken"
	"wen/internal/plugin/builtin/voice"
	"wen/internal/plugin/builtin/weather"
	"wen/internal/plugin/builtin/webfetch"
	"wen/internal/plugin/builtin/websearch"
	"wen/internal/plugin/builtin/wechatbot"
	"wen/internal/plugin/builtin/wecombot"
	"wen/internal/runlock"
	"wen/internal/server"
	"wen/internal/updater"
	"wen/internal/version"
)

// runServe 启动服务。这是没有子命令时的默认动作，也是 wen serve 的实现。
func runServe(args []string) {
	fs := flag.NewFlagSet("serve", flag.ExitOnError)
	configPath := fs.String("c", "", tr("cli.flag.config", "配置文件路径（默认 ./config.yaml 或 ~/.wen/config.yaml）"))
	port := fs.Int("p", 0, tr("cli.serve.flag.port", "监听端口（覆盖配置文件）"))
	host := fs.String("host", "", tr("cli.serve.flag.host", "监听地址（覆盖配置文件）"))
	_ = fs.Parse(args)

	path := config.ResolvePath(*configPath)
	cfg, err := config.Load(path)
	if err != nil {
		fatalf("log.serve.config_failed", "加载配置失败: %v", err)
	}
	if *port != 0 {
		cfg.Server.Port = *port
	}
	if *host != "" {
		cfg.Server.Host = *host
	}
	// 语言要在第一行日志之前定下——启动日志本身就是要跟着它走的东西之一
	adoptLang(cfg)

	// 还没有能用的模型时先走首次运行向导（不在终端里就报一句该怎么办）。
	// 向导可能改了端口与语言，所以之后再定一次语言。
	if err := ensureModel(cfg, path, *port != 0); err != nil {
		if errors.Is(err, errOnboardAborted) {
			fmt.Print(tr("cli.onboard.aborted_serve", "已退出向导，服务没有启动。随时再运行 wen 或 wen onboard 重新开始。\n"))
			os.Exit(1)
		}
		log.Fatal(err)
	}
	adoptLang(cfg)

	// 日志落盘：进程内所有 i18n.Logf 都走标准 logger，这里把出口接到终端 + 按天文件。
	// 放在语言定下之后、加载口令与插件之前——启动期最需要留下痕迹的几步都在后面。
	if dir, closeLog, err := openLogFile(cfg); err != nil {
		logf("log.serve.log_file_failed", "无法创建日志文件，日志只输出到终端: %v", err)
	} else {
		defer closeLog()
		logf("log.serve.log_dir", "日志写入 %s（按天轮转，保留 %d 天）", dir, logKeepDays)
	}

	auth, err := server.NewAuthStore(uiLang, cfg.BaseDir)
	if err != nil {
		fatalf("log.serve.auth_failed", "加载访问口令失败: %v", err)
	}
	// 启动守卫：配了对外监听却没设口令时，降级为只监听回环而不是拒绝启动。
	// 实际地址与 doctor 共用 listenAddr，避免一处降级、另一处还按原地址判定。
	addr, exposed, downgraded := listenAddr(cfg, auth.HasPassword())
	if downgraded {
		logf("log.serve.exposed_no_password", "⚠ 配置的监听地址是 %s，但尚未设置访问口令，已降级为只监听 127.0.0.1。", cfg.Server.Host)
		logf("log.serve.exposed_hint1", "  设置口令后重启即可对外提供服务：在本机执行 wen config server，")
		logf("log.serve.exposed_hint2", "  或用 ssh -L %d:127.0.0.1:%d <用户>@<服务器> 建隧道后在设置页的「访问控制」里设置。", cfg.Server.Port, cfg.Server.Port)
		cfg.Server.Host = "127.0.0.1"
	}

	// 先取得监听端口，再取出配置目录的运行权，然后才允许应用待更新包。端口只挡得住
	// 同端口的第二个实例；换了端口的那个仍会共用状态文件，还会在启动时替换这里正在
	// 读取的插件目录。运行权持有到进程退出（重启交棒时显式释放）。
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		fatalf("log.serve.listen_failed", "无法监听 %s：%v\n端口可能被别的程序占用了。换一个端口：wen -p <端口>，或在 config.yaml 里写 server.port。", addr, err)
	}
	inst, lockErr := runlock.Lock(cfg.BaseDir)
	if lockErr != nil {
		_ = ln.Close()
		if errors.Is(lockErr, runlock.ErrBusy) {
			log.Fatal(anotherInstanceRunning(cfg.BaseDir))
		}
		// 没有运行权就既不能应用待更新包（那会改动插件目录），也不能和别的实例共用
		// 状态，所以直接退出，而不是带着半个启动流程继续跑。
		fatalf("log.serve.runlock_unavailable", "无法取得配置目录的运行权（%v），本次没有启动；待更新包也未改动", lockErr)
	}
	// 旧版服务只写 wen.lock、不持这把锁，取锁不会与它冲突：覆盖登记之前按地址确认
	// 一次，别把它的登记改成自己的。
	if prev, state := runlock.ReadState(cfg.BaseDir); state != runlock.StateNone && prev.PID != os.Getpid() && reachable(prev.Addr) {
		inst.Release()
		_ = ln.Close()
		log.Fatal(anotherInstanceRunning(cfg.BaseDir))
	}
	if err := inst.Register(runlock.Info{
		PID: os.Getpid(), Addr: addr, BoundAddr: ln.Addr().String(), Version: version.Version,
		Started: time.Now().Format(time.RFC3339),
	}); err != nil {
		// 登记失败只是让配置工具退回离线模式，运行权仍在手里。
		logf("log.serve.runlock_failed", "提示: 无法登记运行状态（%v），wen config 将只能离线修改配置", err)
	}
	defer inst.Release()

	problems, err := applyPendingForServe(cfg.BaseDir)
	if err != nil {
		_ = ln.Close()
		log.Fatal(err)
	}
	for _, problem := range problems {
		logf("log.serve.bundle_update_warning", "警告: 外源插件包更新：%s", problem)
	}

	// 可执行文件的位置在这里就取好，不等到要重启时再问。
	// Linux 上 /proc/self/exe 在文件被替换之后会变成「……(deleted)」，而自更新做的
	// 正是替换这个文件——启动时取到的才是那个还能拿去 exec 的路径。
	exePath, exeErr := updater.ExePath(uiLang)
	if exeErr != nil {
		logf("log.serve.no_exe_path", "提示: 无法定位当前程序（%v），自更新与重启将不可用", exeErr)
	}

	// restartCh 传「换好新版了，可以重启」。缓冲 1 且非阻塞投递：重启只需要发生一次。
	restartCh := make(chan string, 1)
	var requestRestart func(reason string) error
	if exeErr == nil {
		requestRestart = func(reason string) error {
			select {
			case restartCh <- reason:
			default: // 已经有一次在排队了，这一次直接算数
			}
			return nil
		}
	}

	rt, err := buildRuntime(cfg, runtimeOverrides{Restart: requestRestart})
	if err != nil {
		log.Fatal(err)
	}
	ag, store, plugins, models, cur := rt.agent, rt.store, rt.plugins, rt.models, rt.current

	srv := server.New(ag, store, plugins, models, server.Options{
		Auth:          auth,
		TrustLoopback: cfg.Server.TrustLoopbackOrDefault(),
		Exposed:       exposed,
		Lang:          uiLang,
		// 用量账本与预算都复用 runtime 那份：另开一个账本会让 /api/usage 与预算
		// 各算一套，且两处各自的写锁互不相识。
		Usage:         rt.ledger,
		UsageBudget:   rt.budget,
		UsageSettings: rt.usageSettings,
	})

	if _, err := os.Stat(path); err == nil {
		logf("log.serve.config_file", "配置文件: %s", path)
	} else {
		logf("log.serve.no_config_file", "配置文件: 无（全部使用默认值），配置目录 %s", cfg.BaseDir)
	}
	logf("log.serve.language", "语言: %s", langSummary(cfg))
	logf("log.serve.model", "模型: %s/%s  会话目录: %s", cur.ProviderName, cur.ModelID, cfg.SessionDir())
	// 插件说明按语言取一次再打：日志与设置页看到的该是同一句话
	for _, st := range plugin.Localize(uiLang, plugins.List()) {
		state := tr("log.serve.plugin.off", "禁用")
		if st.Enabled {
			state = tr("log.serve.plugin.on", "启用")
		}
		logf("log.serve.plugin", "插件: %-12s [%s] %s", st.Name, state, st.Description)
	}
	logf("log.serve.access", "访问控制: %s", authSummary(auth, exposed, cfg.Server.TrustLoopbackOrDefault()))

	logf("log.serve.started", "Wen Agent %s 已启动: http://%s", version.Version, addr)

	httpServer := &http.Server{
		Addr:              addr,
		Handler:           srv.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
	}

	// 优雅退出：收到中断信号后先关 HTTP，再停掉插件的后台活动（定时器、长连接）
	rootCtx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	go func() {
		if err := httpServer.Serve(ln); err != nil && err != http.ErrServerClosed {
			log.Fatal(err)
		}
	}()
	var restartReason string
	select {
	case <-rootCtx.Done():
		logf("log.serve.shutdown_signal", "收到退出信号，正在关闭…")
	case restartReason = <-restartCh:
		logf("log.serve.restarting", "%s：正在关闭当前实例…", restartReason)
	}
	// 先停插件、再关 HTTP：反过来的话，插件的后台轮次要等 HTTP 那边最多 5 秒的
	// 等待走完才被取消，于是「收到退出信号」之后还会有工具调用继续落盘——实际见过。
	// 这个顺序下正在处理的 HTTP 请求仍有 5 秒收尾时间，只是它们依赖的插件已经停了，
	// 而那正是退出时想要的：不再开始新的后台工作。
	plugins.StopAll()
	shutCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = httpServer.Shutdown(shutCtx)

	if restartReason != "" {
		// 交棒之前必须先松开这两样：端口（Windows 上新进程要重新 bind 它）与
		// 配置目录的运行权（新进程起来第一件事就是重新取得它）。顺序是硬的——
		// Shutdown 已经关掉监听，这里放开运行权，然后才轮到新进程。
		inst.Release()
		relaunch(exePath)
	}
}

// anotherInstanceRunning 说明另一个实例正占着这个配置目录。登记文件里有地址时
// 把它带上，用户才知道该去关哪一个。
func anotherInstanceRunning(baseDir string) error {
	if prev, state := runlock.ReadState(baseDir); state != runlock.StateNone && prev.Addr != "" {
		return fmt.Errorf(tr("log.serve.another_instance_fatal", "同一配置目录下已有实例在 %s 运行，本次没有启动；待更新包也未改动"), prev.Addr)
	}
	return fmt.Errorf("%s", tr("log.serve.another_instance_unknown", "同一配置目录的运行权已被占用（可能是正在运行的实例，或一个还开着的 wen config），本次没有启动；待更新包也未改动"))
}

// applyPendingForServe 只允许持有运行权的一方应用外源更新。调用方必须先取得该配置
// 目录的运行权（runlock.Lock）；这里再按登记地址复核一次，把「另一实例仍在运行」
// 挡在目录切换之前。
func applyPendingForServe(baseDir string) ([]string, error) {
	// 登记文件此刻可能就是我们自己刚写下的：那时监听已经 bind、但 HTTP 还没有开始
	// 服务，探活只会白等一个超时。只把「另有其人的登记」当证据。
	if prev, state := runlock.ReadState(baseDir); state != runlock.StateNone && prev.PID != os.Getpid() && reachable(prev.Addr) {
		return nil, fmt.Errorf(tr("log.serve.another_instance_fatal", "同一配置目录下已有实例在 %s 运行，本次没有启动；待更新包也未改动"), prev.Addr)
	}
	return agentplugin.NewStore(uiLang, baseDir).ApplyPending(), nil
}

// relaunch 用（已经被换成新版的）可执行文件接替当前进程。
//
// 两个平台的做法不同（见 updater.Relaunch）：Linux 与 macOS 上 execve 原地换掉进程
// 映像，PID 不变；Windows 没有这一层，只能起新进程再让自己退出。失败不是致命的——
// 程序文件已经是新版，人工启动一次就行，所以这里只报告，让日志说清现状。
func relaunch(exePath string) {
	if exePath == "" {
		logf("log.serve.relaunch_no_path", "无法定位当前程序，未能自动重启。程序文件已是新版，手工启动即可。")
		return
	}
	logf("log.serve.relaunching", "正在用新版程序重启：%s", exePath)
	if err := updater.Relaunch(uiLang, exePath, os.Args[1:]); err != nil {
		logf("log.serve.relaunch_failed", "自动重启失败: %v。程序文件已是新版，手工启动即可。", err)
		return
	}
	if updater.RelaunchExits {
		logf("log.serve.relaunched", "新版程序已启动，本进程退出。")
	}
}

// authSummary 把访问控制的实际状态写成一行，供启动日志使用。
// 「配了什么」和「实际生效什么」可能不一致（降级、反代关掉回环免认证），
// 所以这里说的是生效结果。
func authSummary(auth *server.AuthStore, exposed, trustLoopback bool) string {
	switch {
	case !auth.HasPassword():
		return tr("log.serve.auth.none", "未设置口令，仅本机可访问")
	case !trustLoopback:
		return tr("log.serve.auth.all", "已设置口令，所有来源（含本机）都需登录")
	case exposed:
		return tr("log.serve.auth.exposed", "已设置口令，本机免登录、其它来源需登录")
	default:
		return tr("log.serve.auth.local", "已设置口令，但当前只监听本机，不会被外部访问")
	}
}

// defaultOffPlugins 是默认不启用的插件。四类理由，各自成立：
//
//  1. 不配置就没法工作：不填触发词、城市、凭据，插件就是个空壳，默认打开只会让人
//     以为功能坏了。
//  2. 权限过大：read_file 能读任意文件、exec_command 能执行任意命令。这两样是
//     「拿它当干活的 Agent」时才要的东西，不该是开箱默认——尤其它们能绕过可见域
//     直接读到会话文件与记忆目录（dual_persona 正是为此把它们声明为冲突）。
//     要用就去设置页打开，那是个看得见的选择。
//  3. 空目录：skills 的技能目录、bookshelf 的书架与 album 的相册是空的，开着只多几个用不上的工具。
//  4. 出站：web_search 会把从对话里推出来的查询发给第三方。web_fetch 发出去的只是
//     明摆着的地址，搜索发出去的是你们刚说的话里改写出来的词——这一步得让人自己点。
//
// 其余插件用声明的默认参数就能直接工作，因此默认启用——**包括整个角色演绎组**。
// 它们从前全在这张表里，理由是「依赖默认关闭的 roleplay」，而 roleplay 关着的理由
// 是「没有角色设定就不成其为角色扮演」。那条理由成立，但结论下反了：该做的是给一个
// 默认角色设定（见 roleplay 的 defaultPersona），不是把这一组功能整个关掉。
//
// heartbeat 与 agenda 会在无人值守时消耗模型额度，这一点写在文档里而不是靠默认
// 关闭来表达：它们是这个项目的招牌功能（角色会主动开口、有自己的一天），关着的话
// 开箱就演示不出来。要停就去设置页关掉，或把心跳间隔调长。
var defaultOffPlugins = map[string]bool{
	"read_file":    true, // 能读任意文件
	"exec_command": true, // 能执行任意命令

	"dual_persona": true, // 不填触发词就永远切不过去
	"weather":      true, // 不填城市就查不了天气，且开箱即联网
	"web_search":   true, // 会把从对话里推出来的查询发给第三方，开不开得让人自己决定
	"phone":        true, // 不填订阅源就没得刷，且开箱即联网
	"skills":       true, // 技能目录是空的，开着只会多两个用不上的工具
	"bookshelf":    true, // 书架是空的，不放书就没有可读的
	"album":        true, // 相册初始为空，放入照片后再开启
	"voice":        true, // 不配 TTS 服务没法工作，且会把口播文字发给第三方服务

	"qq_bot":       true, // 不填 AppID/AppSecret 没法工作
	"wechat_bot":   true, // 不扫码绑定没法工作
	"feishu_bot":   true, // 不填 App ID/Secret 没法工作
	"lark_bot":     true, // 同上
	"telegram_bot": true, // 不填 Bot Token 没法工作
	"discord_bot":  true, // 不填 Bot Token 没法工作
	"wecom_bot":    true, // 不填 BotID/Secret 没法工作
	"dingtalk_bot": true, // 不填 Client ID/Secret/RobotCode 没法工作
	"slack_bot":    true, // 不填 App-Level Token/Bot Token 没法工作
}

// buildPlugins 注册全部内置系统插件，注册顺序即提示词拼接顺序。
//
// 开关与配置的唯一来源是 <配置目录>/plugins.state.json（由设置页维护）；这里给出的只是
// 首次安装、状态文件还不存在时的初值。
// ictx 中的模型与会话能力在 Agent 建好之前就要传进来，全部是闭包延迟取值。
func buildPlugins(cfg *config.Config, ictx plugin.InitContext, restart selfupdate.RestartFunc, opts ...plugin.Option) *plugin.Manager {
	m := plugin.NewManager(ictx, filepath.Join(cfg.BaseDir, "plugins.state.json"), opts...)
	bundleStore := agentplugin.NewStore(ictx.Lang, cfg.BaseDir)
	builtins := builtinPlugins(ictx.Lang, cfg, restart, bundleStore)
	for _, p := range builtins {
		// Config 留空：插件自己声明的默认值就是初值，不需要在这里重复一遍
		init := plugin.PluginConfig{Enabled: !defaultOffPlugins[p.Name()]}
		if err := m.Register(p, init); err != nil {
			logf("log.serve.register_failed", "警告: 注册插件 %q 失败: %v", p.Name(), err)
		}
	}
	registerBundles(m, ictx.Lang, bundleStore)
	// 依赖校验必须等全部注册完：register 是逐个进行的，依赖方可能先于被依赖方注册
	m.Resolve()
	return m
}

// registerBundles 把已安装的外源插件包（Agent Plugins 1.0）注册进来，一个包一张卡片。
//
// 排在全部内置插件之后：它们不注入任何提示词，注册顺序对它们只剩展示含义。默认启用
// ——装一个包是用户特意做的动作，装完还要再去开一次开关是多余的一步；不想要就卸掉，
// 或在设置页上关掉（关掉的状态记在 plugins.state.json 里，与内置插件同一套）。
//
// 读不出来的包只记一行日志，不拦启动：一个坏掉的插件包不该让整个服务起不来。
func registerBundles(m *plugin.Manager, lang string, store *agentplugin.Store) {
	bundles, problems := store.List()
	for _, p := range problems {
		logf("log.serve.bundle_warning", "警告: 插件包 %s", p)
	}
	for _, b := range bundles {
		p := agentplugin.NewPlugin(lang, b, store)
		if err := m.RegisterExternal(p, plugin.PluginConfig{Enabled: true}); err != nil {
			logf("log.serve.bundle_register_failed", "警告: 注册插件包 %q 失败: %v", b.Manifest.Name, err)
			continue
		}
		// 包自己的提醒（未知字段之类）不在这里打：buildPlugins 也被 wen config 与
		// wen plugins 调用，日志会糊在 TUI 上。它们由 wen plugins list / info 展示。
	}
}

// builtinPlugins 造出全部内置插件，顺序即注册顺序。
//
// 与 buildPlugins 分开，是为了让检查工具能拿到插件实例本身而不只是注册后的状态：
// 操作（Actions）只在插件启用且初始化之后才经 Manager 暴露出来，而漏译的检查不该
// 要求把消息通道、心跳与定时任务真的跑起来。
func builtinPlugins(lang string, cfg *config.Config, restart selfupdate.RestartFunc, bundleStores ...*agentplugin.Store) []plugin.Plugin {
	// agenda 排「和谁」时只认人物库里的名字：people 的只读查询经构造函数交给它，
	// 这是插件之间直接的 Go 依赖，不走核心机制（见 people.Lookup 的说明）
	pp := people.New()
	return []plugin.Plugin{
		readfile.New(), execcmd.New(), webfetch.New(), websearch.New(), media.New(),
		// roleplay 必须在 dualpersona 之前：表人格设定要排在里人格设定前面，
		// 后者才能形成追加与覆盖的语义；growth 紧跟两套人格设定：成长是长在设定之上的一层，
		// 它的 [这些日子的变化] 读起来是「设定之后的补充」；scene 的舞台设定排在人格设定之后——先立角色，再立舞台，
		// weather 与 festival 紧跟 scene：它们讲的是舞台之外那个现实世界的事实（天气、农历与节日），
		// 与舞台冲突时以舞台为准，这条规则得排在舞台设定之后才读得通；festival 的本轮片段还必须排在
		// presence 的 [当下状态] 之前，不能抢「离生成位置最近」的位置
		// belongings 排在舞台之后：持有物是舞台上的资产，先立角色与舞台才有归属对象；
		// body_sense 再排在其后：身体感知要有角色与场景在先，才有作用对象；
		// health 紧跟 body_sense、先于 mood：身体状况先于心情，心情的判据会提到身体；
		// people 排在心情之后：人物是角色与舞台立起来之后的关系网，agenda 紧随其后：日程是这群人之间的一天；
		// relationship 紧跟 people：对方是关系最近的那个人，先立人物再立关系；unspoken 紧跟其后：
		// 心里话是在这段关系里憋着的，关系先定，潜台词才有落点；
		// bookshelf 跟在心里话之后：读书是她在对话之外自己的事，人与关系立起来之后才轮到它；
		// phone 紧跟 bookshelf：刷手机同样是她自己的事，两样都是对话之外的生活；
		// life_event 排在 presence 之前：最近发生的事是「当下状态」之前的一段上下文——
		// 同一件事既在发生时的注入里，也在现场定格里，两块挨着才读得顺；
		// presence 收尾：现场快照是角色、舞台、身体、心情、关系都立起来之后「此刻」的定格，
		// 它的 [当下状态] 排在本轮状态块的最后，离生成位置最近；
		// style_watch 跟在 presence 之后：它不注入任何提示词，只观察轮次结束，放在
		// 角色演绎这组的末尾是为了设置页上与 mood、presence 同节展示
		roleplay.New(), dualpersona.New(), growth.New(), scene.New(), weather.New(), festival.New(), belongings.New(), bodysense.New(), health.New(), mood.New(), pp, agenda.New(pp), relationship.New(), unspoken.New(), bookshelf.New(), phone.New(), album.New(), voice.New(), lifeevent.New(), presence.New(),
		stylewatch.New(),
		// memory 与 session_search 排在角色演绎那组之后。它们注入的是「什么该记下来」
		// 这类能力判据，与 scene / mood / weather 的判据同一类，挨在一起模型才会同等对待。
		// 早先它们排在最前面，落在 [角色设定 · 最高优先级] 声明之前，那句「以下设定优先于
		// 其它一般性指令」正好把记忆判据归进了被压过的那一类——实测同一批对话里
		// adjust_mood 与 record_touch 都被调用过，save_memory 一次也没有。
		// 顺带的可见后果：设置页上「角色演绎」这一节因此排到了「记忆与检索」之前。
		memory.New(), sessionsearch.New(),
		// skills 同理排在角色演绎那组之后：它注入的「遇到相符的任务先读手册」也是一条
		// 能力判据，落在 [角色设定 · 最高优先级] 之前会被那句「以下设定优先于其它一般性
		// 指令」一并压过去，成为可读可不读的建议。
		skills.New(),
		heartbeat.New(), scheduler.New(),
		// 飞书与 Lark 是同一套实现的两次实例化（见 larkbot 包注释）：同一套 API 的两个
		// 租户域，凭证互不通用，分成两个插件才能同时连两边
		qqbot.New(), wechatbot.New(),
		larkbot.NewFeishu(), larkbot.NewLark(), telegrambot.New(), discordbot.New(), wecombot.New(), dingtalkbot.New(), slackbot.New(),
		// reaction 紧跟各通道：它只对消息通道发起的轮次有效，网页与后台轮次里它报告没有可回应的消息
		reaction.New(),
		// self_update 排在最后：它不注入任何提示词，注册顺序对它只剩展示含义，
		// 而「程序维护」这一节摆在设置页最下面也是对的——它与角色、记忆、通道都无关
		selfupdate.New(selfupdate.Options{Restart: restart}),
		// bundles 排在 self_update 旁边，理由相同：它不注入任何提示词，注册顺序对它
		// 只剩展示含义。它得排在下面 registerBundles 注册的那些包**之前**，设置页上
		// 「外源插件」这一节才会以「装一个新的」开头，而不是把入口埋在一堆卡片后面。
		bundles.New(lang, cfg.BaseDir, bundleStores...),
	}
}
