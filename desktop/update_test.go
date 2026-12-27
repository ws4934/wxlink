package main

import (
	"archive/zip"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"

	"github.com/wailsapp/wails/v3/pkg/updater"
	"github.com/wailsapp/wails/v3/pkg/updater/providers/github"
)

type noHost struct{}

func (noHost) Emit(string, ...any) bool                              { return true }
func (noHost) OnEvent(string, func(any)) func()                      { return func() {} }
func (noHost) OpenWindow(updater.WindowOptions) updater.WindowHandle { return nil }
func (noHost) Quit()                                                 {}

func TestUpdateIsDownloadedAndCleanedUp(t *testing.T) {
	tag := "v" + version
	var server *httptest.Server
	server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/zip" {
			archive := zip.NewWriter(w)
			file, _ := archive.Create("视频号转链接.app/Contents/Info.plist")
			file.Write([]byte("new"))
			archive.Close()
			return
		}
		json.NewEncoder(w).Encode(map[string]any{"tag_name": tag, "assets": []any{
			map[string]any{"name": "wxlink-darwin-arm64.zip", "url": server.URL + "/zip"}}})
	}))
	defer server.Close()

	source, err := github.New(github.Config{Repository: repository, BaseURL: server.URL})
	engine := updater.New(noHost{})
	err = errors.Join(err, engine.Init(updater.Config{CurrentVersion: version, Platform: "darwin", Arch: "arm64", Providers: []updater.Provider{source}}))
	if err != nil {
		t.Fatal(err)
	}
	announced := ""
	u := &Updates{updater: engine, onReady: func(v string) { announced = v }, ctx: t.Context(), cancel: func() {}}

	if err := u.Check(); err != nil || u.Status() != (UpdateStatus{Version: version}) {
		t.Fatalf("the current version was offered as an update: %v %+v", err, u.Status())
	}
	tag = "v99.0.0"
	if err := u.Check(); err != nil || u.Status().Ready != "99.0.0" || announced != "99.0.0" {
		t.Fatalf("%v %+v announced=%q", err, u.Status(), announced)
	}
	staged := engine.DownloadedPath()
	if _, err := os.Stat(staged + "/Contents/Info.plist"); err != nil {
		t.Fatal(err)
	}
	u.Stop()
	if _, err := os.Stat(staged); !os.IsNotExist(err) {
		t.Fatal("an update that was not installed was left behind")
	}
}
