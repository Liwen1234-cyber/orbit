# 文档索引

> 先读哪个取决于你要做什么。**不知道从哪开始，就读 `CHANGELOG.md` 的第 1 节
> 「按症状检索」** —— 它是整份文档的地图。

---

## 我想……

### 先搞清楚代码放在哪、新文件该放哪

→ **[`STRUCTURE.md`](STRUCTURE.md)**

180 个 `.go` 文件平铺在根目录是 Go 的约束（一个目录一个包），靠命名前缀
分领域。这份文档给出前缀 → 职责对照表、平台后缀规则、子目录职责，以及
新增文件该落在哪。

### 查一个「以前修过、现在又出现」的问题

→ **[`CHANGELOG.md`](CHANGELOG.md)**

第 1 节是症状 → 版本号的对照表。第 5 节列了**反复被误报、其实不是缺陷**的现象，
先看那里，能省掉一轮白工。

### 改代码前先搞懂为什么这么写

→ **[`ENGINEERING-NOTES.md`](ENGINEERING-NOTES.md)**

最该读的三节：

| 节 | 内容 |
|---|---|
| 1 | 内存与句柄 —— 为什么轮询路径里禁止 `new http.Client{}` |
| 2 | DNS —— 三层结构、什么算泄漏、什么不算 |
| 4 | 系统代理生命周期 + **4.4 清理清单**（哪条退出路径撤哪一层）+ **4.5 wintun 网卡** |

### 需要一份可回滚的性能参照点

→ **[`BASELINE.md`](BASELINE.md)**

1.1.35 的完整快照：提交、哈希、句柄/内存/CPU 基线、已知限制。
**标了「已知限制」的四条不是缺陷，别修。**

### 看 macOS 现状、构建与平台边界

→ **[`MACOS-STATUS.md`](MACOS-STATUS.md)**

当前 SwiftUI 模块化结构、内置核心与 DMG 打包、系统代理/TUN 权限、
配置备份格式、分流规则与批量导入。

### 看某个版本当时怎么跟用户解释的

→ **`release-notes/RELEASE-NOTES.md`**（Orbit v1.0.0 起）与 **`release-notes/release-notes-*.md`**（旧 XEHN 线）

面向用户的措辞，含症状描述和实测数据。**1.1.37 起的独立说明止于 1.1.66**
（1.1.49 / 1.1.50 是过渡版本，没有单独写，内容并入 `CHANGELOG.md`）；
Orbit v1.0.0 起每个 Release 的变更说明统一写在 `release-notes/RELEASE-NOTES.md`，
并由 `.github/workflows/release.yml` 校验后作为 GitHub Release 正文发布：
没有对应版本的说明就不能发版。

### 找 2026-10 的架构决策依据

→ **[`history/`](history/)**

| 文件 | 内容 |
|---|---|
| `baseline-probe-1.1.4.md` / `baseline-1.1.17.md` / `baseline-1.1.21.md` | 各版本的基线图 |
| `android-audit-2026-11-25.md` / `android-fix-2026-11-28.md` | Android 排查与修复归档 |

> 2026-11-16 的性能分析报告（13 MB，26 万行自动采样数据）**不在仓库里** ——
> 它是生成物，进 git 会让每次 clone 多背 13 MB。需要时从开发者本地
> `D:\tmp\xehn-docs-archive\` 取。

`release-notes/` 是**唯一**的逐版本发布说明目录：Orbit v1.0.0 起见 `RELEASE-NOTES.md`；
旧 XEHN 线 1.0.5 → 1.1.66 全序列
（68 份，1.1.36 / 1.1.49 / 1.1.50 / 1.1.61 没有独立说明）。其中 1.0.5 → 1.1.15
是旧 XEHN Windows 编号，1.1.16 → 1.1.66 是另一条 Windows 维护线；Orbit 1.1.5 起
的 macOS/Windows 交付记录见 `CHANGELOG.md` 与 git 历史，v1.0.0 起逐版本发布说明见 `RELEASE-NOTES.md`。
`history/` 只放专题归档（baseline 基线、android 排查），不再按版本堆文件。

### 排查吞吐问题

→ **[`triage-3hop-throughput.md`](triage-3hop-throughput.md)**

三跳链路（AWG → Psiphon → 出口）的吞吐归因方法。

### 写博客 / 对外说明

→ **`blog/`**

`xehn-changelog.html`、`xehn-usage.html` 和配套截图。

---

## 文档之间的约定

1. **`CHANGELOG.md` 是唯一的历史索引。** 新版本只往这里加一节，不要在别处再建一份
   版本列表 —— 两份必然走岔。
   Orbit v1.0.0 起的面向用户发布说明写在 `release-notes/RELEASE-NOTES.md`，
   发版前必须先为对应版本补齐「修改内容」，`scripts/check-release-notes.py` 会拦截漏写的版本。
2. **改机器状态的代码，必须在 `ENGINEERING-NOTES.md` 4.4 的表里有一行。**
   包括「谁撤它」。加代码不加表 = 下一个人不知道要撤。
3. **被推翻的旧结论要标注，不要删。** 例如 9.1 里「不要用固定名字」那条，
   现在是「已推翻，别再改回去」—— 删掉的话，下一个人会照着旧逻辑再犯一次。
4. **实测数据要带取证方式。** 「ECS 是 `104.28.x.x`」比「没泄漏」有用得多，
   因为后者无法复核。

---

## 不在本仓库的文档

| 文档 | 位置 |
|---|---|
| `pitfalls.md`（逐条踩坑记录） | `D:\xehn-android\docs\` |
| Android 引擎判据 | 同上 |

Windows 客户端和 Android 引擎是**两个独立仓库**，踩坑记录统一放在 Android 那边。
