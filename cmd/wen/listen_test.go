package main

import (
	"testing"

	"wen/internal/config"
)

func TestListenAddr(t *testing.T) {
	cases := []struct {
		name        string
		host        string
		hasPassword bool
		wantAddr    string
		wantExposed bool
		wantDrop    bool
	}{
		{"loopback", "127.0.0.1", false, "127.0.0.1:8080", false, false},
		{"exposed with password", "10.0.0.5", true, "10.0.0.5:8080", true, false},
		{"exposed without password", "10.0.0.5", false, "127.0.0.1:8080", false, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			cfg := &config.Config{Server: config.ServerConfig{Host: c.host, Port: 8080}}
			addr, exposed, downgraded := listenAddr(cfg, c.hasPassword)
			if addr != c.wantAddr || exposed != c.wantExposed || downgraded != c.wantDrop {
				t.Errorf("listenAddr = %q, %v, %v；want %q, %v, %v",
					addr, exposed, downgraded, c.wantAddr, c.wantExposed, c.wantDrop)
			}
		})
	}
}
