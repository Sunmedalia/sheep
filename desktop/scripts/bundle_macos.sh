#!/usr/bin/env bash
set -euo pipefail

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
APP_DIR="$ROOT_DIR/build/bin/Sheep.app"
CONTENTS="$APP_DIR/Contents"
MACOS="$CONTENTS/MacOS"
RESOURCES="$CONTENTS/Resources"
ICON_SRC="$ROOT_DIR/desktop/assets/icon.png"

SKIP_FRONTEND=0
for arg in "$@"; do
  case "$arg" in
    --skip-frontend) SKIP_FRONTEND=1 ;;
  esac
done

VERSION="0.1.13"
if [ -f "$ROOT_DIR/VERSION" ]; then
  VERSION="$(tr -d '[:space:]' < "$ROOT_DIR/VERSION")"
fi
BUILD_ID="$(git -C "$ROOT_DIR" rev-parse --short HEAD 2>/dev/null || echo dev)"

if [ "$SKIP_FRONTEND" -eq 0 ] || [ ! -f "$ROOT_DIR/desktop/frontend/dist/index.html" ]; then
  echo "[desktop] Building frontend..."
  (cd "$ROOT_DIR/desktop/frontend" && pnpm build)
fi

rm -rf "$APP_DIR"
mkdir -p "$MACOS" "$RESOURCES"

echo "[desktop] Building zero-CGO sheep-engine $VERSION ($BUILD_ID)..."
(cd "$ROOT_DIR" && CGO_ENABLED=0 go build -trimpath -ldflags "-s -w -X main.version=${VERSION} -X main.buildID=${BUILD_ID}" -o "$RESOURCES/sheep-engine" ./cmd/sheep-engine)

echo "[desktop] Building Sheep Wails v3 macOS shell (private_mac_apis)..."
(cd "$ROOT_DIR/desktop" && CGO_ENABLED=1 go build -tags private_mac_apis -trimpath -o "$MACOS/Sheep" .)

cat > "$CONTENTS/Info.plist" << PLIST
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
  <key>CFBundleName</key>
  <string>Sheep</string>
  <key>CFBundleDisplayName</key>
  <string>Sheep</string>
  <key>CFBundleIdentifier</key>
  <string>dev.sheep.desktop</string>
  <key>CFBundleVersion</key>
  <string>${VERSION}</string>
  <key>CFBundleShortVersionString</key>
  <string>${VERSION}</string>
  <key>CFBundleExecutable</key>
  <string>Sheep</string>
  <key>CFBundlePackageType</key>
  <string>APPL</string>
  <key>CFBundleIconFile</key>
  <string>Sheep</string>
  <key>LSMinimumSystemVersion</key>
  <string>13.0</string>
  <key>NSHighResolutionCapable</key>
  <true/>
  <key>NSSupportsAutomaticGraphicsSwitching</key>
  <true/>
</dict>
</plist>
PLIST

if [ -f "$ICON_SRC" ]; then
  ICONSET="$ROOT_DIR/build/Sheep.iconset"
  rm -rf "$ICONSET"
  mkdir -p "$ICONSET"
  sips -z 16 16     "$ICON_SRC" --out "$ICONSET/icon_16x16.png" >/dev/null
  sips -z 32 32     "$ICON_SRC" --out "$ICONSET/icon_16x16@2x.png" >/dev/null
  sips -z 32 32     "$ICON_SRC" --out "$ICONSET/icon_32x32.png" >/dev/null
  sips -z 64 64     "$ICON_SRC" --out "$ICONSET/icon_32x32@2x.png" >/dev/null
  sips -z 128 128   "$ICON_SRC" --out "$ICONSET/icon_128x128.png" >/dev/null
  sips -z 256 256   "$ICON_SRC" --out "$ICONSET/icon_128x128@2x.png" >/dev/null
  sips -z 256 256   "$ICON_SRC" --out "$ICONSET/icon_256x256.png" >/dev/null
  sips -z 512 512   "$ICON_SRC" --out "$ICONSET/icon_256x256@2x.png" >/dev/null
  sips -z 512 512   "$ICON_SRC" --out "$ICONSET/icon_512x512.png" >/dev/null
  sips -z 1024 1024 "$ICON_SRC" --out "$ICONSET/icon_512x512@2x.png" >/dev/null
  iconutil -c icns "$ICONSET" -o "$RESOURCES/Sheep.icns"
  rm -rf "$ICONSET"
fi

codesign --force --deep --sign - "$APP_DIR"
echo "[desktop] Built $APP_DIR"
