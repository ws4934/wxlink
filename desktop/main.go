// 视频号转链接：在手机上把视频号卡片转发给「文件传输助手」，自动回复链接。
package main

import (
	_ "embed"
	"errors"
	"log"
	"os"
	"os/exec"
	"path/filepath"

	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/events"
	"github.com/wailsapp/wails/v3/pkg/updater"
)

const (
	name    = "视频号转链接"
	id      = "local.wxlink.desktop"
	toolURL = "http://127.0.0.1:2022"
)

//go:embed config.yaml
var defaultConfig []byte

//go:embed tray.png
var trayIcon []byte

// openWeChat falls back to the download page when WeChat is not installed.
func openWeChat() error {
	if exec.Command("open", "-b", "com.tencent.xinWeChat").Run() == nil {
		return nil
	}
	exec.Command("open", "https://mac.weixin.qq.com/").Run()
	return errors.New("这台电脑没有装微信，已打开下载页面")
}

func main() {
	updater.HandleHelperMode() // 更新时会再运行一次本程序来替换软件，不能往下启动
	support, err := os.UserConfigDir()
	if err != nil {
		log.Fatal(err)
	}
	dir := filepath.Join(support, "wxlink")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		log.Fatal(err)
	}
	if err := prepareConfig(filepath.Join(dir, "config.yaml"), defaultConfig); err != nil {
		log.Fatal(err)
	}
	executable, err := os.Executable()
	if err != nil {
		log.Fatal(err)
	}
	tool := &Tool{bin: filepath.Join(filepath.Dir(executable), "wx_video_download"), dir: dir, ports: []string{"2022", "2023"}, restoreProxy: disableOwnProxy}
	wecom := NewWeComService(dir, toolURL)
	updates := &Updates{}

	var app *application.App
	var window *application.WebviewWindow
	show := func() {
		window.Show()
		window.Focus()
	}
	app = application.New(application.Options{
		Name: name,
		Assets: application.AssetOptions{Handler: newHandler(tool, toolURL, System{
			Copy:       func(text string) bool { return app.Clipboard.SetText(text) },
			OpenWeChat: openWeChat,
			OpenFolder: func() error { return exec.Command("open", dir).Run() },
			WeCom:      wecom,
			Updates:    updates,
			Autostart: func() bool {
				on, _ := app.Autostart.IsEnabled()
				return on
			},
			SetAutostart: func(on bool) error {
				if on {
					return app.Autostart.Enable()
				}
				return app.Autostart.Disable()
			},
		})},
		Mac:            application.MacOptions{ApplicationShouldTerminateAfterLastWindowClosed: false},
		SingleInstance: &application.SingleInstanceOptions{UniqueID: id, OnSecondInstanceLaunch: func(application.SecondInstanceData) { show() }},
		OnShutdown:     func() { updates.Stop(); wecom.Stop(); tool.Stop() },
	})

	window = app.Window.NewWithOptions(application.WebviewWindowOptions{
		Title: name, Width: 820, Height: 600, MinWidth: 680, MinHeight: 440, URL: "/",
		Mac: application.MacWindow{TitleBar: application.MacTitleBarHiddenInset, InvisibleTitleBarHeight: 44},
	})
	// 关窗口只是收进菜单栏，继续在后台回复
	window.RegisterHook(events.Common.WindowClosing, func(e *application.WindowEvent) {
		window.Hide()
		e.Cancel()
	})
	app.Event.OnApplicationEvent(events.Mac.ApplicationShouldHandleReopen, func(*application.ApplicationEvent) { show() })

	menu := app.NewMenu()
	menu.Add("打开" + name).OnClick(func(*application.Context) { show() })
	update := menu.Add("").SetHidden(true).OnClick(func(*application.Context) {
		if err := updates.Restart(); err != nil {
			log.Println(err)
		}
	})
	menu.AddSeparator()
	menu.Add("退出").OnClick(func(*application.Context) { app.Quit() })
	app.SystemTray.New().SetTemplateIcon(trayIcon).SetMenu(menu)

	if err := updates.Start(app.Updater, func(version string) {
		application.InvokeAsync(func() { update.SetLabel("重新启动，更新到 " + version).SetHidden(false) })
	}); err != nil {
		log.Println(err)
	}
	if err := tool.Start(); err != nil {
		log.Println(err) // 界面上会显示原因
	}
	if err := app.Run(); err != nil {
		log.Fatal(err)
	}
}
