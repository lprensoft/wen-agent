package main

import (
	"flag"
	"fmt"
	"net"
	"os"

	"wen/internal/config"
	"wen/internal/runlock"
	"wen/internal/server"
	"wen/internal/version"
)

// doctorCheck 是一次体检里的一项。status：0 正常，1 注意，2 失败。
type doctorCheck struct {
	label  string
	status int
	detail string
}

const (
	doctorOK   = 0
	doctorWarn = 1
	doctorFail = 2
)

// runDoctor 做一次只读体检：配置、模型、目录、日志、端口、插件。
//
// 它刻意不初始化插件，也不发任何网络请求——服务正在跑时同样只读本地落盘的状态，
// 不经过它的 HTTP 接口。这样即使服务起不来、或设置了口令而当前进程拿不到凭据，
// doctor 也能把原因说出来；插件为什么没起来，从 plugins.diagnostics.json 与
// plugins.state.json 读。
func runDoctor(args []string) error {
	fs := flag.NewFlagSet("doctor", flag.ExitOnError)
	configPath := fs.String("c", "", tr("cli.flag.config", "配置文件路径（默认 ./config.yaml 或 ~/.wen/config.yaml）"))
	_ = fs.Parse(args)

	path := config.ResolvePath(*configPath)
	cfg, err := config.Load(path)
	if err != nil {
		fmt.Print(trf("cli.doctor.load_failed", "[失败] 配置  %v\n", err))
		return fmt.Errorf("%s", tr("cli.doctor.failed", "体检未通过"))
	}
	adoptLang(cfg)

	var checks []doctorCheck
	add := func(label string, status int, detail string) {
		checks = append(checks, doctorCheck{label: label, status: status, detail: detail})
	}

	// 配置文件本身：没有它是正常的（全部用默认值），但要说清楚。
	// 这不是「注意」——config.yaml 整个是可选的，缺它不该让体检看起来有问题。
	if _, err := os.Stat(path); err == nil {
		add(tr("cli.doctor.config", "配置文件"), doctorOK, path)
	} else {
		add(tr("cli.doctor.config", "配置文件"), doctorOK,
			tr("cli.doctor.config_default", "没有配置文件，全部使用默认值"))
	}

	// 三处要写的目录：配置目录、会话目录、日志目录。都会先建出来再试写一个临时文件。
	status, detail := dirCheck(cfg.BaseDir)
	add(tr("cli.doctor.config_dir", "配置目录"), status, detail)
	sessionDir := cfg.SessionDir()
	status, detail = dirCheck(sessionDir)
	add(tr("cli.doctor.session_dir", "会话目录"), status, detail)
	logDir := logDirFor(cfg)
	status, detail = dirCheck(logDir)
	add(tr("cli.doctor.log_dir", "日志目录"), status, detail)

	b, berr := newOfflineBackend(cfg)
	if berr != nil {
		add(tr("cli.doctor.backend", "配置后端"), doctorFail, berr.Error())
	}

	// 模型直接复用启动路径的 ResolveRoles：提供商、模型、去掉空白后的密钥、备用模型与可选模型
	// 用同一套判据。只看结果，不试连——试连要花钱。
	hasPassword := false
	if b != nil {
		if roles, err := b.models.ResolveRoles(uiLang); err != nil {
			add(tr("cli.doctor.model", "模型"), doctorFail, err.Error())
		} else if len(roles.Primary) == 0 {
			add(tr("cli.doctor.model", "模型"), doctorFail,
				tr("cli.doctor.model_none", "未配置（运行 wen onboard）"))
		} else {
			add(tr("cli.doctor.model", "模型"), doctorOK, roles.Primary[0].ProviderName+" / "+roles.Primary[0].ModelID)
		}

		// 访问控制：没口令又配了对外监听时，服务启动会降级为只监听 127.0.0.1。
		if auth, err := b.loadAuth(); err != nil {
			add(tr("cli.doctor.auth", "访问控制"), doctorFail, err.Error())
		} else {
			hasPassword = auth.HasPassword
			if auth.HasPassword {
				add(tr("cli.doctor.auth", "访问控制"), doctorOK, tr("cli.doctor.auth_set", "已设置口令"))
			} else if server.IsLoopbackHost(cfg.Server.Host) {
				add(tr("cli.doctor.auth", "访问控制"), doctorOK, tr("cli.doctor.auth_loopback", "未设置口令（只监听本机）"))
			} else {
				add(tr("cli.doctor.auth", "访问控制"), doctorWarn,
					tr("cli.doctor.auth_exposed", "未设置口令，启动时会降级为只监听 127.0.0.1"))
			}
		}
	}

	// 端口：用实际会监听的地址（未设口令时 serve 会降级到 127.0.0.1），否则会拿一个
	// 已经不在的网卡地址去 bind，把能正常启动的配置报成失败。监听不了但**同一个端口**
	// 上正是本目录的实例，也算正常；只按「有实例在跑」放行不够，实例换端口跑时配置
	// 里的这个端口仍可能在下次启动时被别的程序占着。
	addr, _, downgraded := listenAddr(cfg, hasPassword)
	if ln, err := net.Listen("tcp", addr); err == nil {
		_ = ln.Close()
		detail := addr
		if downgraded {
			detail = trf("cli.doctor.port_downgraded", "%s（配置的 %s 会降级到本机）", addr, cfg.Server.Host)
		}
		add(tr("cli.doctor.port", "监听端口"), doctorOK, detail)
	} else if info, state := runlock.ReadState(cfg.BaseDir); state != runlock.StateNone &&
		addrInUse(err) && listenerOwnsError(err, info, addr) {
		// 只认本地运行登记与进程身份，不做 HTTP 探活：doctor 的承诺是不发网络请求。
		// 用监听失败里实际尝试的地址与 BoundAddr 比较，localhost 与展开的 IPv6
		// 都在这里被规范化，不再靠配置字符串猜地址族。
		switch {
		case state == runlock.StateRunning && listenAttemptAddr(err) != "" &&
			(info.BoundAddr != "" || !ambiguousListener(info.Addr)):
			add(tr("cli.doctor.port", "监听端口"), doctorOK,
				trf("cli.doctor.port_running", "%s（由正在运行的实例占用）", info.Addr))
		case info.BoundAddr == "" && ambiguousListener(info.Addr):
			add(tr("cli.doctor.port", "监听端口"), doctorWarn,
				trf("cli.doctor.port_ambiguous", "%s 被占用；旧版登记的地址族无法核实", info.Addr))
		default:
			add(tr("cli.doctor.port", "监听端口"), doctorWarn,
				trf("cli.doctor.port_unverified", "%s 被占用；本目录的实例登记无法核实", info.Addr))
		}
	} else {
		add(tr("cli.doctor.port", "监听端口"), doctorFail,
			trf("cli.doctor.port_taken", "%s 不可用：%v", addr, err))
	}

	// 插件：离线读 plugins.state.json 与 plugins.diagnostics.json；在线读实时状态。
	if b != nil {
		doctorPlugins(add, b)
	}

	fmt.Print(trf("cli.doctor.head", "Wen Agent %s · 配置目录 %s\n\n", version.Version, cfg.BaseDir))
	failed := false
	for _, c := range checks {
		switch c.status {
		case doctorWarn:
			fmt.Printf("[%s] %s  %s\n", tr("cli.doctor.warn", "注意"), c.label, c.detail)
		case doctorFail:
			failed = true
			fmt.Printf("[%s] %s  %s\n", tr("cli.doctor.fail", "失败"), c.label, c.detail)
		default:
			fmt.Printf("[%s] %s  %s\n", tr("cli.doctor.ok", "正常"), c.label, c.detail)
		}
	}
	if latest := latestLogFile(logDir); latest != "" {
		fmt.Print(trf("cli.doctor.latest_log", "\n最近日志  %s\n", latest))
	}
	if failed {
		fmt.Print(tr("cli.doctor.hint", "\n有一项或多项检查没通过。反馈问题时带上最近日志会快很多。\n"))
		return fmt.Errorf("%s", tr("cli.doctor.failed", "体检未通过"))
	}
	return nil
}

