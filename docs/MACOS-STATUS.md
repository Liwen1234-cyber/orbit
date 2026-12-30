# macOS desktop app status

Orbit ships a native SwiftUI macOS frontend built from `macos/Sources/` (11 Swift
files) on top of the shared Go engine. The universal `.app` and DMG/zip are built
and self-signed on macOS; the bundle is **not** Developer ID signed or notarized,
so a fresh download needs right-click → Open on first launch.

## What is included

- **A modular SwiftUI desktop app** in `macos/Sources/` (`App/`, `Models/`,
  `Services/`, `Views/`): connect/disconnect, a menu-bar controller with live
  traffic rates, unified exit mode across pages, hop badge and topology summary,
  multiple subscription profiles, a measured/sortable node table, per-node tests,
  WARP/VPN Gate chaining, routing presets and a v2rayN-style editable rule table
  (remark, match type, condition, outbound, enable/disable, duplicate and ordering),
  opt-in ad/tracker blocking, batch import of v2rayN/Clash rule lines, a Gemini
  reachability badge on the dashboard, logs (run log plus a website split view
  showing each connection as DIRECT / PROXY / REJECT with destination, outbound
  and rule), versioned JSON configuration backup/restore, and settings. The
  routing and settings screens are localized to Chinese. These are Orbit-native
  implementations of desktop-client workflows also found in v2rayN; this app
  does not embed or copy v2rayN code. Backups include subscription URLs, which
  may hold provider tokens, but exclude WARP account credentials, the admin
  password, logs, and active session state.
- **A universal `.app` packaging script** at `build/build-macos-app.sh`. It
  builds arm64 and amd64 Go engines and SwiftUI launchers, combines each pair
  into universal executables, bundles them in `Orbit.app`, creates the app icon,
  and signs the bundle with the local `XEHN Local Signing` identity.
  `build/package-macos-dmg.sh` produces `Orbit-<ver>-macos-universal.dmg`,
  the matching `.zip`, and `SHA256SUMS.txt`. By default the build bundles the
  mihomo core (v1.19.34) and `geosite.dat` / `geoip.metadb` into
  `Contents/Helpers/core` (override with `ORBIT_BUNDLE_CORE=0`,
  `ORBIT_CORE_VERSION`, `ORBIT_CORE_CACHE`); they are copied into
  `~/Library/Application Support/Orbit/core` on first connect, so a fresh install
  does not need to reach GitHub. An existing `~/Library/Application Support/XEHN`
  directory is migrated once so a rename does not read as a fresh install.
- **macOS system-proxy management** in the app. Once the Go engine has verified
  the tunnel, Orbit can configure HTTP, HTTPS, and SOCKS proxies for enabled
  macOS network services. `networksetup` changes are authorized by the native
  macOS administrator prompt. Existing enabled proxies, configured non-local
  proxy servers, PAC settings, and proxy auto-discovery are refused rather than
  silently replaced. It records disabled proxy targets before changing them.
  On disconnect or app recovery, Orbit restores those targets only for entries
  that still point to its exact localhost address and port; user-edited entries
  are left alone. The app also checks that the recorded core PID still owns the
  local listener at startup and while connected, restoring owned proxies if the
  listener disappears. If the detached CLI health guard is actively repairing a
  failed core, the app allows up to two minutes for it to recover before it
  disconnects and restores the proxy. Subscription providers can be refreshed
  manually or every 6, 12, or 24 hours while the app is open; node metadata is
  cached locally across launches, and a failed provider refresh retains its last
  known node list. Disconnect before quitting or restarting
  the Mac: because system proxy settings persist across sessions, a force-quit
  or reboot can leave them pointing at a stopped core until Orbit is launched
  again.
- **The existing Go/VPN Gate engine remains shared.** VPN Gate is not new here:
  the Go client fetches, parses, caches and ranks the volunteer relays, and
  chains mihomo's OpenVPN outbound behind the selected WARP base tunnel.
  `connect --openvpn --openvpn-region SG` remains available in the CLI.
- **No wholesale Rust rewrite.** Keeping the existing Go engine avoids
  replacing mature protocol and relay logic just to add a macOS frontend.

## Build the app

Run on macOS 13 or newer with Xcode Command Line Tools and the Go version
required by `go.mod` (on this Mac, Go lives in `/opt/homebrew/opt/go/bin`):

```sh
export PATH="/opt/homebrew/opt/go/bin:$PATH"
ORBIT_VERSION=1.1.16 ./build/build-macos-app.sh
ORBIT_VERSION=1.1.16 ./build/package-macos-dmg.sh
```

The app build produces `dist/macos/Orbit.app`; the packaging script produces
`dist/macos/Orbit-<ver>-macos-universal.dmg`, `.zip`, and `SHA256SUMS.txt`. The
A CLI-only build is still available with `./build/build-macos-cli.sh` and is
useful for diagnostics or manual proxy use. Example:

```sh
./dist/macos/orbit-darwin-arm64 connect --openvpn --openvpn-region SG --no-proxy
```

## Configuration backup

