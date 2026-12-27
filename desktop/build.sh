#!/bin/bash
# 打包 build/视频号转链接.app。转换工具（build/wx_video_download）不存在时先从源码编译。
set -euo pipefail
cd "$(dirname "$0")"
export GOPROXY="${GOPROXY:-https://goproxy.cn,direct}" MACOSX_DEPLOYMENT_TARGET=12.0
mkdir -p build

if [ ! -x build/wx_video_download ]; then
  src="$(mktemp -d)"
  trap 'rm -rf "$src"' EXIT
  git clone -q --depth 1 --branch v261123 https://github.com/ltaoo/wx_channels_download "$src"
  git -C "$src" apply "$PWD/tool.patch"
  GOFLAGS=-mod=mod CGO_ENABLED=1 bash "$src/build/build-go.sh" -trimpath \
    -tags "embed_inject,sqlite_only,embed_frontend_inject" -ldflags "-s -w -X main.Mode=release" -o "$PWD/build/wx_video_download"
fi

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
