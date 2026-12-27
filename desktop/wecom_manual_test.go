package main

// Manual/live tests for the WeCom integration. Skipped unless WECOM_LIVE_TEST=1.

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func liveKeys(t *testing.T) map[string][]byte {
	t.Helper()
	raw, err := os.ReadFile("/tmp/vd_probe/tzwecom/decrypt/macos/wxwork_keys.json")
	if err != nil {
		t.Skip("no cached keys:", err)
	}
	var stored map[string]string
	if err := json.Unmarshal(raw, &stored); err != nil {
		t.Fatal(err)
	}
	out := map[string][]byte{}
	for k, v := range stored {
		key, _ := hexDecode(v)
		out[k] = key
	}
	return out
}

func hexDecode(s string) ([]byte, error) {
	out := make([]byte, len(s)/2)
	for i := 0; i < len(out); i++ {
		hi, _ := unhex(s[i*2])
		lo, _ := unhex(s[i*2+1])
		out[i] = hi<<4 | lo
	}
	return out, nil
}

func TestLiveDecryptAndParseCard(t *testing.T) {
	if os.Getenv("WECOM_LIVE_TEST") == "" {
		t.Skip("set WECOM_LIVE_TEST=1")
	}
	profile, err := wecomProfileDir()
	if err != nil {
		t.Skip(err)
	}
	keys := liveKeys(t)
	infoPath := filepath.Join(profile, "Messages1", "Info.db")
	plain, err := wecomDecryptDatabase(infoPath, keys["messages"])
	if err != nil {
		t.Fatal("decrypt:", err)
	}
	if !strings.HasPrefix(string(plain), "SQLite format 3\x00") {
		t.Fatal("not a sqlite db")
	}
	dir := t.TempDir()
	db := filepath.Join(dir, "Info.db")
	if err := os.WriteFile(db, plain, 0o600); err != nil {
		t.Fatal(err)
	}
	var rows []struct {
		LID     string `json:"lid"`
		Content string `json:"content"`
	}
	if err := wecomQueryJSON(db, "SELECT CAST(LID AS TEXT) AS lid, hex(content) AS content FROM MESSAGE WHERE content_type=13", &rows); err != nil {
		t.Fatal("query:", err)
	}
	t.Logf("decrypted db bytes=%d card rows=%d", len(plain), len(rows))
	if len(rows) == 0 {
		t.Fatal("no card rows found in decrypted snapshot")
	}
	found := false
	for _, r := range rows {
		content, _ := hexDecode(r.Content)
		card, ok := wecomParseCard(content)
		if !ok {
			continue
		}
		t.Logf("lid=%s eid=%s… title=%s nickname=%s", r.LID, card.EID[:20], card.Title, card.Nickname)
		if strings.HasPrefix(card.EID, "export/") && card.Nickname != "" {
			found = true
		}
	}
	if !found {
		t.Fatal("no card parsed")
	}
}

func TestLiveAXSendToFileHelper(t *testing.T) {
	if os.Getenv("WECOM_LIVE_TEST") == "" {
		t.Skip("set WECOM_LIVE_TEST=1")
	}
	pid, err := wecomFindPID()
	if err != nil {
		t.Skip(err)
	}
	if !wecomAXTrusted() {
		t.Skip("accessibility not trusted for test binary")
	}
	text := "wxlink go ax test " + timeNow()
	if err := wecomAXSend(pid, "文件传输助手", text); err != nil {
		t.Fatal("ax send:", err)
	}
	t.Log("sent:", text)
}

func timeNow() string {
	return strings.ReplaceAll(strings.ReplaceAll(jsonTime(), "T", " "), "\"", "")
}

func jsonTime() string {
	out, _ := exec.Command("date", "+%H:%M:%S").Output()
	return strings.TrimSpace(string(out))
}

