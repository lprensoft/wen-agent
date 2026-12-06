# 文档约定

[← 返回文档索引](../README.md)　·　设计决策记录，只有中文

> 本篇迁出自 `CLAUDE.md` 的「文档约定」，原文未改。它记的是对应约束的**来历与判据**；约束本身以 `CLAUDE.md` 为准。

## 文档约定

`README.md` 是门面，只到「这是什么、怎么跑起来、有哪些东西」为止；每个功能的细节、配置项表格与设计取舍一律放 `docs/`，README 里只留一句话与一个链接。判据是「读的人是刚来的还是已经在用的」——刚来的人要在一屏内决定值不值得试，配置项表格对他是噪声。新增插件时在 `docs/plugins/` 对应的分组文件里加一节，并在 `docs/plugins/README.md` 的总览表里补一行（分组与设置页的 `Category()` 一致），README 的插件表只在多出一个分组时才动。

**每篇文档都有中英两版，改一处就要改另一处**：`README.md` / `README.en.md`，以及 `docs/<名>.md` / `docs/en/<名>.md`（插件文档同理落在 `docs/plugins/` 与 `docs/en/plugins/`）。中文是主版本，英文跟着它走——只改中文的话，英文那边会慢慢变成另一个项目的介绍。两边的导航行末尾都挂着语言切换链接（`中文　·　[English](...)`），新增文档时一并补上，否则读者从英文首页点进去就再也回不到英文了。英文版按英语的语法与用词写，不做逐句直译。**块名与枚举值在英文文档里写英文那一份**（`[Character]`、`[Today's Plan]`、`preference` / `boundary`）：程序发给英文用户的模型的就是那些字面量，写中文反而对不上——这条从前是反过来的，那时提示词只有中文。落盘的枚举值仍以中文为规范形式（见「国际化约定」的 `prompt.Enum`），文档里要提到磁盘上存的是什么时才说中文那一份。英文措辞以 `internal/i18n/locales/en.json` 与 `internal/prompt/locales/en.json` 为准，别在文档里另起一套说法。

**不再提供样例配置**（`config.example*.yaml` 已删除）：新用户由首次运行向导配置，config.yaml 只在改启动期配置时才需要，各项说明集中在 `docs/configuration.md` 的表格里。新增 config.yaml 配置项时补那张表（中英两份），不要再造一份样例文件——样例与表格各写一遍，迟早会分叉。

发布包里带的是 `README.md` + `README.en.md` + 整个 `docs/`（含 `docs/en/`，见 `.github/workflows/release.yml`）：README 里的链接全指向 docs，不一并打包的话下载下来的包里全是死链。
