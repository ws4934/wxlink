# 官方镜像 v261123 里的 arm64 程序缺少 sqlite 支持（CGO_ENABLED=0），启动即失败；换成同版本单独发布的程序。
FROM ghcr.io/ltaoo/wx_video_download:v261123
ADD --checksum=sha256:f463bfc3c179a28f9555dfe0713efb9d0e3bd25964f845dcb26d3495b0a25f0f \
    https://github.com/ltaoo/wx_channels_download/releases/download/v261123/wx_video_download_v261123_linux_arm64.tar.gz /tmp/
RUN tar -xzf /tmp/wx_video_download_*.tar.gz -C /usr/local/share/wx_video_download wx_video_download && rm /tmp/wx_video_download_*.tar.gz
RUN apt-get update && apt-get install -y --no-install-recommends unbound && rm -rf /var/lib/apt/lists/*
COPY dot.conf /etc/unbound/dot.conf
COPY --chmod=755 dns /custom-services.d/dns
