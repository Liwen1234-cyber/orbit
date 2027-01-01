# Orbit 发布说明（v1.0.0 起）

> 这是 Orbit 1.0 系列的**唯一逐版本发布说明索引**，同时也是 GitHub Release 正文的来源。
> 每个版本必须写清「改了什么、为什么改、建议谁升级」，否则不允许发版。
> 旧 XEHN 1.0.5 → 1.1.66 的历史见 [`CHANGELOG.md`](../CHANGELOG.md) 与
> [`release-notes-*.md`](release-notes-1.1.66.md)。

---

## v1.0.4（2027-01-01）

**推荐度：推荐所有用户升级（引擎/UI 解耦重构：三平台共享一份 Go 实现，新增 Linux 系统代理与 HTTP 引擎 API）。**

### 修改内容

- **引擎/UI 解耦（架构重构）**：把原先散落在 Windows GUI 与 macOS app 各自实现里的业务逻辑收拢为四个统一 Go 包——`internal/platform`（系统代理/目录/能力抽象）、`internal/updater`（Release API + 网页回退 + 镜像 + SHA-256）、`internal/connlog`（连接日志解析与增量 tail）、`internal/engine`（流量分类采样、出口 IP 探测、Doctor 诊断）。净减约 1000 行重复代码，并全部配套单元测试。
- **新增 `orbit engine <action>` JSON 子命令**：`info`、`update-check/download`、`connlog-tail`、`rules-import/validate`、`backup-validate/export/import`、`settings-get/set`、`traffic`、`exit-ip`、`doctor`、`proxy-*` 等 20+ 动作，全部输出结构化 JSON，供桌面前端与脚本共用。
- **新增本地 HTTP 引擎 API（`orbit engine serve`）**：仅监听 127.0.0.1、Bearer token 鉴权、优雅关停；对外暴露 `/v1/health`、`/v1/settings`、`/v1/connlog`、`/v1/rules/*`、`/v1/backup/*`、`/v1/traffic`、`/v1/exit-ip`、`/v1/doctor` 等端点，为 Web 面板与 Linux 服务器形态铺路。
- **系统代理所有权语义三端统一**：接管前校验（已有非本地/认证代理、禁用但配置过自定义、GNOME PAC 模式一律拒绝覆盖）；磁盘所有权记录（`OwnedPort` + 接管前快照，崩溃自愈）；断开只恢复仍指向 Orbit 的条目，用户中途手动改过的设置原样保留；`ClearSystemProxy` 无所有权记录时不做任何操作。
- **macOS 代理收敛为「引擎算、Swift 执行」**：新增 `ProxyCommandPlan`——Go 完成校验、所有权记录与 `networksetup` 命令生成（`proxy-plan-set/restore`），Swift 只在原有的一次 sudo 事务里执行命令并保留 app 特有的 DNS 接管/恢复；命令构建从此只有一份实现。
- **新增 Linux 桌面系统代理支持**：GNOME（gsettings）与 KDE（kwriteconfig5/6）后端，具备与 macOS 相同的冲突拒设与所有权语义；设置中途失败会强制回滚到接管前基线，不留半套配置。
- **安全加固**：`/v1/connlog` 限制只能读应用自身的 `core.log`（原先可传任意路径，构成任意文件读取）；`serve` 拒绝非回环监听地址（API 会暴露含订阅 token 的设置）；镜像下载若无法用 GitHub 直连的 SHA256SUMS.txt 校验则拒绝安装（沿袭 v1.0.3）。
- **macOS 前端瘦身**：`AppUpdater.swift` 557 → 251 行（Release 发现/下载/校验移交引擎，仅保留 macOS 特有的解包与重启）；连接日志、流量、出口 IP 改经 `EngineBridge` 调用统一实现。

### 对应提交

- 本版本为解耦重构主提交，含 `internal/{platform,updater,connlog,engine}`、`engine.go` 与 `macos/Sources/Services/EngineBridge.swift` 新增及各前端适配。

### 与上一版的区别

v1.0.3 是修复型版本；v1.0.4 是架构型版本——功能列表几乎不变，但 Windows/macOS（以及未来的 Linux）共享同一份引擎实现，修复一处即三端生效，并为 Linux 正式版与 Web 面板打下地基。

---

## v1.0.3（2026-12-31）

**推荐度：推荐所有用户升级（GitHub API 被限流或不可达时，检查更新与下载仍可工作）。**

### 修改内容

- **新增 GitHub 网页回退**：`api.github.com` 返回 403/429（共享 WARP/VPN 出口 IP 的 60 次/小时匿名配额耗尽）或请求失败时，改为读取 `github.com/<repo>/releases/latest` 的重定向拿到最新 tag，再从 `expanded_assets` 页面解析发布资产（macOS/Windows ZIP、`SHA256SUMS.txt`）。macOS 与 Windows 均已接入，检查更新不再因为 API 限流就报「不可达」。
- **新增 ghfast.top 下载镜像**：更新包直连 GitHub 失败时重试镜像；镜像只作为传输通道，`SHA256SUMS.txt` 始终只从 GitHub 直连获取，镜像下载若无法用 GitHub 的校验和验证会被拒绝安装，避免第三方镜像同时伪造更新包和校验文件。
- **修复回退被超时饿死**：原先 API 请求与网页回退共用同一个超时，API 卡住时回退拿到的是已过期的 context，根本不会执行——而这正是回退要解决的场景。现在每次尝试各有独立预算：版本检查 2s + 3s，发布信息 8s + 12s。
- **版本检查缓存改名**为 `orbit-latest-version`，不再与旧的 `warpscout-latest-version` 缓存混用。
- **修复网页回退时下载日志显示 0.0 MB**：资产大小未知时不再打印误导性的 0.0 MB。
- **新增测试**：`parseReleaseTagFromURL`、`parseExpandedAssetsHTML` 以及「镜像下载必须能校验」规则。

