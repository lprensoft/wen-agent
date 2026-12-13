package main

import (
	"fmt"

	"wen/internal/config"
	"wen/internal/server"
)

// listenAddr 返回服务实际会监听的地址。
//
// 未设访问口令又配了对外监听时，serve 会降级到 127.0.0.1；doctor 必须用同一套
// 计算，否则会拿一个已经不在的网卡地址去 bind，把一个能正常启动的配置报成失败。
// 返回值里的 exposed 是**降级之后**的对外状态，供 serve 决定是否还要提示。
func listenAddr(cfg *config.Config, hasPassword bool) (addr string, exposed, downgraded bool) {
	host := cfg.Server.Host
	exposed = !server.IsLoopbackHost(host)
	if exposed && !hasPassword {
		host = "127.0.0.1"
		exposed = false
		downgraded = true
	}
	return fmt.Sprintf("%s:%d", host, cfg.Server.Port), exposed, downgraded
}
