#!/bin/bash
# 打包 build/视频号转链接.app。加 --update 时先把转换工具换到上游最新版。
set -euo pipefail
cd "$(dirname "$0")"
export GOPROXY="${GOPROXY:-https://goproxy.cn,direct}" MACOSX_DEPLOYMENT_TARGET=12.0
./tool.sh "$@"

app="build/视频号转链接.app/Contents"
rm -rf "build/视频号转链接.app"
mkdir -p "$app/MacOS" "$app/Resources"
CGO_LDFLAGS="-mmacosx-version-min=12.0" go build -trimpath -ldflags "-s -w" -tags production -o "$app/MacOS/wxlink" .
cp build/wx_video_download "$app/MacOS/"
cp Info.plist "$app/"
cp icon.icns "$app/Resources/"
# Prefer a stable local signing identity so macOS TCC permissions (Full Disk
# Access / Accessibility) survive rebuilds; fall back to ad-hoc signing.
identity="${CODESIGN_IDENTITY:-}"
if [ -z "$identity" ] && security find-identity -v -p codesigning 2>/dev/null | grep -q "AgentDock Local Code Signing"; then
  identity="AgentDock Local Code Signing"
fi
if [ -n "$identity" ]; then
  codesign --force --deep --sign "$identity" "build/视频号转链接.app" 2>/dev/null || codesign --force --deep --sign - "build/视频号转链接.app" 2>/dev/null
else
  codesign --force --deep --sign - "build/视频号转链接.app" 2>/dev/null
fi
du -sh "build/视频号转链接.app"
