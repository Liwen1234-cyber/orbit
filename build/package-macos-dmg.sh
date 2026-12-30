#!/usr/bin/env bash
# Package the already-built macOS app into the two artifacts users download:
# a drag-to-Applications DMG and a zip, plus SHA256SUMS.txt.
#
# Run build-macos-app.sh first; this script never rebuilds anything.
set -euo pipefail

cd "$(dirname "$0")/.."
VERSION="${ORBIT_VERSION:-${XEHN_VERSION:-1.0.0}}"
DIST="dist/macos"
APP="$DIST/Orbit.app"
NOTES="build/macos-install-notes.txt"

[ -d "$APP" ] || { echo "missing $APP; run build/build-macos-app.sh first" >&2; exit 1; }
[ -f "$NOTES" ] || { echo "missing $NOTES" >&2; exit 1; }

codesign --verify --deep --strict "$APP"

STAGE="$(mktemp -d "${TMPDIR:-/tmp}/orbit-dmg.XXXXXX")"
trap 'rm -rf "$STAGE"' EXIT
ditto "$APP" "$STAGE/Orbit.app"
ln -s /Applications "$STAGE/Applications"
cp "$NOTES" "$STAGE/安装说明.txt"

DMG="$DIST/Orbit-$VERSION-macos-universal.dmg"
ZIP="$DIST/Orbit-$VERSION-macos-universal.zip"
rm -f "$DMG" "$ZIP" "$DIST/SHA256SUMS.txt"

hdiutil create -quiet -volname "Orbit" -srcfolder "$STAGE" -fs HFS+ \
  -format UDZO -ov "$DMG"
ditto -c -k --sequesterRsrc --keepParent "$APP" "$ZIP"

cd "$DIST"
shasum -a 256 "$(basename "$DMG")" "$(basename "$ZIP")" >SHA256SUMS.txt

lipo -archs Orbit.app/Contents/MacOS/Orbit | sed 's/^/archs: /'
du -h "$(basename "$DMG")" "$(basename "$ZIP")"
cat SHA256SUMS.txt
