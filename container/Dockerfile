# wx_channels_download v261123 + 补丁：重新启用文件传输助手，收到视频号卡片自动回复短链。
FROM golang:1.20-bookworm AS tool
ENV GOPROXY=https://goproxy.cn,direct CGO_ENABLED=0
RUN git clone -q --depth 1 --branch v261123 https://github.com/ltaoo/wx_channels_download /src
WORKDIR /src
RUN go mod download
COPY filehelper-reply.patch /
RUN git apply /filehelper-reply.patch \
    && go test ./pkg/filehelper/ ./internal/api/ -run 'TestSession|TestReply|TestParseShareUrl|TestForwardedCard' -tags sqlite_only
# 官方镜像漏了 sqlite_only，程序启动就会失败
RUN bash build/build-go.sh -trimpath -tags "with_gvisor,embed_inject,embed_frontend_inject,sqlite_only" \
    -ldflags "-s -w -X main.Mode=release" -o /out/wx_video_download

FROM ghcr.io/ltaoo/wx_video_download:v261123
RUN apt-get update && apt-get install -y --no-install-recommends unbound && rm -rf /var/lib/apt/lists/*
COPY dot.conf /etc/unbound/dot.conf
COPY --chmod=755 dns /custom-services.d/dns
COPY --from=tool /out/wx_video_download /usr/local/share/wx_video_download/wx_video_download
