package main

import (
	"errors"
	"net"
	goruntime "runtime"
	"strings"
	"syscall"

	"wen/internal/runlock"
)

// addrInUse 判断监听失败是不是「地址已被占用」这一类。只有这一类才可能由
// 本目录正在运行的实例解释；「无法分配请求的地址」是配置本身不可用，不能放行。
func addrInUse(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, syscall.EADDRINUSE) {
		return true
	}
	if goruntime.GOOS == "windows" {
		var errno syscall.Errno
		if errors.As(err, &errno) && errno == 10048 { // WSAEADDRINUSE
			return true
		}
	}
	return false
}

// listeningConflict 判断目标监听地址与登记里的地址是否真的会抢同一个套接字。
//
// 同端口还不够：127.0.0.1:60359 上的实例与配置里的 192.0.2.1:60359 并不冲突，
// 后者在真正启动时仍会因本机没有这个地址而失败。通配地址与 loopback 别名单独处理。
func listeningConflict(target, listener string) bool {
	th, tp, err := net.SplitHostPort(target)
	if err != nil {
		return false
	}
	lh, lp, err := net.SplitHostPort(listener)
	if err != nil || tp != lp {
		return false
	}
	if isWildcardHost(th) || isWildcardHost(lh) {
		return true
	}
	return sameHost(th, lh)
}

func isWildcardHost(h string) bool {
	h = strings.Trim(h, "[]")
	return h == "" || h == "0.0.0.0" || h == "::"
}

func sameHost(a, b string) bool {
	a, b = strings.Trim(a, "[]"), strings.Trim(b, "[]")
	if strings.EqualFold(a, b) {
		return true
	}
	// 127.0.0.1 与 ::1 是两个可以同时监听的地址，不能当成同一个回环。
	// localhost 的解析结果取决于系统，按「任一族」处理，宁可保守。
	fa, fb := loopbackFamily(a), loopbackFamily(b)
	if fa == "" || fb == "" {
		return false
	}
	if fa == "any" || fb == "any" {
		return true
	}
	return fa == fb
}

// listenAttemptAddr 取出 net.Listen 失败时实际尝试绑定的地址。
//
// localhost 或展开形式的 IPv6 在配置里看不出最终地址族；OpError.Addr 是解析后的
// 实际地址，用它和登记里的 BoundAddr 比较，不需要再单独做一次解析。
func listenAttemptAddr(err error) string {
	var op *net.OpError
	if errors.As(err, &op) && op.Addr != nil {
		return op.Addr.String()
	}
	return ""
}

// listenerOwnsError 判断这次绑定失败能不能归到本目录的运行实例。
// 新登记优先比较实际绑定地址；旧登记没有 BoundAddr，退回按配置地址与别名判断。
func listenerOwnsError(err error, info runlock.Info, fallbackTarget string) bool {
	tried := listenAttemptAddr(err)
	if tried == "" {
		tried = fallbackTarget
	}
	if info.BoundAddr == "" {
		// 旧登记没有实际绑定地址：既按别名判断，也按规范化后的 IP 再比一次。
		// 目标地址已由 net.OpError 规范化，登记里可能还是 [0:0:…:1] 或
		// [::ffff:127.0.0.1] 这类非标准写法。
		return listeningConflict(tried, info.Addr) || sameListenAddr(tried, info.Addr)
	}
	return sameListenAddr(tried, info.BoundAddr)
}

// sameListenAddr 比较两个实际监听地址：端口相等，IP 按解析后的值比较，
// 这样 [0:0:0:0:0:0:0:1] 与 [::1] 是同一个地址，v4 与 v6 回环不会被混同。
func sameListenAddr(a, b string) bool {
	ah, ap, err := net.SplitHostPort(a)
	if err != nil {
		return false
	}
	bh, bp, err := net.SplitHostPort(b)
	if err != nil || ap != bp {
		return false
	}
	if ah == "" || bh == "" {
		return true // 通配地址与任何同端口的本地地址冲突
	}
	aip, aok := parseBindIP(ah)
	bip, bok := parseBindIP(bh)
	if aok && bok {
		if aip.IsUnspecified() || bip.IsUnspecified() {
			return true
		}
		return aip.Equal(bip)
	}
	// 旧登记的 localhost 等非 IP 主机名，退回别名判断。
	return sameHost(ah, bh)
}

func parseBindIP(h string) (net.IP, bool) {
	h = strings.Trim(h, "[]")
	if h == "" {
		return nil, false
	}
	ip := net.ParseIP(h)
	return ip, ip != nil
}

// ambiguousListener 判断登记地址的地址族是否确定。localhost 可能落到 v4 或 v6，
// 旧登记又没有 BoundAddr；这种冲突只能降级为警告，不能当成确认。
func ambiguousListener(addr string) bool {
	h, _, err := net.SplitHostPort(addr)
	if err != nil {
		return true
	}
	return strings.EqualFold(strings.Trim(h, "[]"), "localhost")
}

func loopbackFamily(h string) string {
	switch strings.ToLower(h) {
	case "127.0.0.1":
		return "v4"
	case "::1":
		return "v6"
	case "localhost":
		return "any"
	}
	return ""
}
