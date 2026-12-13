package main

import (
	"testing"

	"wen/internal/plugin"
)

// 旧版服务没有 wanted 字段：Enabled 就是意图，不能被当成关闭。
func TestPluginWantedFallsBackToEnabled(t *testing.T) {
	cases := []struct {
		name string
		st   plugin.Status
		want bool
	}{
		{"old enabled", plugin.Status{Enabled: true}, true},
		{"old disabled", plugin.Status{Enabled: false}, false},
		{"wanted only", plugin.Status{Wanted: true, Enabled: false}, true},
		{"both off", plugin.Status{Wanted: false, Enabled: false}, false},
	}
	for _, c := range cases {
		if got := pluginWanted(c.st); got != c.want {
			t.Errorf("%s: pluginWanted = %v，want %v", c.name, got, c.want)
		}
	}
}