Open **Settings → Configuration backup** to export or replace the macOS app's
preferences as versioned JSON (`xehn-configuration` v1). The same format is
implemented by `backup.go` in the Go engine and by the Windows GUI, so a backup
can be moved between macOS and Windows. Import validates the entire file before
changing anything and is disabled during a live session. It includes subscription
URLs (which may contain tokens), WARP protocol and routing preferences, custom
rules, node filter, and the ad-block toggle. It deliberately excludes the WARP
account identity, Keychain password, logs, downloaded core, and live session.
Store the JSON as a secret; this backup format is for Orbit preferences, not a
v2rayN profile.

## Routing rules

The rule table follows v2rayN's ordered rule-object behavior for the fields
Orbit can map to Mihomo: domain/regex/GeoSite/GeoIP/IP/port matchers,
comma-separated alternatives, optional TCP/UDP, protocol and process filters, outbound
(proxy/direct/block), remark, and enable state. Alternatives inside one matcher
are ORed; network/protocol/process filters combine with that matcher using AND.
Rows run top to bottom and the first match wins. You can edit saved rows, add or
duplicate rows, and change their order. A v2rayN entry that uses more than one
matcher category (for example, both domain and IP lists) can be represented by
adjacent Orbit rows with the same outbound and shared filters; they retain the
same effective OR behavior without widening the match. The renderer preserves
compound conditions as Mihomo logical rules. Process matching enables Mihomo's
process lookup. Rows run after protected
LAN/DNS/QUIC guards and before the selected preset's built-in split; global mode
also evaluates user exceptions before its proxy fallback. Direct mode bypasses
the routing engine. **Batch import** in the rule editor accepts pasted v2rayN
(`domain:`, `full:`, `keyword:`, `regexp:`, `geosite:`, `geoip:`) and Clash
(`DOMAIN-SUFFIX,example.com,DIRECT`, `IP-CIDR,...`, `DST-PORT,...`) lines,
skipping comments, duplicates and invalid rows; a segment picker chooses the
default outbound for lines without an action. User-declared DIRECT domains are
also pinned to the domestic DoH resolver in `nameserver-policy`, so their names
resolve locally even when the matching category would otherwise go through the
tunnel. The optional ad-block
switch inserts `GEOSITE,category-ads-all,REJECT` between user rules and the
preset categories: a user DIRECT row can exempt a false positive, and no preset
category can proxy an ad domain back in. Xray-specific inbound tags, outbound
aliases, and rule-set providers are not exposed because they do not map one-to-one
to Orbit's single WARP exit and Mihomo inbounds; this is an explicit compatibility
boundary, not a silent claim of complete v2rayN profile compatibility.

## Gemini reachability check

The dashboard badge and `orbit check-ai [--json]` probe the live session through
its mixed port. Cloudflare's `/cdn-cgi/trace` exit region (`CN`/`HK`/`MO`/`RU`/
`BY`/`IR`/`KP`/`CU`/`SY` ⇒ unsupported; `speed.cloudflare.com/meta` answered 403
on some exits, so the trace endpoint replaced it) and the Google Generative
Language API's error message drive the verdict; `gemini.google.com`'s HTTP
status is informational only because restricted regions can receive HTTP 200
and the refusal is rendered client-side. A clean verdict means "no region
restriction detected", not a guarantee — final confirmation is still opening
`gemini.google.com` in a browser.

## Important limits

- The app offers two mutually exclusive routing modes. **System-proxy mode**
  uses macOS HTTP/HTTPS/SOCKS settings, so applications that ignore those
  settings are not routed. **TUN mode** uses mihomo's utun interface and
  privileged route/DNS setup to cover IP traffic; it requires administrator
  authorization and is not an Apple Packet Tunnel Network Extension. Both modes
  need real-Mac testing across connect, disconnect, sleep/wake, and failure
  recovery. Network Extension entitlements are not included.
- Proxy changes require an administrator approval prompt. If an existing proxy,
  PAC URL, or auto-discovery configuration is present, Orbit refuses to take it
  over. Turn that configuration off yourself, or disable the app's system-proxy
  option and configure an individual application manually.
- VPN Gate is a public volunteer relay network. Region choice is best-effort;
  relays can be offline or slow, and operators are not vetted. Do not send
  sensitive traffic through a relay you do not trust.
- User state, account credentials, and the downloaded core are kept in
  `~/Library/Application Support/Orbit`, not inside the signed app bundle.
- The self-signed bundle is **not notarized**: first launch after a fresh
  download needs right-click → Open.

## Still required before calling this production-ready

1. Exercise first launch, WARP registration, VPN Gate selection, proxy grant,
   proxy refusal/rollback, disconnect, repeated connect, crash recovery, user
   edits during a session, network-service changes, and sleep/wake on real Macs.
2. Validate TUN mode's administrator flow, route/DNS restoration, local-network
   bypass, sleep/wake behavior, and crash recovery on real Macs. If distribution
   later requires Apple's VPN approval UX or sandboxed routing, evaluate a
   Network Extension Packet Tunnel separately; it is not what the current TUN
   implementation uses.
3. Add Developer ID signing, hardened runtime, notarization, upgrade/uninstall
   behavior, and privacy text before public distribution.
