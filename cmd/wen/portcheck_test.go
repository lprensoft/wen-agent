package main

import (
	"errors"
	"fmt"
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

func TestListenerAddrPrefersBound(t *testing.T) {
	if got := listenerAddr(runlock.Info{Addr: "localhost:1", BoundAddr: "127.0.0.1:1"}); got != "127.0.0.1:1" {
		t.Errorf("listenerAddr = %q，应优先用实际绑定地址", got)
	}
	if got := listenerAddr(runlock.Info{Addr: "127.0.0.1:1"}); got != "127.0.0.1:1" {
		t.Errorf("旧登记 listenerAddr = %q，应回落到 Addr", got)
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