### 对应提交

- `0a5585f` fix(updater): fall back to GitHub web redirects when API returns 403 and scope version cache
- `e678245` feat(updater): add ghfast.top fallback mirror for release downloads and checksums
- `7964913` fix(updater): keep web fallback alive after API timeouts and stop trusting mirror checksums

### 与上一版的区别

v1.0.2 在 GitHub API 被限流或不可达时，检查更新会直接失败；v1.0.3 增加了网页回退与下载镜像，并修正了回退超时与镜像校验问题。

---

## v1.0.2（2026-12-31）

**推荐度：推荐所有 Windows 用户升级（自动更新行为修复）；macOS 用户与 v1.0.1 一致。**

### 修改内容

- **修复 Windows 自动安装不启动**：后台静默检查发现新版本时，原先在 `u.sync` 回调内直接调用 `startUpdate()`；此时 `updBusy` 仍为 `true`，自动下载安装会被自身忙碌锁拦截，导致「自动下载并安装更新」开关实际无效。现在改为在回调返回后再排队启动下载安装。
- **修复自动更新开关联动**：关闭「自动检查更新」时同步关闭「自动下载并安装更新」，避免界面显示已关闭但下次启动仍会静默安装。

### 对应提交

- `ebbb34e` fix(windows): make auto-install actually start and respect check toggle

### 与上一版的区别

v1.0.1 加入了 Windows 自动更新开关，但开启「自动安装」后实际上不会触发安装；v1.0.2 才让该功能真正生效。

---

## v1.0.1（2026-12-31）

**推荐度：推荐所有用户升级（移除 Gemini 检测 + macOS 设置页去重 + 更新器修复）。**

### 修改内容

- **移除 Gemini 连通性检测**：删除 CLI `orbit check-ai [--json]`、macOS 概览页 Gemini 徽章、Windows 首页 Gemini 徽章及对应文档（`aicheck.go`、`aicheck_test.go`、相关 UI 代码与 README/docs）。该探测依赖 Cloudflare/Google 外部端点，结论只能作为参考，现统一以实际浏览体验与网站分流日志为准。
- **macOS 自动更新增强**：新增「启动后及每 24 小时自动检查更新」「自动下载并安装更新」两个设置开关（默认开启自动检查、关闭自动安装）；静默检查不再覆盖界面状态，发现新版本且空闲时自动下载安装。
- **macOS 更新器修复**：修复下载进度 delegate 回调、关闭会话与替换应用的顺序、临时安装脚本清理；安装前先完整停止当前会话，避免重复执行退出清理。
- **macOS 设置页去重**：移除与概览页/节点页/分流规则页重复的 Connection、Routing、TUN、Traffic routing 控件，只保留各页独有设置；删除节点页未使用的协议说明列表，并修正规则页文案。
- **Windows 自动更新开关**：新增「自动检查更新」「自动下载并安装更新」开关及「关于」页自动更新状态显示；启动后 5 秒、每 24 小时静默检查 GitHub Releases。*（注意：此版的自动安装触发存在 `updBusy` 自锁问题，已在 v1.0.2 修复。）*

### 对应提交

- `9301f8d` fix(updater): fix progress delegate, shutdown ordering, and temp script cleanup
- `8131f88` feat(macos): add auto-check and auto-install update toggles
- `cd54811` chore: remove Gemini reachability check from CLI, macOS, Windows, and docs
- `ea7b72d` refactor(macos): deduplicate Settings controls and remove dead protocol list
- `2b49df1` feat(windows): add auto-check and auto-install update toggles

### 与上一版的区别

v1.0.1 清理了误报率较高的 Gemini 检测，并让 macOS/Windows 都能自动检查更新；Windows 自动安装请升级到 v1.0.2 使用。

---

## v1.0.0（2026-12-31）

**推荐度：Orbit 1.0 基线版本（若需要 v1.0.1+ 的自动更新与设置简化，请升级）。**

### 修改内容

- **新增 GitHub Releases 更新检查与一键自动更新**：macOS 应用可检查最新 Release、下载对应 macOS universal ZIP、校验 `SHA256SUMS.txt`、替换应用并重启；Windows 端提供检查更新与一键更新。
- **CI 与测试隔离**：测试隔离 `XDG_CONFIG_HOME`，macOS swiftc 参数与 CI 对齐，确保 Release 构建可重复。
- **项目迁移与发布流水线**：迁移 Orbit 项目，加入 CI（Go vet/test、Linux/Windows/macOS 构建、Swift 类型检查）、Release 工作流（macOS universal DMG/ZIP/CLI + Windows x64 EXE/ZIP + SHA256SUMS）、Issue/PR 模板与 OSS 标准文件。
- **文档更新**：README 突出双层出口、Antigravity 预设与订阅能力。
- 内置 mihomo `v1.19.34` 与规则数据，首次连接无需额外下载内核。

### 对应提交

- `f81afca` chore: migrate Orbit project with CI, release workflows, and OSS standards
- `e384e2c` docs: highlight 2-layer exits, Antigravity preset, and subscriptions in README
- `9e1e2f6` feat: add GitHub Release update check and one-click auto-update
- `9f1bf9c` fix(ci): isolate XDG_CONFIG_HOME in tests and align macOS swiftc flags

### 与上一版的区别

Orbit 1.0 系列的起始发布（此前为 XEHN 1.1.66 维护线，详见 `docs/CHANGELOG.md`）。
