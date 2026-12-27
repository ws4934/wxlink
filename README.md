# 视频号转链接

在手机上把视频号卡片转发给「文件传输助手」，它会在聊天里直接回复短链或公网直链。Mac 桌面软件，也支持企业微信单聊里的视频号卡片。

## 安装

需要 Apple 芯片的 Mac，macOS 13 或更新版本，并装好微信。

1. 在 [Releases](https://github.com/ws4934/wxlink/releases/latest) 下载 `wxlink-darwin-arm64.zip`，解压后把软件拖进「应用程序」。
2. 软件没有经过苹果公证，第一次打开会被拦下。到「系统设置 → 隐私与安全性」点「仍要打开」。
3. 按界面提示安装证书、扫码登录文件传输助手，再在电脑微信里打开视频号页面。

有新版时会自动下载，在界面或菜单栏图标里点「重新启动」就换成新版。

## 使用前要知道

- 运行时会接管系统代理，用来读取微信的视频号页面；关掉开关或退出软件时还原。
- 企业微信功能会重签本机的企业微信，并读取它的本地消息库，只处理你自己登录的账号。可以在界面里还原官方版本。
- 只解密视频号用到的 `channels.weixin.qq.com` 和 `res.wx.qq.com`，其他网站原样转发。
- 可以和 FlClash 等软件的 TUN 模式一起用，访问国外网站仍按它们的规则走。但不要同时打开它们的「系统代理」，两边会互相覆盖；也不要给 `wx_video_download` 进程单独加直连规则，其他软件的流量会跟着直连。
- 公网直链由第三方网站解析，会把视频短链发给对方。

## 从源码打包

需要 Go 和 Xcode 命令行工具。

```bash
desktop/build.sh            # 生成 desktop/build/视频号转链接.app
desktop/build.sh --update   # 先把转换工具换到上游最新版
```

## 许可

转换部分基于 [wx_channels_download](https://github.com/ltaoo/wx_channels_download)（MIT + Commons Clause），改动在 `desktop/tool.patch`。按原作者的许可，不能收费分发，全文见 `desktop/LICENSE.wx_channels_download`。
