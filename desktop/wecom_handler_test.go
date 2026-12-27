package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestWeComRoutes(t *testing.T) {
	svc := &WeComService{dir: t.TempDir(), toolURL: "http://127.0.0.1:1", http: &http.Client{}, state: wecomStateFile{Replied: map[string]bool{}}}
	tool := &Tool{dir: t.TempDir()}
	h := newHandler(tool, "http://127.0.0.1:1", System{
		Copy: func(string) bool { return true }, OpenWeChat: func() error { return nil }, OpenFolder: func() error { return nil },
		Autostart: func() bool { return false }, SetAutostart: func(bool) error { return nil }, WeCom: svc,
	})
	do := func(method, path, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		return w
	}
	w := do("GET", "/app/wecom", "")
	if w.Code != http.StatusOK {
		t.Fatalf("GET /app/wecom: %d %s", w.Code, w.Body.String())
	}
	var st WeComStatus
	if err := json.Unmarshal(w.Body.Bytes(), &st); err != nil {
		t.Fatal(err)
	}
	if st.Listening || st.Key != "missing" {
		t.Fatalf("unexpected status: %+v", st)
	}
	if w := do("PUT", "/app/wecom/dry-run", "true"); w.Code != http.StatusNoContent || !svc.Status().DryRun {
		t.Fatalf("dry-run toggle failed: %d", w.Code)
	}
	if w := do("DELETE", "/app/wecom/records", ""); w.Code != http.StatusNoContent {
		t.Fatalf("clear records failed: %d", w.Code)
	}
}
