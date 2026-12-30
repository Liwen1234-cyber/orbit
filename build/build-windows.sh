#!/usr/bin/env bash
set -euo pipefail

# Cross-compile Orbit for Windows 11 (x64 GUI + optional CLI) from macOS or Linux.
# Uses the committed rsrc_windows_amd64.syso (Common Controls v6 + PerMonitorV2 DPI
# manifest + app icon) so lxn/walk starts cleanly on Windows 11 without extra tools.
ROOT="$(cd "$(dirname "$0")/.." && pwd)"
APP_VERSION="${ORBIT_VERSION:-$(git -C "$ROOT" describe --tags --always --dirty 2>/dev/null || echo "dev")}"
CORE_VERSION="${ORBIT_CORE_VERSION:-${XEHN_CORE_VERSION:-v1.19.34}}"
CORE_CACHE="${ORBIT_CORE_CACHE:-${XEHN_CORE_CACHE:-$HOME/Library/Caches/orbit-core}}"
OUT_DIR="${OUT_DIR:-$ROOT/dist/windows}"
STAGE="$(mktemp -d)"
TMP="$(mktemp -d)"
trap 'rm -rf "$STAGE" "$TMP"' EXIT

mkdir -p "$OUT_DIR"

# fetch downloads the first URL that answers. Mirrors come after the canonical
# URL because GitHub is unreachable from some networks without them.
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

# bytesize reports a file's size, tolerating stat dialects across macOS/Linux.
bytesize() {
  stat -f%z "$1" 2>/dev/null || stat -c%s "$1" 2>/dev/null || echo 0
}

if [[ ! -f "$ROOT/rsrc_windows_amd64.syso" ]]; then
  if command -v rsrc >/dev/null 2>&1; then
    echo "Generating rsrc_windows_amd64.syso..."
    ico_args=()
    [[ -f "$ROOT/logo.ico" ]] && ico_args=(-ico "$ROOT/logo.ico")
    (cd "$ROOT" && rsrc -arch amd64 -manifest app.manifest "${ico_args[@]}" -o rsrc_windows_amd64.syso)
  else
    echo "error: rsrc_windows_amd64.syso is missing; install akavel/rsrc and run:" >&2
    echo "  go install github.com/akavel/rsrc@latest" >&2
    echo "  rsrc -arch amd64 -manifest app.manifest -ico logo.ico -o rsrc_windows_amd64.syso" >&2
    exit 1
  fi
fi

# Bundle the same core the macOS app ships: an exe without core/ starts fine but
# every engine call falls back to a runtime GitHub download, which fails on the
# networks this client exists for. The GUI anchors its home to the exe folder
# (ensurePortableHome), so core/ beside Orbit.exe is found on first launch.
echo "Bundling mihomo $CORE_VERSION and rule data..."
COREDIR="$STAGE/core"
mkdir -p "$COREDIR" "$CORE_CACHE/$CORE_VERSION" "$CORE_CACHE/geo"
zip_name="mihomo-windows-amd64-$CORE_VERSION.zip"
zip_cache="$CORE_CACHE/$CORE_VERSION/$zip_name"
core_ok=1
if [[ ! -s "$zip_cache" ]] || [[ "$(bytesize "$zip_cache")" -lt 10000000 ]]; then
  rm -f "$zip_cache"
  if ! fetch "$zip_cache" \
    "https://github.com/MetaCubeX/mihomo/releases/download/$CORE_VERSION/$zip_name" \
    "https://ghfast.top/https://github.com/MetaCubeX/mihomo/releases/download/$CORE_VERSION/$zip_name"; then
    echo "warning: cannot download $zip_name; the zip will fetch its core on first connect" >&2
    core_ok=0
  fi
fi
if [[ "$core_ok" == "1" ]]; then
  rm -rf "$TMP/core-extract"
  mkdir -p "$TMP/core-extract"
  if unzip -o -q "$zip_cache" -d "$TMP/core-extract"; then
    exe="$TMP/core-extract/mihomo-windows-amd64-$CORE_VERSION.exe"
    if [[ ! -f "$exe" ]]; then
      exe="$(find "$TMP/core-extract" -name '*.exe' -size +1M | head -1)"
    fi
    if [[ -n "$exe" && -f "$exe" ]]; then
      cp "$exe" "$COREDIR/mihomo.exe"
    else
      echo "warning: $zip_cache carries no usable exe; discarding" >&2
      rm -f "$zip_cache"
      core_ok=0
    fi
  else
    echo "warning: $zip_cache is not a valid zip archive; discarding" >&2
    rm -f "$zip_cache"
    core_ok=0
  fi
fi

for asset in geosite.dat geoip.metadb; do
  cache="$CORE_CACHE/geo/$asset"
  if [[ ! -s "$cache" ]] || [[ "$(bytesize "$cache")" -lt 524288 ]]; then
    rm -f "$cache"
    if ! fetch "$cache" \
      "https://cdn.jsdelivr.net/gh/MetaCubeX/meta-rules-dat@release/$asset" \
      "https://fastly.jsdelivr.net/gh/MetaCubeX/meta-rules-dat@release/$asset" \
      "https://ghfast.top/https://github.com/MetaCubeX/meta-rules-dat/releases/download/latest/$asset"; then
      echo "warning: cannot download $asset; the engine will fetch it on first connect" >&2
      continue
    fi
  fi
  cp "$cache" "$COREDIR/$asset"
done

echo "Building Orbit Windows 11 GUI (windows/amd64, version=$APP_VERSION)..."
(cd "$ROOT" && CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -trimpath \
  -ldflags "-s -w -H windowsgui -X main.version=$APP_VERSION -X main.windowsGUIBuild=1 -X github.com/xhwarp/warp-client/internal/core.BundledCoreVersion=$CORE_VERSION" \
  -o "$STAGE/Orbit.exe" .)

if [[ "$core_ok" == "1" ]]; then
  echo "Bundled core: core/mihomo.exe ($(bytesize "$COREDIR/mihomo.exe") bytes)"
fi

cp "$ROOT/THIRD_PARTY_NOTICES.md" "$STAGE/THIRD_PARTY_NOTICES.md"
if [[ -f "$ROOT/tools/diagnose/diagnose.bat" ]]; then
  cp "$ROOT/tools/diagnose/diagnose.bat" "$STAGE/diagnose.bat"
fi

ZIP_NAME="Orbit-${APP_VERSION}-windows-amd64.zip"
ZIP_PATH="$OUT_DIR/$ZIP_NAME"
rm -f "$ZIP_PATH"
(cd "$STAGE" && zip -q -r "$ZIP_PATH" .)
cp "$STAGE/Orbit.exe" "$OUT_DIR/Orbit.exe"

if command -v shasum >/dev/null 2>&1; then
  (cd "$OUT_DIR" && shasum -a 256 "$ZIP_NAME" Orbit.exe > SHA256SUMS.txt)
elif command -v sha256sum >/dev/null 2>&1; then
  (cd "$OUT_DIR" && sha256sum "$ZIP_NAME" Orbit.exe > SHA256SUMS.txt)
fi

echo "Built Windows 11 GUI binary: $OUT_DIR/Orbit.exe"
echo "Packaged Windows 11 zip:     $ZIP_PATH"
