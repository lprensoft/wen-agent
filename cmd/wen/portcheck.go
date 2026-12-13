package main

import (
	"errors"
	"net"
	goruntime "runtime"
	"strings"
	"syscall"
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
