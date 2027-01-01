# 代码结构

> 180 个 `.go` 文件全部平铺在 `xehn/` 根目录。这不是没整理，是 Go 的硬约束：
> **一个目录只能有一个包**，`package main` 必须在同一层。所以这里用「命名前缀
> = 领域、文件后缀 = 平台」代替目录分层，读代码时按前缀找，不按目录找。

## 一、命名规则

| 后缀 | 含义 |
|---|---|
| `_windows.go` | 只在 Windows 编译（构建标签由文件名后缀隐式决定） |
| `_other.go` | 非 Windows 的兜底实现（Linux / macOS / BSD） |
| `_linux.go` `_android.go` | 该平台专有 |
| `_test.go` | 测试；与被测文件同前缀，`go test ./...` 自动发现 |
| `_windows_test.go` | 只在 Windows 上跑的测试 |

一个领域 = 一个前缀。同一领域的平台差异实现共用前缀，靠后缀区分，
例如 `guard_windows.go` / `guard_other.go`。

## 二、领域分组

| 前缀 | 文件数 | 职责 |
|---|---|---|
| `gui*` | 32 | Windows 原生界面（自绘 shell、页面、对话框、托盘、实例互斥）。macOS 界面不在这里，见 `macos/` |
| `connlog` | 2 | mihomo 连接日志解析（DIRECT / PROXY / REJECT、目标、节点与规则），供 Windows 日志页与测试使用；macOS 在 `macos/Sources/Models/ConnectionLog.swift` 使用同口径解析 |
| `connect*` | 3 | 连接主流程：渲染配置 → 起核心 → 校验隧道 → 写状态 |
| `connect_sub` | — | 订阅模式连接（节点筛选、前置校验） |
| `sub*` | 9 | 订阅：抓取（`subscribe`）、配置渲染（`subconfig`）、延迟测试（`subdelay`）、落地信息（`subgeo`）、节点模型（`subnode`） |
| `rules` `rulecheck` `geocat` | 6 | 分流规则渲染、内核校验、geosite 分类探测 |
| `dns*` `dnsfwd` | 9 | DNS 泄漏守卫、转发器、分流域名解析、还原路径 |
| `probe*` `live*` `baseprobe` `coldprobe` | 11 | 端点探测、冷启动探测、实时 IP/延迟探测 |
| `vpngate*` | 5 | VPN Gate 中继池（抓取、排序、区域、预算） |
| `psiphon*` | 5 | Psiphon 出口（sidecar、健康检查、地域） |
| `health*` `guard*` `watchdog` `tunreap` | 10 | 会话健康检查、代理/DNS 守卫、看门狗、TUN 网卡回收 |
| `settings*` `flags` `meta` `version` | 6 | 配置读写、命令行参数、元信息、版本与更新检查 |
| `update*` | 4 | 自更新（Windows 便携包） |
| `control*` `capability` `instance*` `argv*` `console*` `bind*` `elevate` `i18n` | 20 | 运行时控制、能力探测、单实例、参数转交、控制台、端口绑定、提权、文案 |
| `client` `cli` `tui` `ui` `report` `main` | 7 | 入口与状态模型：CLI 命令、TUI、报告输出 |
| `warp` `wgconf` `masque` `nest` `tunnel` `socks` `quic` `openvpn` `ws` | 10 | 协议层：WARP 注册、WireGuard/AWG 配置、MASQUE、嵌套隧道、SOCKS、QUIC、OpenVPN、WebSocket |
| `pools` `speedsample` `throughput` `portpick` `discovery` `register` | 6 | 端点池、速率采样、吞吐口径、端口选择、发现、注册 |
| `account*` `repair*` `proxyfilter` `pinned` | 5 | 账号沿用与修复、节点可用性过滤、固定中继 |

完整清单随时可查：

```bash
ls xehn/*.go | sed 's|.*/||' | cut -d_ -f1 | sort | uniq -c | sort -rn
```

## 三、子目录

