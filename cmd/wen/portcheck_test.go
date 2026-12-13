package main

import (
	"errors"
	"fmt"
	"net"
	goruntime "runtime"
	"syscall"
	"testing"

	"wen/internal/runlock"
)

func TestListeningConflict(t *testing.T) {
	cases := []struct {
		target, listener string
		want             bool
	}{
		{"127.0.0.1:8080", "127.0.0.1:8080", true},
		{"127.0.0.1:8080", "127.0.0.1:8081", false},
		{"192.0.2.1:8080", "127.0.0.1:8080", false},
		{"0.0.0.0:8080", "127.0.0.1:8080", true},
		{"127.0.0.1:8080", "0.0.0.0:8080", true},
		{"localhost:8080", "127.0.0.1:8080", true},
		{"localhost:8080", "[::1]:8080", true},
		{"[::1]:8080", "[::1]:8080", true},
		{"127.0.0.1:8080", "[::1]:8080", false},
		{"[::1]:8080", "127.0.0.1:8080", false},
		{"bad", "127.0.0.1:8080", false},
	}
	for _, c := range cases {
		if got := listeningConflict(c.target, c.listener); got != c.want {
			t.Errorf("listeningConflict(%q, %q) = %v，want %v", c.target, c.listener, got, c.want)
		}
	}
}

func TestSameListenAddr(t *testing.T) {
	cases := []struct {
		a, b string
		want bool
	}{
		{"[0:0:0:0:0:0:0:1]:80", "[::1]:80", true},
		{"127.0.0.1:80", "[::ffff:127.0.0.1]:80", true},
		{"127.0.0.1:80", "[::1]:80", false},
		{"127.0.0.1:80", "127.0.0.1:81", false},
		{"0.0.0.0:80", "127.0.0.1:80", true},
		{"localhost:80", "127.0.0.1:80", true},
	}
	for _, c := range cases {
		if got := sameListenAddr(c.a, c.b); got != c.want {
			t.Errorf("sameListenAddr(%q, %q) = %v，want %v", c.a, c.b, got, c.want)
		}
	}
}

// 真实监听错误里要能拿到实际尝试的地址；否则 doctor 又只能猜。
func TestListenAttemptAddrFromRealError(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Skipf("无法取得监听端口: %v", err)
	}
	addr := ln.Addr().String()
	defer ln.Close()
	if _, err := net.Listen("tcp", addr); err == nil {
		t.Skip("同一地址还能再次监听，无法构造冲突错误")
	} else if got := listenAttemptAddr(err); got == "" {
		t.Fatalf("监听错误里没有实际尝试地址: %v", err)
	} else if !sameListenAddr(got, addr) {
		t.Errorf("尝试地址 = %q，与 %q 不是同一个监听", got, addr)
	}
}

func TestListenerOwnsErrorUsesBoundAddr(t *testing.T) {
	opErr := &net.OpError{
		Op:   "listen",
		Net:  "tcp",
		Addr: &net.TCPAddr{IP: net.ParseIP("127.0.0.1"), Port: 80},
	}
	if !listenerOwnsError(opErr, runlock.Info{BoundAddr: "127.0.0.1:80"}, "localhost:80") {
		t.Error("同地址的登记实例应被认领")
	}
	if listenerOwnsError(opErr, runlock.Info{BoundAddr: "[::1]:80"}, "localhost:80") {
		t.Error("不同地址族不该被认领")
	}
}

// 旧登记没有 BoundAddr：目标地址已被 net.OpError 规范化，登记里的非标准写法
// 也要能认出来。
func TestListenerOwnsErrorNormalizesOldRegistration(t *testing.T) {
	v6 := &net.OpError{Addr: &net.TCPAddr{IP: net.ParseIP("::1"), Port: 80}}
	if !listenerOwnsError(v6, runlock.Info{Addr: "[0:0:0:0:0:0:0:1]:80"}, "") {
		t.Error("展开的 IPv6 回环应被认领")
	}

	v4 := &net.OpError{Addr: &net.TCPAddr{IP: net.ParseIP("127.0.0.1"), Port: 80}}
	if !listenerOwnsError(v4, runlock.Info{Addr: "[::ffff:127.0.0.1]:80"}, "") {
		t.Error("IPv4-mapped 写法应被认领")
	}
	if listenerOwnsError(v4, runlock.Info{Addr: "[::1]:80"}, "") {
		t.Error("旧登记是 IPv6 时不该被 IPv4 目标认领")
	}
}

func TestAmbiguousListener(t *testing.T) {
	cases := map[string]bool{
		"localhost:8080": true,
		"127.0.0.1:8080": false,
		"[::1]:8080":     false,
		"bad":            true,
	}
	for addr, want := range cases {
		if got := ambiguousListener(addr); got != want {
			t.Errorf("ambiguousListener(%q) = %v，want %v", addr, got, want)
		}
	}
}

func TestAddrInUse(t *testing.T) {
	if !addrInUse(fmt.Errorf("listen tcp: %w", syscall.EADDRINUSE)) {
		t.Error("EADDRINUSE 应判为地址已占用")
	}
	if addrInUse(errors.New("listen tcp: cannot assign requested address")) {
		t.Error("无法分配地址不该当成已占用")
	}
	if goruntime.GOOS == "windows" {
		if !addrInUse(fmt.Errorf("listen tcp: %w", syscall.Errno(10048))) {
			t.Error("WSAEADDRINUSE(10048) 应判为地址已占用")
		}
	}
}
