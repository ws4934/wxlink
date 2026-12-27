#!/bin/bash
# 发布新版：先改 Info.plist 里的版本号并提交，再运行 ./release.sh "更新说明"。装好的软件会自动下载。
# 在本机打包，因为签名证书只在这台电脑上；换了签名，用户要重新授权磁盘和辅助功能。
set -euo pipefail
cd "$(dirname "$0")"
notes="${1:?用法：./release.sh \"更新说明\"}"
version="$(plutil -extract CFBundleShortVersionString raw Info.plist)"
[ -z "$(git status --porcelain)" ] || { echo "还有没提交的改动" >&2; exit 1; }

security find-identity -p codesigning | grep -q '"wxlink"' || { echo "找不到 wxlink 签名证书" >&2; exit 1; }

go test ./...
./build.sh
zip=build/wxlink-darwin-arm64.zip
rm -f "$zip"
# 压缩包里只能有软件本身，多出 __MACOSX 会更新失败
ditto -c -k --norsrc --noextattr --keepParent "build/视频号转链接.app" "$zip"
cat > build/latest.json <<JSON
{"version": "$version", "artifacts": [{"platform": "darwin", "arch": "arm64", "url": "https://github.com/ws4934/wxlink/releases/download/v$version/wxlink-darwin-arm64.zip"}]}
JSON
git push origin main
gh release create "v$version" "$zip" build/latest.json --repo ws4934/wxlink --target "$(git rev-parse HEAD)" --title "$version" --notes "$notes"
