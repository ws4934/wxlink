package main

import (
	"embed"
	"encoding/json"
	"io"
	"io/fs"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"os/exec"
	"time"
)

//go:embed ui
var ui embed.FS

// System is what the interface needs from the desktop.
type System struct {
	Copy         func(text string) bool
	OpenWeChat   func() error
	OpenFolder   func() error
	Autostart    func() bool
	SetAutostart func(on bool) error
	WeCom        *WeComService
	Updates      *Updates
}

func newHandler(tool *Tool, toolURL string, system System) http.Handler {
	target, _ := url.Parse(toolURL)
	client := &http.Client{Timeout: 3 * time.Second}
	get := func(path string, into any) bool {
		resp, err := client.Get(toolURL + path)
		if err != nil {
			return false
		}
		defer resp.Body.Close()
		return resp.StatusCode == http.StatusOK && json.NewDecoder(resp.Body).Decode(into) == nil
	}

	mux := http.NewServeMux()
	files, _ := fs.Sub(ui, "ui")
	mux.Handle("/", http.FileServerFS(files))
	mux.Handle("/api/", httputil.NewSingleHostReverseProxy(target))

	mux.HandleFunc("GET /app/state", func(w http.ResponseWriter, _ *http.Request) {
		running, lastError := tool.Status()
		var channels struct {
			Data struct {
				Available bool `json:"available"`
			} `json:"data"`
		}
		var reply json.RawMessage
		ready := running && get("/api/channels/status", &channels) && get("/api/reply", &reply)
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{
			"running": running, "ready": ready, "error": lastError,
			"channels": channels.Data.Available, "reply": reply, "autostart": system.Autostart(),
		})
	})
	mux.HandleFunc("PUT /app/running", toggle(func(on bool) error {
		if on {
			return tool.Start()
		}
		tool.Stop()
		return nil
	}))
	mux.HandleFunc("PUT /app/autostart", toggle(system.SetAutostart))
	mux.HandleFunc("POST /app/wechat", func(w http.ResponseWriter, _ *http.Request) { finish(w, system.OpenWeChat()) })
	mux.HandleFunc("POST /app/certificate/own", func(w http.ResponseWriter, _ *http.Request) { finish(w, useOwnCertificate(toolURL)) })
	mux.HandleFunc("DELETE /app/certificate/own", func(w http.ResponseWriter, _ *http.Request) { finish(w, dropOwnCertificate(toolURL)) })
	mux.HandleFunc("GET /app/log", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		io.WriteString(w, tool.Log())
	})
	mux.HandleFunc("POST /app/folder", func(w http.ResponseWriter, _ *http.Request) { finish(w, system.OpenFolder()) })
	if updates := system.Updates; updates != nil {
		mux.HandleFunc("GET /app/update", func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			json.NewEncoder(w).Encode(updates.Status())
		})
		mux.HandleFunc("POST /app/update", func(w http.ResponseWriter, _ *http.Request) { finish(w, updates.Check()) })
		mux.HandleFunc("POST /app/update/restart", func(w http.ResponseWriter, _ *http.Request) { finish(w, updates.Restart()) })
	}
	if wecom := system.WeCom; wecom != nil {
		mux.HandleFunc("GET /app/wecom", func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			json.NewEncoder(w).Encode(wecom.Status())
		})
		mux.HandleFunc("POST /app/wecom/scan", func(w http.ResponseWriter, _ *http.Request) { finish(w, wecom.ScanKeys()) })
		mux.HandleFunc("POST /app/wecom/resign", func(w http.ResponseWriter, _ *http.Request) { finish(w, wecom.Resign()) })
		mux.HandleFunc("POST /app/wecom/restore", func(w http.ResponseWriter, _ *http.Request) { finish(w, wecom.Restore()) })
		mux.HandleFunc("PUT /app/wecom/listening", toggle(func(on bool) error {
			wecom.SetListening(on)
			return nil
		}))
		mux.HandleFunc("PUT /app/wecom/dry-run", toggle(func(on bool) error {
			wecom.SetDryRun(on)
			return nil
		}))
		mux.HandleFunc("DELETE /app/wecom/records", func(w http.ResponseWriter, _ *http.Request) {
			wecom.ClearRecords()
			w.WriteHeader(http.StatusNoContent)
		})
		mux.HandleFunc("POST /app/wecom/permissions/full-disk", func(w http.ResponseWriter, _ *http.Request) {
			finish(w, exec.Command("open", "x-apple.systempreferences:com.apple.preference.security?Privacy_AllFiles").Run())
		})
		mux.HandleFunc("POST /app/wecom/permissions/accessibility", func(w http.ResponseWriter, _ *http.Request) {
			wecomAXPromptTrust()
			exec.Command("open", "x-apple.systempreferences:com.apple.preference.security?Privacy_Accessibility").Run()
			w.WriteHeader(http.StatusNoContent)
		})
		mux.HandleFunc("GET /app/wecom/log", func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			raw, _ := os.ReadFile(wecom.logFile())
			io.WriteString(w, string(raw))
		})
	}
	mux.HandleFunc("POST /app/copy", func(w http.ResponseWriter, r *http.Request) {
		var text string
		if json.NewDecoder(r.Body).Decode(&text) != nil || !system.Copy(text) {
			http.Error(w, "复制失败", http.StatusInternalServerError)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	return mux
}

func toggle(set func(on bool) error) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var on bool
		if err := json.NewDecoder(r.Body).Decode(&on); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		finish(w, set(on))
	}
}

func finish(w http.ResponseWriter, err error) {
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
