#!/usr/bin/env bash
# Build a universal macOS .app containing a SwiftUI frontend and the Go engine.
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
OUT="${1:-$ROOT/dist/macos}"
if [[ "$OUT" != /* ]]; then OUT="$PWD/$OUT"; fi
APP="$OUT/Orbit.app"
STAGE="$OUT/.Orbit.app.staging.$$"
BACKUP="$OUT/.Orbit.app.previous.$$"

if [[ "$(uname -s)" != "Darwin" ]]; then
  echo "error: build-macos-app.sh must run on macOS with Xcode Command Line Tools installed" >&2
  exit 1
fi
for tool in go xcrun lipo codesign sips iconutil swift; do
  command -v "$tool" >/dev/null 2>&1 || { echo "error: required macOS tool not found: $tool" >&2; exit 1; }
done

mkdir -p "$OUT"
TMP="$(mktemp -d)"
cleanup() {
  rm -rf "$TMP" "$STAGE"
  if [[ -e "$BACKUP" && ! -e "$APP" ]]; then
    mv "$BACKUP" "$APP"
  else
    rm -rf "$BACKUP"
  fi
}
trap cleanup EXIT
SDK="$(xcrun --sdk macosx --show-sdk-path)"

# The core and the rule data are bundled so a fresh install never has to reach
# GitHub on its first connect. XEHN_BUNDLE_CORE=0 builds a thin app that
# downloads them at runtime instead; XEHN_CORE_CACHE keeps downloads between
# builds (they are ~20 MB per architecture plus ~13 MB of rule data).
CORE_VERSION="${ORBIT_CORE_VERSION:-${XEHN_CORE_VERSION:-v1.19.34}}"
APP_VERSION="${ORBIT_VERSION:-${XEHN_VERSION:-1.0.0}}"
CORE_CACHE="${ORBIT_CORE_CACHE:-${XEHN_CORE_CACHE:-$HOME/Library/Caches/orbit-core}}"
BUNDLE_CORE="${ORBIT_BUNDLE_CORE:-${XEHN_BUNDLE_CORE:-1}}"

# fetch downloads the first URL that answers. Mirrors come after the canonical
# URL because the release assets are small enough that direct usually wins.
fetch() {
  local dest="$1"
  shift
  local url
  for url in "$@"; do
    if curl -fsSL --connect-timeout 15 --max-time 300 -o "$dest.part" "$url"; then
      mv "$dest.part" "$dest"
      return 0
    fi
    rm -f "$dest.part"
  done
  return 1
}


for arch in arm64 amd64; do
  case "$arch" in
    arm64) swift_arch=arm64 ;;
    amd64) swift_arch=x86_64 ;;
  esac
  echo "Building Orbit engine for macOS/$arch..."
  # BundledCoreVersion keeps EnsureBinary pinned to the core actually shipped in
  # the bundle instead of defaultVersion, so a fresh install neither downloads
  # over it nor silently replaces it with an older build.
  # version is what `orbit version`, the About card and every log line reports.
  # Without it the engine says "dev", so a user cannot tell two builds apart and
  # a bug report cannot name the build it came from.
  (cd "$ROOT" && CGO_ENABLED=0 GOOS=darwin GOARCH="$arch" go build -trimpath \
    -ldflags "-X main.version=$APP_VERSION -X github.com/xhwarp/warp-client/internal/core.BundledCoreVersion=$CORE_VERSION" \
    -o "$TMP/orbit-$arch" .)
  echo "Building SwiftUI app for macOS/$swift_arch..."
  SWIFT_SOURCES=()
  while IFS= read -r src; do
    SWIFT_SOURCES+=("$src")
  done < <(find "$ROOT/macos/Sources" -name '*.swift' | sort)
  xcrun swiftc -parse-as-library -swift-version 5 -O \
    -target "$swift_arch-apple-macosx13.0" -sdk "$SDK" \
    -framework SwiftUI -framework AppKit \
    "${SWIFT_SOURCES[@]}" -o "$TMP/OrbitApp-$arch"
done

rm -rf "$STAGE"
CONTENTS="$STAGE/Contents"
mkdir -p "$CONTENTS/MacOS" "$CONTENTS/Helpers" "$CONTENTS/Resources"
# The app and the engine must never share a name modulo case: APFS is
# case-insensitive by default, so "$TMP/Orbit-$arch" silently overwrote the Go
# engine with the Swift app and Helpers/orbit shipped a second GUI copy. Every
# engine call (connect, disconnect, nodes, sub-delay) then blocked in an AppKit
# event loop instead of running the command.
lipo -create "$TMP/OrbitApp-arm64" "$TMP/OrbitApp-amd64" -output "$CONTENTS/MacOS/Orbit"
lipo -create "$TMP/orbit-arm64" "$TMP/orbit-amd64" -output "$CONTENTS/Helpers/orbit"
chmod 755 "$CONTENTS/MacOS/Orbit" "$CONTENTS/Helpers/orbit"

# Normalize the supplied brand artwork to a transparent, square 1024px app icon
# before generating the full iconset.
ICON="$TMP/Orbit-1024.png"
# Compile the generator rather than interpreting it: `swift script.swift a b`
# reaches CommandLine.arguments verbatim only in some environments (in interpret
# mode the driver's own flags show up there), and a failed icon step aborts the
# whole build under `set -e`.
xcrun swiftc -O "$ROOT/macos/make-icon.swift" -o "$TMP/make-icon"
"$TMP/make-icon" "$ROOT/assets/logo-source.png" "$ICON"
ICONSET="$TMP/Orbit.iconset"
mkdir -p "$ICONSET"
for size in 16 32 128 256 512; do
  double=$((size * 2))
  sips -z "$size" "$size" "$ICON" --out "$ICONSET/icon_${size}x${size}.png" >/dev/null
  sips -z "$double" "$double" "$ICON" --out "$ICONSET/icon_${size}x${size}@2x.png" >/dev/null
done
iconutil -c icns "$ICONSET" -o "$CONTENTS/Resources/Orbit.icns"

if [[ "$BUNDLE_CORE" == "1" ]]; then
  echo "Bundling mihomo $CORE_VERSION and rule data..."
  COREDIR="$CONTENTS/Helpers/core"
  mkdir -p "$COREDIR" "$CORE_CACHE/$CORE_VERSION" "$CORE_CACHE/geo"
  if ! command -v curl >/dev/null 2>&1 || ! command -v gunzip >/dev/null 2>&1; then
    echo "warning: curl/gunzip missing; shipping without a bundled core" >&2
  else
    core_ok=1
    for arch in arm64 amd64; do
      name="mihomo-darwin-$arch-$CORE_VERSION"
      gz="$CORE_CACHE/$CORE_VERSION/$name.gz"
      # A cached archive is reused only when it looks like a whole release: the
      # core is ~20 MB, so anything tiny is a truncated download or an HTML page.
      if [[ ! -s "$gz" ]] || [[ "$(stat -f%z "$gz" 2>/dev/null || echo 0)" -lt 10000000 ]]; then
        rm -f "$gz"
        if ! fetch "$gz" \
          "https://github.com/MetaCubeX/mihomo/releases/download/$CORE_VERSION/$name.gz" \
          "https://ghproxy.net/https://github.com/MetaCubeX/mihomo/releases/download/$CORE_VERSION/$name.gz" \
          "https://gh-proxy.com/https://github.com/MetaCubeX/mihomo/releases/download/$CORE_VERSION/$name.gz"; then
          echo "warning: cannot download $name.gz; the app will fetch its core on first connect" >&2
          core_ok=0
          break
        fi
      fi
      if ! gunzip -c "$gz" >"$TMP/$name"; then
        echo "warning: $gz is not a valid gzip archive; discarding it" >&2
        rm -f "$gz" "$TMP/$name"
        core_ok=0
        break
      fi
      chmod 755 "$TMP/$name"
    done
    if [[ "$core_ok" == "1" ]]; then
      # One universal core, matching the universal app around it.
      lipo -create "$TMP/mihomo-darwin-arm64-$CORE_VERSION" "$TMP/mihomo-darwin-amd64-$CORE_VERSION" \
        -output "$COREDIR/mihomo"
      chmod 755 "$COREDIR/mihomo"
      if ver="$("$COREDIR/mihomo" -v 2>/dev/null | head -1)"; then
        echo "Bundled core: ${ver:-unknown}"
      else
        echo "warning: bundled core is present but did not run on this machine" >&2
      fi
    fi

    for asset in geosite.dat geoip.metadb; do
      cache="$CORE_CACHE/geo/$asset"
      if [[ ! -s "$cache" ]] || [[ "$(stat -f%z "$cache" 2>/dev/null || echo 0)" -lt 524288 ]]; then
        rm -f "$cache"
        if ! fetch "$cache" \
          "https://cdn.jsdelivr.net/gh/MetaCubeX/meta-rules-dat@release/$asset" \
          "https://fastly.jsdelivr.net/gh/MetaCubeX/meta-rules-dat@release/$asset" \
          "https://ghproxy.net/https://github.com/MetaCubeX/meta-rules-dat/releases/download/latest/$asset"; then
          echo "warning: cannot download $asset; the engine will fetch it on first connect" >&2
          continue
        fi
      fi
      cp "$cache" "$COREDIR/$asset"
    done
  fi
fi

cat >"$CONTENTS/Info.plist" <<PLIST
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
  <key>CFBundleDevelopmentRegion</key><string>en</string>
  <key>CFBundleDisplayName</key><string>Orbit</string>
  <key>CFBundleExecutable</key><string>Orbit</string>
  <key>CFBundleIconFile</key><string>Orbit.icns</string>
  <key>CFBundleIdentifier</key><string>com.xehn.desktop</string>
  <key>CFBundleInfoDictionaryVersion</key><string>6.0</string>
  <key>CFBundleName</key><string>Orbit</string>
  <key>CFBundlePackageType</key><string>APPL</string>
  <key>CFBundleShortVersionString</key><string>${APP_VERSION}</string>
  <key>CFBundleVersion</key><string>1</string>
  <key>LSMinimumSystemVersion</key><string>13.0</string>
  <key>NSHighResolutionCapable</key><true/>
  <key>NSLocalNetworkUsageDescription</key><string>Orbit reaches this Mac's router, DNS server, NAS or other local devices when a request belongs on the LAN instead of inside the tunnel. Without this permission LAN checkouts and local admin pages fail while the tunnel is up.</string>
  <!-- Declaring the Bonjour types the app browses is what makes the LAN check
       work under macOS' local network privacy; without it the browse returns
       nothing even after the permission is granted. -->
  <key>NSBonjourServices</key>
  <array>
    <string>_http._tcp</string>
  </array>
  <key>NSPrincipalClass</key><string>NSApplication</string>
</dict>
</plist>
PLIST

cat >"$CONTENTS/Resources/README.txt" <<'EOF'
Orbit for macOS

This universal app contains the SwiftUI desktop interface and Orbit Go engine.
The mihomo core (universal) and its rule data ship in Contents/Helpers/core and
are copied into ~/Library/Application Support/Orbit/core on first connect, so the
first session works without reaching GitHub. Only a core that is missing there
is ever downloaded.

When enabled, Orbit configures HTTP, HTTPS and SOCKS proxy settings for enabled
macOS network services after the tunnel is verified. macOS will ask for
administrator approval. Existing proxy, PAC and proxy auto-discovery settings
are not overwritten. Each service's bypass list keeps the user's own entries and
gains the private ranges (10/8, 172.16/12, 192.168/16, 169.254/16, 100.64/10,
*.local, loopback), so the router, a NAS or a dev server is never tunnelled, and
the original list is restored on disconnect. Quitting the app from its window or
menu restores the proxy entries it still owns and stops the tunnel; only a
force-quit or a restart with the tunnel up leaves saved settings behind, and
reopening Orbit then runs recovery. If the core stops while the app is open, its
core-listener monitor restores only the proxy entries Orbit still owns.

The app declares NSLocalNetworkUsageDescription: on macOS 15 the first request
that stays on the LAN (router DNS, NAS, local admin page) asks for Local Network
access, and denying it makes those hosts unreachable while the tunnel is up.

System-proxy mode covers applications that honor macOS HTTP/SOCKS proxy
settings. Optional TUN mode uses mihomo's utun interface and privileged route
setup for IP traffic; it is not an Apple Network Extension and requires an
administrator password. Test route and DNS restoration before relying on it.
VPN Gate relays are public volunteer servers and should not be trusted with
sensitive traffic.

This local build is signed with a self-signed certificate created on this Mac and
is not notarized. A Developer ID signature and Apple notarization are required
before distributing it broadly.
EOF

/usr/libexec/PlistBuddy -c 'Print :CFBundleExecutable' "$CONTENTS/Info.plist" >/dev/null

# A stable identity keeps macOS' Local Network grant alive across rebuilds
# (build/make-signing-identity.sh creates it); ad-hoc hashing changes every time.
SIGN_IDENTITY="${XEHN_SIGN_IDENTITY:--}"
SIGN_KEYCHAIN="$HOME/Library/Keychains/xehn-signing.keychain-db"
if [[ "$SIGN_IDENTITY" == "-" && -f "$SIGN_KEYCHAIN" ]]; then
  security unlock-keychain -p "${XEHN_SIGNING_KEYCHAIN_PASSWORD-}" "$SIGN_KEYCHAIN" 2>/dev/null || true
  DETECTED="$(security find-identity -p codesigning "$SIGN_KEYCHAIN" 2>/dev/null | awk '/XEHN Local Signing/ {print $2; exit}')"
  if [[ -n "$DETECTED" ]]; then SIGN_IDENTITY="$DETECTED"; fi
fi
if [[ "$SIGN_IDENTITY" == "-" ]]; then
  codesign --force --deep --sign - --timestamp=none "$STAGE"
else
  codesign --force --deep --sign "$SIGN_IDENTITY" --keychain "$SIGN_KEYCHAIN" --timestamp=none "$STAGE"
fi
codesign --verify --deep --strict --verbose=2 "$STAGE"

# Replace an existing build only after the staged app passes signature checks.
if [[ -e "$APP" ]]; then mv "$APP" "$BACKUP"; fi
if ! mv "$STAGE" "$APP"; then
  echo "error: could not install staged app bundle" >&2
  exit 1
fi
rm -rf "$BACKUP"
echo "Built universal macOS app: $APP"
if [[ "$SIGN_IDENTITY" == "-" ]]; then
  echo "Ad-hoc signed only; not notarized. Each rebuild gets a new hash, so macOS will"
  echo "ask for Local Network access again. Run build/make-signing-identity.sh once to"
  echo "sign with a stable identity instead."
else
  echo "Signed with $SIGN_IDENTITY; not notarized."
fi
