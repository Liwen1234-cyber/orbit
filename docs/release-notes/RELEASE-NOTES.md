# Orbit 发布说明（v1.0.0 起）

> 这是 Orbit 1.0 系列的**唯一逐版本发布说明索引**，同时也是 GitHub Release 正文的来源。
> 每个版本必须写清「改了什么、为什么改、建议谁升级」，否则不允许发版。
> 旧 XEHN 1.0.5 → 1.1.66 的历史见 [`CHANGELOG.md`](../CHANGELOG.md) 与
> [`release-notes-*.md`](release-notes-1.1.66.md)。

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
