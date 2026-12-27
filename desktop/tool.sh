#!/bin/bash
# 准备转换工具 build/wx_video_download：取 tool.version 指定的上游版本，打上 tool.patch，测试通过再编译。
# 版本和补丁都没变就用现成的。
# --update：先试上游最新版；补丁打不上、测试或编译不过，就继续用原来的版本。
set -euo pipefail
cd "$(dirname "$0")"
export GOPROXY="${GOPROXY:-https://goproxy.cn,direct}" MACOSX_DEPLOYMENT_TARGET=13.0
repo=https://github.com/ltaoo/wx_channels_download
out="$PWD/build/wx_video_download"
version="$(cat tool.version)"
mkdir -p build

stamp() { echo "$1 $(shasum -a 256 < tool.patch)"; }

build() {
  local src result=0
  src="$(mktemp -d)"
  git -c advice.detachedHead=false clone -q --depth 1 --branch "$1" "$repo" "$src" &&
    git -C "$src" apply "$PWD/tool.patch" &&
    (cd "$src" && GOFLAGS=-mod=mod go test ./internal/api ./pkg/filehelper ./pkg/scraper/wxchannels) &&
    GOFLAGS=-mod=mod CGO_ENABLED=1 bash "$src/build/build-go.sh" -trimpath \
      -tags "embed_inject,sqlite_only,embed_frontend_inject" -ldflags "-s -w -X main.Mode=release" -o "$out.new" &&
    mv "$out.new" "$out" && stamp "$1" > "$out.stamp" || result=1
  rm -rf "$src"
  return $result
}

if [ "${1:-}" = --update ]; then
  latest="$(curl -fsSLI -m 20 -o /dev/null -w '%{url_effective}' "$repo/releases/latest")"
  latest="${latest##*/}"
  [[ "$latest" =~ ^v[0-9]+$ ]] || { echo "查不到上游最新版本" >&2; exit 1; }
  if [ "$latest" = "$version" ]; then
    echo "转换工具已经是最新的 ${version}"
  elif build "$latest"; then
    echo "$latest" > tool.version
    sed -i '' "s/wx_channels_download $version/wx_channels_download $latest/" ui/index.html
    echo "转换工具已从 ${version} 换到 ${latest}，发布前先实际试一次。改动：$repo/compare/$version...$latest"
    version="$latest"
  else
    echo "上游 ${latest} 用不了（补丁、测试或编译没通过），继续用 ${version}" >&2
  fi
fi

if [ ! -x "$out" ] || [ "$(cat "$out.stamp" 2>/dev/null)" != "$(stamp "$version")" ]; then
  build "$version"
fi
