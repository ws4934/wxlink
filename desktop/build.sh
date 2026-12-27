#!/bin/bash
# 打包 build/视频号转链接.app。加 --update 时先把转换工具换到上游最新版。
set -euo pipefail
cd "$(dirname "$0")"
export GOPROXY="${GOPROXY:-https://goproxy.cn,direct}" MACOSX_DEPLOYMENT_TARGET=13.0
./tool.sh "$@"

app="build/视频号转链接.app/Contents"
rm -rf "build/视频号转链接.app"
mkdir -p "$app/MacOS" "$app/Resources"
CGO_LDFLAGS="-mmacosx-version-min=13.0" go build -trimpath -ldflags "-s -w" -tags production -o "$app/MacOS/wxlink" .
cp build/wx_video_download "$app/MacOS/"
cp Info.plist "$app/"
cp icon.icns LICENSE.wx_channels_download "$app/Resources/"
# macOS keeps the granted permissions (Full Disk Access, Accessibility) only while
# the signing certificate stays the same. Without it, sign ad hoc.
identity=-
if security find-identity -p codesigning | grep -q '"wxlink"'; then identity=wxlink; fi
codesign --force --deep --sign "$identity" "build/视频号转链接.app"
du -sh "build/视频号转链接.app"
