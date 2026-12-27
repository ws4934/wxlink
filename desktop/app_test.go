package main

import (
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// fakeTool stands in for wx_video_download: a script that stops on SIGINT.
func fakeTool(t *testing.T, script string) (*Tool, *atomic.Int32) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "wx_video_download")
	if err := os.WriteFile(bin, []byte("#!/bin/bash\n"+script), 0o755); err != nil {
		t.Fatal(err)
	}
	restored := &atomic.Int32{}
	tool := &Tool{bin: bin, dir: dir, restoreProxy: func() { restored.Add(1) }}
	t.Cleanup(tool.Stop)
	return tool, restored
}

const obedient = "trap 'exit 0' INT\nwhile true; do sleep 0.05; done\n"

func TestStartAndStop(t *testing.T) {
	tool, restored := fakeTool(t, obedient)
	if err := errors.Join(tool.Start(), tool.Start()); err != nil {
		t.Fatal(err)
	}
	if running, _ := tool.Status(); !running {
		t.Fatal("tool is not running")
	}
	time.Sleep(200 * time.Millisecond) // let the script install its trap
	tool.Stop()
	if running, lastError := tool.Status(); running || lastError != "" {
		t.Fatalf("after stop: running=%v error=%q", running, lastError)
	}
	if restored.Load() != 1 {
		t.Fatalf("proxy restored %d times", restored.Load())
	}
}

func TestCrashIsReportedAndProxyRestored(t *testing.T) {
	tool, restored := fakeTool(t, "exit 1\n")
	tool.Start()
	for i := 0; i < 40; i++ {
		if running, _ := tool.Status(); !running {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if running, lastError := tool.Status(); running || !strings.Contains(lastError, "意外退出") || restored.Load() != 1 {
		t.Fatalf("running=%v error=%q restored=%d", running, lastError, restored.Load())
	}
	if err := tool.Start(); err != nil {
		t.Fatal("cannot start again after a crash:", err)
	}
}

func TestBusyPortIsExplained(t *testing.T) {
	tool, _ := fakeTool(t, obedient)
	busy, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	_, port, _ := net.SplitHostPort(busy.Addr().String())
	tool.ports = []string{port}
	if err := tool.Start(); err == nil || !strings.Contains(err.Error(), port+" 被其他程序占用") {
		t.Fatalf("got %v", err)
	}
	if running, reason := tool.Status(); running || reason == "" {
		t.Fatal("the interface has nothing to show")
	}
	busy.Close()
	if err := tool.Start(); err != nil {
		t.Fatal("still refused after the port was freed:", err)
	}
}

func TestLogIsReadable(t *testing.T) {
	tool, _ := fakeTool(t, obedient)
	os.WriteFile(filepath.Join(tool.dir, "tool.log"), []byte("\x1b[32mstarted\x1b[0m\n[GIN] 2026 | GET /x\n\nfailed: port in use\n"), 0o600)
	if got := tool.Log(); got != "started\nfailed: port in use" {
		t.Fatalf("got %q", got)
	}
}

func TestCertificateSwitch(t *testing.T) {
	var calls []string
	failing := ""
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		calls = append(calls, strings.TrimPrefix(r.URL.Path, "/api/proxy/")+" "+string(body))
		if failing != "" && strings.HasSuffix(r.URL.Path, failing) {
			io.WriteString(w, `{"code":500,"msg":"User canceled"}`)
			return
		}
		io.WriteString(w, `{"code":0}`)
	}))
	defer api.Close()
	run := func(action func(string) error, fail string) (string, error) {
		calls, failing = nil, fail
		err := action(api.URL)
		return strings.Join(calls, "|"), err
	}
	const back = `config {"values":{"cert.file":"","cert.key":"","cert.name":"Echo"}`

	got, err := run(useOwnCertificate, "")
	if want := `certificate/generate {"name":"wx_channels_download"}|certificate/install null|restart null`; err != nil || got != want {
		t.Fatalf("%v\n got %s\nwant %s", err, got, want)
	}
	// Cancelling the password dialog must leave the previous certificate in use.
	got, err = run(useOwnCertificate, "install")
	if err == nil || !strings.Contains(err.Error(), "继续使用原来的") || !strings.HasSuffix(got, back+"}") {
		t.Fatalf("%v: %s", err, got)
	}
	got, err = run(dropOwnCertificate, "")
	if err != nil || !strings.HasPrefix(got, `certificate/uninstall_by_name {"name":"wx_channels_download"}|config `) || !strings.Contains(got, `"restart":true`) {
		t.Fatalf("%v: %s", err, got)
	}
	if strings.Contains(got, "mitmproxy") {
		t.Fatal("other certificates must not be touched")
	}
	if got, err = run(dropOwnCertificate, "uninstall_by_name"); err == nil || strings.Contains(got, "config") {
		t.Fatalf("certificate still installed but no longer used: %s", got)
	}
}

func TestConfigNeverInstallsTheSharedCertificate(t *testing.T) {
	file := filepath.Join(t.TempDir(), "config.yaml")
	read := func() string { raw, _ := os.ReadFile(file); return string(raw) }
	if err := prepareConfig(file, defaultConfig); err != nil || !strings.Contains(read(), "skipInstallRootCert: true") {
		t.Fatal("first config would install the shared certificate", err)
	}
	os.WriteFile(file, []byte("proxy:\n    port: 2023\n    skipinstallrootcert: false\n"), 0o600) // as saved by the tool
	if err := prepareConfig(file, defaultConfig); err != nil || read() != "proxy:\n    port: 2023\n    skipinstallrootcert: true\n" {
		t.Fatalf("%v: %q", err, read())
	}
}