| 目录 | 职责 | 是否入库 |
|---|---|---|
| `internal/platform` | 统一跨平台 OS 抽象层：Windows (WinINET)、macOS (`networksetup`)、Linux (GNOME `gsettings` / KDE `kwriteconfig`) 系统代理、权限与目录能力 | 是 |
| `internal/engine` | 统一运行时引擎：流量分类与速率采样、出口 IP 探测、跨平台 Doctor 诊断（供 Windows GUI、macOS SwiftUI、Linux 前端与 `orbit engine` 共用） | 是 |
| `internal/updater` | 统一跨平台更新引擎：GitHub Release API + Web 重定向兜底、镜像回退、SHA-256 直连校验、多平台资产匹配（Windows / macOS / Linux） | 是 |
| `internal/connlog` | 统一连接日志解析与增量 tail 引擎（供 Windows GUI、macOS SwiftUI 与 Linux 前端共用） | 是 |
| `internal/core` | 核心进程管理、配置校验（`mihomo -t`）、geo 数据、下载、提权、WinTUN | 是 |
| `internal/cache` | 扫描结果与账号缓存（6 小时 TTL） | 是 |
| `macos/` | 轻量 SwiftUI 前端 `macos/Sources/`（通过 `EngineBridge.swift` 调用统一 Go 引擎 `orbit engine`）+ 图标生成脚本 | 是 |
| `build/` | 构建与打包脚本；`macos-install-notes.txt` 是 DMG 内说明 | 是 |
| `docs/` | 全部文档，索引进 `docs/README.md` | 是 |
| `tools/` | 辅助程序（`mklogo` 生成图标、`vpnpool` 采集中继、`diagnose` 诊断脚本） | 是 |
| `third_party/` | 第三方源码（含 `walk` GUI 库），许可见 `THIRD_PARTY_NOTICES.md` | 是 |
| `assets/` | 图标源图与生成物 | 是 |
| `dist/` | 构建产物（`.app` / `.dmg` / `.zip`） | **否**，已在 `.gitignore` |

## 四、入口与产物

| 目标 | 命令 | 产物 |
|---|---|---|
| macOS 应用 | `ORBIT_VERSION=1.1.16 ./build/build-macos-app.sh` | `dist/macos/Orbit.app` |
| macOS 安装包 | `ORBIT_VERSION=1.1.16 ./build/package-macos-dmg.sh` | `dist/macos/Orbit-<ver>-macos-universal.{dmg,zip}`, `SHA256SUMS.txt` |
| macOS 命令行 | `./build/build-macos-cli.sh` | `dist/macos/orbit-darwin-{arm64,amd64}` |
| Windows 便携包 | `./build/build-windows.sh` / `./build/build-windows.ps1` | `dist/windows/`（含 `core/`） |
| 引擎（任意平台） | `go build ./...` | 当前目录二进制 |

macOS 构建需要 Xcode Command Line Tools 与 `go`（本机的 Go 在
`/opt/homebrew/opt/go/bin`）；当前状态见 `docs/MACOS-STATUS.md`。

## 五、新增文件放哪里

1. **新功能 → 根目录 `package main`**，用已有前缀，例如再给分流加文件就叫
   `rules_<主题>.go`，不要发明新前缀。
2. **平台差异 → 加 `_windows.go` / `_other.go`**，不要 `if runtime.GOOS ==`。
3. **会被多个文件调用、且不依赖 main 包状态** → 放 `internal/<领域>`，
   例如配置校验在 `internal/core`。
4. **测试 → 与被测文件同前缀 + `_test.go`**，平台测试再加 `_windows`。
5. **文档 → `docs/`**，发布说明进 `docs/release-notes/`，历史归档进
   `docs/history/`，不要新建顶层目录。

## 六、文档索引

| 想知道 | 看 |
|---|---|
| 从哪个文档开始 | `docs/README.md` |
| 某个症状以前修过没有 | `docs/CHANGELOG.md` 第 1 节 |
| 为什么代码这么写 | `docs/ENGINEERING-NOTES.md` |
| macOS 打包/签名/权限现状 | `docs/MACOS-STATUS.md` |
| 每个版本的改动 | `docs/release-notes/`、`docs/history/` |
