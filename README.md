# Orbit

A desktop client for Cloudflare WARP: it scans for the best endpoint and routes
traffic through it with an embedded Clash (mihomo) core. Two frontends ship from
one Go engine.

- **macOS** — SwiftUI app (`macos/Sources/`, 11 Swift files), universal,
  self-signed (`build/build-macos-app.sh`, `build/package-macos-dmg.sh`).
  System-proxy or TUN capture, multi-subscription node table, v2rayN-style
  routing editor with v2rayN/Clash batch rule import, DNS/DNS-leak guards,
  ad-block toggle, Gemini reachability badge. This is the maintained target.
- **Windows** — native `lxn/walk` window plus a portable ZIP
  (`build/build-windows.ps1`, `build/build-windows.sh`).
  Kept buildable; no longer the focus.

The scanning engine comes from [`vernette/warpscout`](https://github.com/vernette/warpscout);
the orchestration layer and both frontends live here. Where files sit and where
new code belongs: **[docs/STRUCTURE.md](docs/STRUCTURE.md)**.

**Download:** [latest release](https://github.com/Liwen1234-cyber/orbit/releases/latest)
— macOS: `Orbit-<ver>-macos-universal.dmg` (or `.zip`); Windows: unzip
`Orbit-<ver>-windows-amd64.zip` and double-click `Orbit.exe`. Neither carries an
account: the first connect registers a fresh WARP device for that machine.

[![CI](https://github.com/Liwen1234-cyber/orbit/actions/workflows/ci.yml/badge.svg)](https://github.com/Liwen1234-cyber/orbit/actions/workflows/ci.yml)
[![Release](https://github.com/Liwen1234-cyber/orbit/actions/workflows/release.yml/badge.svg)](https://github.com/Liwen1234-cyber/orbit/actions/workflows/release.yml)
[![License: MIT](https://img.shields.io/badge/License-MIT-blue.svg)](LICENSE)

See also: **[CONTRIBUTING.md](CONTRIBUTING.md)** · **[SECURITY.md](SECURITY.md)** · **[THIRD_PARTY_NOTICES.md](THIRD_PARTY_NOTICES.md)**

## Highlights

- **2-Layer Chained Connection (Residential-style Exit IP / 双层链式出口)** — Pair a fast base tunnel (AmneziaWG / WireGuard / MASQUE) with a second-hop exit (VPN Gate OpenVPN relays, Psiphon, or WARP-in-WARP) to obtain cleaner residential/ISP-attributed exit IPs. Just pick **1-layer** or **2-layer** and your target region; Orbit automatically ranks protocols by latency and falls back on failure.
- **Stable Antigravity Connection Out of the Box (免 TUN 稳定直连 Antigravity)** — Built-in **Antigravity** routing preset (domains, sidecar/helper processes, and tunneled DNS) keeps Antigravity connected reliably under regular **system-proxy mode** — no TUN mode or manual rule setup required.
- **Bring Your Own Subscriptions (支持自建/第三方订阅)** — Import multiple Clash / URI / base64 subscriptions, measure latency, filter by region, and **hot-switch nodes seamlessly** inside the active subscription without disconnecting or resetting system proxy/DNS. Direct subscription sessions stay connected until you click Disconnect (like v2rayN / Clash Verge).
- **Resilient Auto-Reconnect & Periodic Watchdog (断线自动重连与定时巡检)** — Unexpected drops automatically retry with stepped backoff and node/protocol rotation (up to 5 attempts). An optional **periodic reconnect check** toggle re-checks every 60 seconds and recovers failed sessions automatically until you manually disconnect.
- **Built-in Gemini Check & Live Routing Logs** — One-click Gemini reachability verification (using Cloudflare trace + Google API response) plus per-connection `DIRECT` / `PROXY` / `REJECT` routing logs with category filtering.

## What it does

| capability                          | status |
|-------------------------------------|--------|
| WARP endpoint scan (2-phase probe + tunnel verify) | ✅ reused from warpscout |
| Account register / rotate           | ✅ reused from warpscout |
| AmneziaWG (AWG) core                 | ✅ `amneziawg-go` userspace (scan) + mihomo `amnezia-wg-option` (routing) |
| WireGuard                           | ✅ mihomo `type: wireguard` |
| MASQUE / MASQUE-H2                  | ✅ mihomo `type: masque` + `network: h2` |
| WARP-in-WARP (nested)               | ✅ mihomo `dialer-proxy` chains |
| VPN Gate OpenVPN exit                | ✅ cached/ranked volunteer relays; `connect --openvpn` |
| Psiphon exit (V1, base + Psiphon)   | ✅ `psiphon.exe` sidecar over a localhost SOCKS; `connect --psiphon` |
| Exit IP / latency / country display | ✅ live probe via mixed-port + cached scan meta |
| Scan-result + account cache (TTL)   | ✅ `internal/cache` (6h TTL, JSON, survives reload) |
| System-proxy mode (default)         | ✅ WinINET registry + `InternetSetOption` notify |
| TUN global mode (optional)          | ✅ mihomo `tun:` block (needs admin; wintun is embedded) |
| Native GUI (double-click portable)    | ✅ sidebar shell — Home/Settings/About/Logs, light+dark theme, 中文/English |
| Licence notice + remote control       | ✅ startup notice; per-install control code checked against the published `control.json` |
| Portable ZIP, core separated        | ✅ `build/build-windows.ps1` / `build/build-windows.sh` → v2rayN-style layout |
| Core one-click download/update      | ✅ GitHub releases auto-provision |
| macOS universal SwiftUI `.app` + Go engine | ✅ `build/build-macos-app.sh`, self-signed, ships as DMG |
| macOS system proxy integration     | ✅ per-service HTTP/HTTPS/SOCKS with one-time admin approval, keychain-cached, ownership-safe restore |
| macOS TUN global routing            | ✅ mihomo utun + privileged route/DNS setup; not an Apple Network Extension |
| Multiple subscriptions + measured node table | ✅ multi-source import, scheduled refresh, persistent cache, delay sort, per-node test and selection |
| Custom routing rules                | ✅ ordered Mihomo rules, v2rayN-style OR alternatives and AND network/process filters, regex/domain/geosite/geoip/CIDR/port matchers, validated against the core before each connect; direct-domain DNS pinning and opt-in ad blocking (`--block-ads`) |
| Configuration backup                | ✅ versioned JSON (`xehn-configuration` v1) import/export for preferences and routing profiles, interchangeable between macOS and Windows; account credentials stay local |
| Website connection log              | ✅ per-connection **DIRECT / PROXY / REJECT** view (直连 / 代理 / 拦截 on Windows) in both GUIs, parsed from mihomo's info log with destination, outbound and matched rule |
| Gemini reachability check           | ✅ `orbit check-ai [--json]` + macOS dashboard badge: exit-region and Google API error diagnosis for the live session; browser confirmation still final |

## Quick start (portable, v2rayN style)

```powershell
# 1. unzip anywhere writable
# 2. double-click orbit.exe  →  native window opens (Proton style)
# 3. click 连接 — first run auto-registers a WARP account + scans
```

ZIP layout (`build/build-windows.*` assembles it, from a fresh staging tree that
never contains `warpscout-account.json`, state, settings, caches or logs):

```
Orbit\
├── orbit.exe             ← the only program file: double-click opens the GUI;
│                           arguments run the CLI in the calling terminal
├── core\
│   ├── mihomo.exe        ← the Clash core — replace this file to update it
│   ├── psiphon.exe       ← optional: Psiphon exit sidecar (GPL-3.0)
│   ├── client.config     ← optional: official Psiphon credentials (needed with psiphon.exe)
│   ├── server_list.dat   ← optional: initial Psiphon server list
│   ├── geosite.dat       ← geo data: needed by the "bypass mainland" preset
│   └── geoip.metadb      ← geo data: same; missing files are downloaded on first use
└── README.txt
```

The staging tree never contains `warpscout-account.json`, state, settings, caches
or logs: a new device has no credentials, so its first connect/scan registers a
new WARP account there. Do not copy an old `warpscout-account.json` along with
the program unless you intend to reuse that device identity.

The executable auto-anchors `WARP_CLIENT_HOME` to its own folder (portable
mode), so account, cache, state, config and logs all stay next to the exe —
delete the folder and everything is gone.

### Updating the core later (核心分离)

The GUI never embeds mihomo; it manages `core\mihomo.exe` as a plain file:

- **One click**: dashboard → 「更新核心」 downloads the latest
  `mihomo-windows-amd64` release.
- **Manual**: drop any mihomo build into `core\mihomo.exe` — no rebuild, no
  version lock. `orbit.exe` also accepts `-core PATH` to point elsewhere.

### The GUI

`orbit.exe gui` (or a bare double-click) opens a
**native Windows window** — self-drawn on [`lxn/walk`](https://github.com/lxn/walk)
(a single `CustomWidgetPixels` canvas; no browser, no webview, no runtime UI
dependency). The layout is a 1080x700 grid scaled by the display DPI, so it
stays sharp from 100% to 250% Windows scaling.

A left rail switches between four pages, and the header carries the two
appearance switches (theme, language) so neither needs a trip to settings:

| page | contents |
|---|---|
| **Home** | connect/disconnect circle with the session clock, current exit (flag, colo, latency, up/down), protocol selector with live core-capability state, selected node detail + live throughput chart |
| **Settings** | one page, four cards: capture (system proxy or VPN/TUN, local proxy port, LAN access, API port, address family with protocol gating, MTU), routing (proxy mode, default node, split tunnelling, domain lists, geo split), startup/behaviour (autostart, auto-connect, rescan, auto-repair, remember page, timeout), DNS & exit (presets, no-DNS, Psiphon + region) |
| **About** | versions, data/core paths, licences, client and core updates |
| **Logs** | run log (level-tagged console), connection history (the connect pipeline's own steps), website split view (per connection: DIRECT / PROXY / REJECT + destination, outbound and rule), diagnostics (copyable) |

Theme: **light (default)**, dark, or follow the system — switched live, title
bar included. Language: **中文 (default)** or English; every string goes through
one table, so a missing translation falls back to Chinese instead of showing a
key.

#### Screenshots

**Home** — the connect circle with the session clock, the live exit (flag,
colo, latency, throughput) and the protocol picker:

![Home](docs/screenshots/01-home.png)

**Settings** — one scrollable page: capture (system proxy or VPN/TUN, local
port, LAN access, API port, address family, MTU) and routing (preset, default
node, direct/proxy domain lists):

![Settings — capture and routing](docs/screenshots/02-settings-capture.png)

…then startup/behaviour (autostart, auto-connect, rescan, auto-repair,
timeout) and DNS & exit:

![Settings — behaviour and DNS](docs/screenshots/03-settings-behaviour.png)

**Logs** — runtime log, connection history, website split view and copyable diagnostics:

![Logs](docs/screenshots/04-logs.png)

The About page follows the same grid — this build, its licences, updates, the
remote-control code, and one card of GitHub links — and is described in
[Licence notice and remote control](#licence-notice-and-remote-control) below.

The same window in English (the language pill lives in the Home header, so it
never needs a trip to settings):

![English UI](docs/screenshots/05-logs-en.png)

Preferences live in `settings.json` next to the exe (portable layout) and are
applied to the engine on connect: proxy mode and the domain lists become mihomo
rules, per-app split becomes `PROCESS-NAME` rules, and DNS / MTU / address
family go into the rendered config. The region split is offered only when the
core's `geosite.dat` / `geoip.metadb` are already present — mihomo tries to
download them as soon as a `GEOSITE` rule appears and refuses the whole config
when it cannot, so the switch stays off rather than producing a config that
cannot start.

The GUI runs the exact same code path as the CLI
(`defaultConnectOptions` → `runConnectCmd`), so behaviour cannot drift.

### Licence notice and remote control

Every launch opens with the licence reminder this project asks its builds to
carry — **本软件开源免费，仅供学习交流使用，禁止售卖！** — and the same
sentence stays at the foot of the About page, so it is still there after the
notice has been dismissed. The About page itself points at nothing local: every
row and button opens a GitHub address (project page, releases, issues, notices,
licence text, core source), because a path on this disk is useless to anyone
reading the page on another machine.

Each install also carries a **control code** (`XXXX-XXXX-XXXX-XXXX`, shown and
copyable on About), derived from the machine's Windows identity — so deleting
`settings.json` does not mint a fresh one. The client reads
[`control.json`](https://github.com/hezhanleiok/xehn/blob/main/control.json)
from the default branch at startup and every 15 minutes:

```json
{
  "stop_all": false,
  "stopped_codes": ["ABCD-EFGH-JKMN-PQRS"],
  "message": ""
}
```

A listed code — or `stop_all` — stops that client: it refuses to connect, tears
down a session that is already up, and says why on screen. `message` replaces
the default sentence. The check is deliberately **fail-open**: an unreachable
list keeps the previous verdict, so an offline laptop or a blocked GitHub never
bricks a legitimate install, while the verdict is cached in `control-state.json`
so a restart cannot quietly put a stopped client back into service.

### Updating

The About page checks `/releases/latest`; when a newer release exists its button
becomes **Update to vX**. One click downloads the portable ZIP, checks that the
program inside is a real PE image of plausible size, swaps it in place and
restarts. The running image is renamed aside rather than overwritten — Windows
forbids the latter — so a failed swap rolls back and leaves the current build
working; the backup is cleared on the next start.

### Tray

Closing the window parks the client in the system tray instead of quitting — the
tunnel and the system proxy stay up, which is the point of a VPN client.
Left-click the tray icon to bring the window back, right-click for **Exit**.
Launching the exe again raises the existing window rather than starting a second
client, and the settings page's scrollbar can be dragged (it was wheel-only).

## Architecture

Go needs one package per directory, so the engine is a single `package main`
with 180 files in one folder, grouped by **name prefix** instead of
subdirectories: `gui_*` is the Windows window, `sub*` the subscription pipeline,
`dns*` the resolver work, `connect*` the session lifecycle, and `*_windows.go` /
`*_other.go` mark the platform split. The full map — including which prefix owns
what and where new files belong — is [docs/STRUCTURE.md](docs/STRUCTURE.md).

```
xehn/
├── *.go              engine + both frontends' shared code (see STRUCTURE.md)
├── internal/core     core process, config validation, geo data, system proxy
├── internal/cache    account + scan cache (6h TTL)
├── macos/            modular SwiftUI app (macos/Sources/) + icon generator
├── build/            macOS build and DMG packaging scripts
├── tools/            mklogo, vpnpool, diagnose
├── docs/             all documentation; index at docs/README.md
├── dist/             build output (git-ignored)
└── third_party/      vendored sources (walk, …)
```

## The two "cores" the client introduces

1. **AWG core** — `amneziawg-go` (already a warpscout dependency). It is the
   userspace AmneziaWG implementation used both for *scanning* (the tunnel that
   verifies an endpoint really exits where it claims) and as the basis the
   mihomo proxy renders into.
2. **Clash core** — mihomo (MetaCubeX/mihomo), run as a **sidecar binary**. This
   is the same pattern every mature Clash GUI (Clash Verge, FlClash, …) uses:
   the client writes a full `config.yaml`, spawns the core, controls it over
   the `external-controller` REST API, and points the OS at its mixed port.
   mihomo natively speaks `wireguard` (+ `amnezia-wg-option`), `masque`
   (+ `network: h2`) and `dialer-proxy` chains, so a single embedded core
   covers all four protocols + WARP-in-WARP for routing.

## Build (macOS)

```bash
cd xehn
export PATH="/opt/homebrew/opt/go/bin:$PATH"
ORBIT_VERSION=1.1.16 ./build/build-macos-app.sh      # → dist/macos/Orbit.app
ORBIT_VERSION=1.1.16 ./build/package-macos-dmg.sh    # → .dmg + .zip + SHA256SUMS.txt
```

The build bundles the mihomo core and geo data by default; see
[docs/MACOS-STATUS.md](docs/MACOS-STATUS.md) for the override variables and
current packaging status. The app is signed with the local
`XEHN Local Signing` identity and is **not notarized**, so the first launch after
a fresh download needs right-click → Open.

## Build (Windows portable)

Requires Go 1.26+ (module targets 1.26.3). On networks where
`proxy.golang.org` is unreachable, point Go at a mirror:

```powershell
$env:GOMODCACHE='E:\xiaohe\xhwarp\.gomod'
$env:GOCACHE='E:\xiaohe\xhwarp\.gocache'
$env:GOPATH='E:\xiaohe\xhwarp\.gopath'
$env:GOPROXY='https://goproxy.cn,direct'

# one program file: double-click opens the GUI, arguments run the CLI
go build -trimpath -ldflags "-s -w -H windowsgui -X main.version=1.0 -X main.windowsGUIBuild=1" -o orbit.exe .

# everything above + the portable ZIP in dist\ (the supported release path):
.\build\build-windows.ps1 -Version 1.1.16
# or from Git Bash / macOS / Linux:
ORBIT_VERSION=1.1.16 ./build/build-windows.sh
```

The native window links a Win32 manifest (comctl32 v6) embedded into
`rsrc_windows_amd64.syso` — without it `lxn/walk` fails at startup with
`TTM_ADDTOOL failed`. `pack.ps1` regenerates the `.syso` from `app.manifest`
using `akavel/rsrc` (install once with `go install github.com/akavel/rsrc@latest`).
The supported release path is `build/build-windows.ps1` or
`build/build-windows.sh`, which bundle mihomo v1.19.34 and geo data into
`dist/windows/core/`, inject `BundledCoreVersion`, and write `SHA256SUMS.txt`;
`pack.ps1` is the older staging script and assumes `core\mihomo.exe` is already
present.

`-H windowsgui` strips the console subsystem flag, so a double-click never
flashes a terminal window. The same binary still serves the CLI: with a
subcommand it attaches to the caller's console and reopens its standard
streams. With no console attached the GUI redirects all output (its own and the
mihomo core's) to `orbit.log` next to the exe. Because Windows does not
wait for a GUI-subsystem process, `cmd` returns to its prompt immediately while
register/connect keep running in the background; their output stays attached to
that terminal.

## Usage

```powershell
# 0. no arguments at all → the native GUI window (double-click equivalent)
orbit.exe
orbit.exe gui      # force the native window

# 1. register a WARP account
orbit register

# 2. connect — scans (cached 6h), picks best endpoint, starts core, sets proxy
orbit connect -p awg
orbit connect -p wg
orbit connect -p masque
orbit connect -p masque-h2
orbit connect --tun            # TUN global mode (needs admin)
orbit connect --scan-now       # force re-scan, ignore cache
orbit connect -p awg --psiphon # base protocol + Psiphon exit (final IP = Psiphon)
orbit check-ai                 # diagnose Gemini reachability of the live session
orbit check-ai --json          # machine-readable report (used by the macOS badge)

# 3. show current exit IP / latency / country
orbit status

# 4. list cached endpoints
orbit list
orbit list -p wg

# 5. disconnect — stops core, restores prior system-proxy state
orbit disconnect

# raw engine commands (from warpscout) still work:
orbit scan -best -p awg
orbit scan -conf - -conf-type mihomo -p awg
```

### Portable / custom home

When `WARP_CLIENT_HOME` is unset, the client auto-anchors its home to the
executable's folder (if writable — e.g. the extracted ZIP) and falls back to
`%APPDATA%\orbit` otherwise. Set the variable explicitly to pin it:

```powershell
$env:WARP_CLIENT_HOME='D:\warp-portable'
orbit connect
```

### Psiphon exit (V1)

Psiphon is an **exit**, not a fifth protocol. `connect --psiphon` brings the base
protocol (WG / AWG / MASQUE) up first, points Psiphon's upstream at that localhost
SOCKS, and makes Psiphon the final egress — so the public exit IP becomes
Psiphon's. The session is a composition: `status` shows e.g. `session=AWG-Psiphon`,
while `state.Proto` stays the base protocol (`awg`) and the switch lives in
`psiphon_mode`.

Assets — both required; `connect --psiphon` fails fast with a clear message if
either is missing:

| asset | default location | override |
|---|---|---|
| Psiphon executable | `core\psiphon.exe` | `--psiphon-exe` flag, else `PSIPHON_EXE` env |
| official client config | `core\client.config`, then `core\psiphon.config` | `PSIPHON_CONFIG` env |

The client config carries the `SponsorId` / `PropagationChannelId` /
`RemoteServerListURLs` / `ObfuscatedServerListRootURLs` and their signature keys
— without it Psiphon discovers zero servers and never builds a tunnel. A
`server_list.dat` next to it is used as the initial server list.

```powershell
orbit connect -p awg --psiphon
orbit status            # session=AWG-Psiphon  endpoint=…  exit=<Psiphon exit IP>
```

`psiphon-tunnel-core` is **GPL-3.0**. It ships as a separate `psiphon.exe`
process driven over a localhost SOCKS and is never linked into this binary.
`pack.ps1` bundles `psiphon.exe` / `client.config` / `server_list.dat` into
`core\` when present (or when passed via `-PsiphonExePath` /
`-PsiphonConfigPath`).

Because the ZIP ships GPL-3.0 binaries (mihomo too), the pack also carries the
license text and the obligations inventory: see
[`THIRD_PARTY_NOTICES.md`](THIRD_PARTY_NOTICES.md) and
`licenses/GPL-3.0.txt` in the ZIP. **Legal review is required before public
distribution** — that file is an engineering inventory, not a legal conclusion.

### TUN mode

`--tun` adds a `tun:` block to the mihomo config and routes all traffic through
a virtual interface instead of the system proxy. Requirements:

- Run the client as **administrator** (elevated). The mihomo build this client
  ships embeds wintun, so no extra `wintun.dll` is required.

## Tests

```powershell
go test ./...          # hermetic suite

# + real-core integration test (renders configs for all 4 protocols, boots a
#   real mihomo, asserts controller + proxy registration + mixed-port):
$env:WARP_TEST_MIHOMO='path\to\mihomo.exe'
go test -v -run TestMihomoAcceptsRenderedConfig .
```

`internal/cache` — put/get round-trip, TTL expiry, reload survival, corrupt-file
recovery. `internal/core` — config validation, atomic write, readiness timeout.
`package main` — cached-scan round-trip, state persistence, `list`/`status`
clean degradation, endpoint ranking tie-breaks, portable-home override, and
(with `WARP_TEST_MIHOMO`) the live core integration across `awg` / `wg` /
`masque` / `masque-h2`.
