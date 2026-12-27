package main

import (
	"context"
	_ "embed"
	"errors"
	"io/fs"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sync"
	"syscall"
	"time"

	"github.com/wailsapp/wails/v3/pkg/updater"
	"github.com/wailsapp/wails/v3/pkg/updater/providers/endpoint"
)

// Published by release.sh. Unlike the GitHub API, it has no hourly limit per IP.
const manifestURL = "https://github.com/ws4934/wxlink/releases/latest/download/latest.json"

//go:embed Info.plist
var infoPlist string

var version = regexp.MustCompile(`CFBundleShortVersionString</key><string>([^<]+)`).FindStringSubmatch(infoPlist)[1]

type UpdateStatus struct {
	Version string `json:"version"`
	Busy    bool   `json:"busy"`
	Ready   string `json:"ready"` // downloaded version, waiting for a restart
	Error   string `json:"error"`
}

// Updates downloads new GitHub releases in the background. They replace the
// app when the user restarts it from the interface or the menu bar.
type Updates struct {
	updater *updater.Updater
	onReady func(version string)
	ctx     context.Context
	cancel  context.CancelFunc

	running    sync.Mutex // held during a check
	mu         sync.Mutex
	status     UpdateStatus
	restarting bool
}

func (u *Updates) Start(engine *updater.Updater, onReady func(version string)) error {
	// The default client gives up after 30 seconds, too short for the download.
	source, err := endpoint.New(endpoint.Config{URL: manifestURL, HTTPClient: &http.Client{Timeout: 30 * time.Minute}})
	if err != nil {
		return err
	}
	if err := engine.Init(updater.Config{CurrentVersion: version, Providers: []updater.Provider{source}, Window: updater.WindowNone}); err != nil {
		return err
	}
	u.updater, u.onReady = engine, onReady
	u.ctx, u.cancel = context.WithCancel(context.Background())
	go func() {
		for u.ctx.Err() == nil {
			wait := 6 * time.Hour
			if u.Check() != nil {
				wait = 10 * time.Minute // often just no network yet
			}
			select {
			case <-u.ctx.Done():
			case <-time.After(wait):
			}
		}
	}()
	return nil
}

func (u *Updates) Status() UpdateStatus {
	u.mu.Lock()
	defer u.mu.Unlock()
	status := u.status
	status.Version = version
	return status
}

func (u *Updates) set(change func()) {
	u.mu.Lock()
	defer u.mu.Unlock()
	change()
}

// Check looks for a newer release and downloads it.
func (u *Updates) Check() error {
	if !u.running.TryLock() {
		return nil
	}
	defer u.running.Unlock()
	if u.Status().Ready != "" {
		return nil
	}
	u.set(func() { u.status.Busy = true })
	release, err := u.updater.Check(u.ctx)
	if err == nil && release != nil {
		err = u.updater.DownloadAndInstall(u.ctx)
	}
	if err != nil {
		log.Println(err)
		err = explainUpdateError(err)
	}
	u.set(func() {
		u.status = UpdateStatus{}
		if err != nil {
			u.status.Error = err.Error()
		} else if release != nil {
			u.status.Ready = release.Version
		}
	})
	if err == nil && release != nil {
		u.onReady(release.Version)
	}
	return err
}

func explainUpdateError(err error) error {
	if errors.Is(err, fs.ErrPermission) || errors.Is(err, syscall.EROFS) {
		return errors.New("不能改动软件所在的文件夹，请把软件拖进「应用程序」再打开")
	}
	return errors.New("连不上 GitHub 或下载中断，10 分钟后会自动重试")
}

func (u *Updates) Restart() error {
	again := false
	u.set(func() { again, u.restarting = u.restarting, true })
	if again {
		return nil // a second click must not undo the first one
	}
	err := u.updater.Restart(u.ctx)
	if err != nil {
		u.set(func() { u.restarting = false })
	}
	return err
}

// Stop removes an update that was downloaded but not installed: it sits next
// to the app, usually in the Applications folder.
func (u *Updates) Stop() {
	if u.updater == nil {
		return
	}
	u.mu.Lock()
	restarting := u.restarting
	u.mu.Unlock()
	if restarting {
		return
	}
	u.cancel()
	u.running.Lock()
	defer u.running.Unlock()
	if path := u.updater.DownloadedPath(); path != "" {
		os.RemoveAll(filepath.Dir(path))
	}
}
