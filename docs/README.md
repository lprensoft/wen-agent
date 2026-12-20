# 文档

[← 返回项目 README](../README.md)　·　中文　·　[English](en/README.md)

## 使用

- [命令行](cli.md) —— `wen serve` / `wen config` / `wen status` / `wen update` 等子命令
- [配置与模型](configuration.md) —— config.yaml 的各项、设置页里的提供商与模型管理
- [用量与预算](usage.md) —— 账本记什么、单价怎么折成金额、上限到了之后拦谁
- [插件总览](plugins/README.md) —— 四十一个内置插件的说明与配置项
- [部署与访问控制](deployment.md) —— 远程访问的认证模型、启停脚本与 systemd
- [容器部署（Docker）](docker.md) —— 镜像、compose、数据卷与升级
- [备份与恢复](backup.md) —— 配置目录的打包、恢复与安全边界
- [回放评测（wen eval）](evaluation.md) —— 把「改完提示词角色变好了没有」变成可重复跑的脚本，也能让角色自己过完几天再看

## 设计与开发

- [上下文的组织](context.md) —— 一轮请求怎么拼、当前时间为什么不放在 system 里
- [HTTP API](http-api.md) —— Web UI 与外部程序共用的接口
- [项目结构与插件开发](architecture.md) —— 目录导览、`Plugin` 接口与各个可选接口、可见域

## 决策记录

一次性的调研与选型结论，记录当时的判断依据，不随代码更新，也不做双语。

- [插件安装、生态兼容与语言选择](decisions/agent-plugins-analysis.md) —— 为什么继续用 Go，外源插件为什么走 Agent Plugins 标准（2026-08-25）
- [P1 外部协议核对](decisions/external-protocol-verification.md) —— Responses、视觉、IM 媒体、语音与向量化的协议现状与实现边界（2026-11-09）
- [联网搜索的三家服务](decisions/web-search-providers.md) —— Tavily / Brave / SearXNG 的协议现状与接入折衷（2026-11-19）


## 约定的来历（与 CLAUDE.md 配套）

`CLAUDE.md` 只保留约束本身；每组约束的来历与判据迁到这里，随约束一起更新，不是一次性的结论。

- [插件核心边界与配置](decisions/plugin-core.md) —— 配置来源、核心扩展点清单、依赖方向与锁外回调
- [发布流程与 CHANGELOG 写作](decisions/release-process.md) —— 版本与图标的唯一来源、发版顺序、发布产物的接口
- [消息通道的协议与推送](decisions/im-channels.md) —— 九个通道的协议细节与后台推送
- [共享公告板与时钟](decisions/coordination-boards.md) —— cue、availability 与 clock
- [角色成长与程序自更新](decisions/growth-and-selfupdate.md) —— growth 的三条规矩与 self_update 的做法
- [插件持久化与发起轮次](decisions/persistence-and-turns.md) —— 落盘约定、会话查询与交互标记
- [可见域与通道路由](decisions/scope-and-routing.md) —— 分区规则、压缩分组与绑通道的边界
- [模型配置、思考参数与用量预算](decisions/llm-and-usage.md) —— models.json 覆盖层、向导、思考与缓存写法、预算闸门
- [上下文分层](decisions/context-layout.md) —— system 与 `<本轮状态>` 的分层、时间标记与工具结果
- [国际化](decisions/i18n.md) —— 两份语言包、进程语言与请求语言、枚举与块名
- [文档约定](decisions/docs-convention.md) —— README 与 docs 的分工