func TestLiveServiceDryRun(t *testing.T) {
	if os.Getenv("WECOM_LIVE_TEST") == "" {
		t.Skip("set WECOM_LIVE_TEST=1")
	}
	profile, err := wecomProfileDir()
	if err != nil {
		t.Skip(err)
	}
	dir := t.TempDir()
	keys := liveKeys(t)
	if err := wecomSaveKeys(wecomKeysPath(dir), keys); err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/channels/feed/profile":
			io.WriteString(w, `{"code":0,"msg":"成功","data":{"errCode":0,"errMsg":"","data":{"object":{"id":"1234567890123456789","objectNonceId":"nonce","objectDesc":{"description":"测试标题","media":[{"url":"https://finder.video.qq.com/v?encfilekey=a+b","urlToken":"&token=c%2Fd","decodeKey":"123"}]}}}}}`)
		case "/api/channels/feed/share_url":
			io.WriteString(w, `{"code":0,"msg":"成功","data":{"errCode":0,"errMsg":"","data":{"feedH5Url":"https://weixin.qq.com/sph/TESTCODE"}}}`)
		case "/api/reply/public_url":
			io.WriteString(w, `{"url":"https://cdn.example.com/public.mp4"}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	svc := &WeComService{dir: dir, toolURL: server.URL, keys: wecomLoadKeys(wecomKeysPath(dir)), http: server.Client(), state: wecomStateFile{DryRun: true}, baseline: profile, lastLID: 7724078737225514090}
	if err := svc.tick(context.Background()); err != nil {
		t.Fatal("tick:", err)
	}
	st := svc.Status()
	t.Logf("records=%d lastLID=%d", len(st.Records), svc.lastLID)
	for _, r := range st.Records {
		t.Logf("record chat=%s title=%s link=%s video=%s status=%s err=%s", r.Chat, r.Title, r.Link, r.Video, r.Status, r.Error)
	}
	if len(st.Records) == 0 || st.Records[0].Link != "https://weixin.qq.com/sph/TESTCODE" || st.Records[0].Status != "recorded" {
		t.Fatalf("unexpected records: %+v", st.Records)
	}
	if st.Records[0].Video != "https://cdn.example.com/public.mp4" {
		t.Fatalf("expected public direct link, got %q", st.Records[0].Video)
	}
}

func TestLiveScanKeys(t *testing.T) {
	if os.Getenv("WECOM_LIVE_TEST") == "" {
		t.Skip("set WECOM_LIVE_TEST=1")
	}
	profile, err := wecomProfileDir()
	if err != nil {
		t.Fatal(err)
	}
	keys, err := wecomScanKeys(context.Background(), profile, func(msg string) { t.Log(msg) })
	if err != nil {
		t.Fatal("scan:", err)
	}
	if keys["messages"] == nil {
		t.Fatalf("messages key missing (got %d keys)", len(keys))
	}
	// save into the app data dir so the desktop app can use them right away
	home, _ := os.UserHomeDir()
	appDir := filepath.Join(home, "Library", "Application Support", "wxlink")
	if err := wecomSaveKeys(wecomKeysPath(appDir), keys); err != nil {
		t.Fatal("save keys:", err)
	}
	t.Log("saved keys to app dir")
}

func TestLiveServiceStatus(t *testing.T) {
	if os.Getenv("WECOM_LIVE_TEST") == "" {
		t.Skip("set WECOM_LIVE_TEST=1")
	}
	home, _ := os.UserHomeDir()
	svc := NewWeComService(filepath.Join(home, "Library", "Application Support", "wxlink"), "http://127.0.0.1:2022")
	st := svc.Status()
	t.Logf("installed=%v running=%v sign=%s key=%s listening=%v ax=%v", st.Installed, st.Running, st.Sign, st.Key, st.Listening, st.AXTrusted)
	if st.Key != "ready" || st.Sign != "ready" || !st.Installed {
		t.Fatalf("unexpected status: %+v", st)
	}
}
