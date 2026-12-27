package main

import (
	"context"
	_ "embed"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sync"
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
			u.Check()
			select {
			case <-u.ctx.Done():
			case <-time.After(6 * time.Hour):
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

func (u *Updates) Restart() error {
	u.set(func() { u.restarting = true })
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
