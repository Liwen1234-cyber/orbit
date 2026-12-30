#!/usr/bin/env bash
# Build the standalone command-line client for Apple Silicon and Intel Macs.
# For the SwiftUI desktop bundle (including this Go engine), use
# build/build-macos-app.sh on a Mac with Xcode Command Line Tools.
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
OUT="${1:-$ROOT/dist/macos}"
# Resolve relative output paths before the build loop changes its working dir.
if [[ "$OUT" != /* ]]; then
  OUT="$PWD/$OUT"
fi
mkdir -p "$OUT"

if ! command -v go >/dev/null 2>&1; then
  echo "error: Go is required (see go.mod for the required Go version)" >&2
  exit 1
fi

for arch in arm64 amd64; do
  echo "Building Orbit CLI for macOS/$arch..."
  (cd "$ROOT" && CGO_ENABLED=0 GOOS=darwin GOARCH="$arch" \
    go build -trimpath -o "$OUT/orbit-darwin-$arch" .)
  chmod 755 "$OUT/orbit-darwin-$arch"
done

cat >"$OUT/README.txt" <<'EOF'
Orbit macOS command-line builds

Binaries:
  orbit-darwin-arm64   Apple Silicon
  orbit-darwin-amd64   Intel

These are CLI builds, not a .app bundle. For the SwiftUI desktop app, run
`./build/build-macos-app.sh` on a Mac with Xcode Command Line Tools.
The CLI supports --no-proxy for manual integration with macOS network
settings. After connecting, configure the desired macOS proxy service to use
127.0.0.1:7890 (or the --mixed-port value you selected). Disconnect with the
matching binary, for example `./orbit-darwin-arm64 disconnect`, then remove the
manual setting promptly. Do not use --tun unless your
macOS build and privileges have been separately validated.

VPN Gate is built in: `orbit connect --openvpn --openvpn-region SG --no-proxy`
selects a Singapore VPN Gate exit when one is available. Omit SG to let the
client choose among reachable relays. Public VPN Gate relays are volunteer-run
and their availability, speed, and trustworthiness are not guaranteed.
EOF

echo "Built macOS CLI binaries in: $OUT"
echo "Note: this is not a GUI .app; see docs/MACOS-STATUS.md for the current support boundary."