// doctorPlugins 汇总插件状态，并把失败与依赖未满足逐条列出来。
func doctorPlugins(add func(string, int, string), b backend) {
	list, err := b.listPlugins()
	if err != nil {
		add(tr("cli.doctor.plugins", "插件"), doctorFail, err.Error())
		return
	}
	enabled, disabled, failed, unmet := 0, 0, 0, 0
	for _, p := range list {
		// 三档互斥：失败的不再算「启用」或「关闭」，否则三个数字加起来会超过
		// 插件总数，读起来像统计错了。
		switch {
		case p.InitError != "":
			failed++
		case p.Enabled:
			enabled++
		default:
			disabled++
		}
		if p.InitError == "" && !p.Enabled && len(p.Unmet) > 0 {
			unmet++
		}
	}
	status := doctorOK
	switch {
	case failed > 0:
		status = doctorFail
	case unmet > 0:
		status = doctorWarn
	}
	add(tr("cli.doctor.plugins", "插件"), status,
		trf("cli.doctor.plugins_summary", "启用 %d · 关闭 %d · 未生效 %d", enabled, disabled, failed))

	for _, p := range list {
		if p.InitError != "" {
			// 这里的 enabled 是持久化下来的「想开」，不是此刻真的跑着；不再加
			// 「配置未生效」这类需要运行时才能判定的后缀，只报插件名与原因。
			add(trf("cli.doctor.plugin_failed", "插件 %s", p.Name), doctorFail, p.InitError)
			continue
		}
		if !p.Enabled && len(p.Unmet) > 0 {
			add(trf("cli.doctor.plugin_unmet", "插件 %s", p.Name), doctorWarn,
				trf("cli.doctor.plugin_unmet_detail", "依赖未满足：%s", joinNames(p.Unmet)))
		}
	}
}

func joinNames(names []string) string {
	out := ""
	for i, n := range names {
		if i > 0 {
			out += tr("cli.doctor.name_sep", "、")
		}
		out += n
	}
	return out
}

// dirCheck 建目录并试写一个临时文件。正常时第二个返回值是目录本身，
// 失败时是错误原文——「不可写」三个字不足以让人知道该改哪一层权限。
func dirCheck(dir string) (int, string) {
	f, err := os.CreateTemp(dir, ".wen-doctor-*")
	if err != nil {
		// 目录可能还不存在：先建出来再试一次。doctor 愿意替服务把缺的目录建好，
		// 因为服务启动时本来也会做同一件事。
		if mkErr := os.MkdirAll(dir, 0o755); mkErr != nil {
			return doctorFail, mkErr.Error()
		}
		f, err = os.CreateTemp(dir, ".wen-doctor-*")
		if err != nil {
			return doctorFail, err.Error()
		}
	}
	name := f.Name()
	if err := f.Close(); err != nil {
		return doctorFail, err.Error()
	}
	if err := os.Remove(name); err != nil {
		return doctorFail, err.Error()
	}
	return doctorOK, dir
}