func TestConfigNeverUpdatesToTheOfficialTool(t *testing.T) {
	file := filepath.Join(t.TempDir(), "config.yaml")
	read := func() string { raw, _ := os.ReadFile(file); return string(raw) }
	if err := prepareConfig(file, defaultConfig); err != nil || enabledSource.MatchString(updateSection.FindString(read())) {
		t.Fatal("first config allows updates", err)
	}
	// As saved by the tool, with other sections that must stay enabled.
	os.WriteFile(file, []byte("proxy:\n    enabled: true\nupdate:\n    proxy: \"\"\n    sources:\n        - enabled: true\n          type: github\n\nzip:\n    enabled: true\n"), 0o600)
	want := "proxy:\n    enabled: true\nupdate:\n    proxy: \"\"\n    sources:\n        - enabled: false\n          type: github\n\nzip:\n    enabled: true\n"
	if err := prepareConfig(file, defaultConfig); err != nil || read() != want {
		t.Fatalf("%v: %q", err, read())
	}
}

func fakeAPI(reply string) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/api/channels/status":
			io.WriteString(w, `{"data":{"available":false}}`)
		case r.URL.Path == "/api/reply":
			io.WriteString(w, reply)
		case r.URL.Path == "/api/proxy/status":
			io.WriteString(w, `{"code":0,"data":{"certificate":{"name":"mitmproxy","source":"mitmproxy","trusted":`+strconv.FormatBool(os.Getenv("UI_PREVIEW_FRESH") == "")+`,"detail":{"not_after":"2036-07-24T09:43:54Z"}},"system_proxy":{"enabled":true,"matched":true,"current":{"device":"Wi-Fi","hostname":"127.0.0.1","port":"2023"}}}}`)
		case strings.HasSuffix(r.URL.Path, "/login"):
			io.WriteString(w, `{"id":"new"}`)
		case r.URL.Path == "/api/reply/public_url":
			w.WriteHeader(http.StatusBadGateway)
			io.WriteString(w, `{"error":"第三方解析失败"}`)
		default:
			w.WriteHeader(http.StatusNoContent)
		}
	}))
}

func TestHandler(t *testing.T) {
	tool, _ := fakeTool(t, obedient)
	api := fakeAPI(`{"reply":"short","accounts":[],"records":null}`)
	defer api.Close()
	var copied string
	app := httptest.NewServer(newHandler(tool, api.URL, System{
		Copy:      func(text string) bool { copied = text; return true },
		Autostart: func() bool { return true }, SetAutostart: func(bool) error { return errors.New("没有权限") },
	}))
	defer app.Close()
	do := func(method, path, body string) (int, string) {
		req, _ := http.NewRequest(method, app.URL+path, strings.NewReader(body))
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		raw, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(raw)
	}
	state := func() (s struct {
		Running, Ready, Channels, Autostart bool
		Reply                               map[string]any
	}) {
		_, body := do("GET", "/app/state", "")
		json.Unmarshal([]byte(body), &s)
		return
	}

	if s := state(); s.Running || s.Ready || s.Reply != nil {
		t.Fatalf("stopped tool reported as %+v", s)
	}
	if code, body := do("PUT", "/app/running", "true"); code != http.StatusNoContent {
		t.Fatal(code, body)
	}
	if s := state(); !s.Running || !s.Ready || s.Channels || !s.Autostart || s.Reply["reply"] != "short" {
		t.Fatalf("running tool reported as %+v", s)
	}
	if do("POST", "/app/copy", `"https://weixin.qq.com/sph/Abc"`); copied != "https://weixin.qq.com/sph/Abc" {
		t.Fatalf("copied %q", copied)
	}
	if code, body := do("PUT", "/app/autostart", "true"); code != http.StatusInternalServerError || !strings.Contains(body, "没有权限") {
		t.Fatal(code, body)
	}
	if code, _ := do("DELETE", "/api/reply/records", ""); code != http.StatusNoContent {
		t.Fatal("tool API is not reachable through the app:", code)
	}
	if _, body := do("GET", "/", ""); !strings.Contains(body, "最近转发") {
		t.Fatal("interface is not served")
	}
}

// UI_PREVIEW=127.0.0.1:3199 go test -run TestPreview 用假数据在浏览器里看界面。
func TestPreview(t *testing.T) {
	addr := os.Getenv("UI_PREVIEW")
	if addr == "" {
		t.Skip("only for looking at the interface")
	}
	raw, err := os.ReadFile(os.Getenv("UI_PREVIEW_DATA"))
	if err != nil {
		t.Fatal(err)
	}
	tool, _ := fakeTool(t, obedient)
	tool.Start()
	http.ListenAndServe(addr, newHandler(tool, fakeAPI(string(raw)).URL, System{
		Copy: func(string) bool { return true }, OpenWeChat: func() error { return nil },
		Autostart: func() bool { return false }, SetAutostart: func(bool) error { return nil },
	}))
}
