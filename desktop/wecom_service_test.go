package main

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// wecomTestBed is a service with a fake tool, a fake chat window and a plain
// message database holding one single chat per name.
type wecomTestBed struct {
	*WeComService
	t    *testing.T
	db   string
	lid  int
	sent []string

	parsed int // requests to the third-party parser
}

func newWeComTestBed(t *testing.T, publicWorks bool, chats ...string) *wecomTestBed {
	bed := &wecomTestBed{t: t, db: filepath.Join(t.TempDir(), "plain.db")}
	tool := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/profile"):
			fmt.Fprint(w, `{"code":0,"data":{"errCode":0,"data":{"object":{"id":"1"}}}}`)
		case strings.HasSuffix(r.URL.Path, "/share_url"):
			fmt.Fprint(w, `{"code":0,"data":{"errCode":0,"data":{"feedH5Url":"https://weixin.qq.com/sph/A"}}}`)
		case publicWorks:
			bed.parsed++
			fmt.Fprint(w, `{"url":"https://cdn.example.com/a.mp4"}`)
		default:
			w.WriteHeader(http.StatusBadGateway)
			fmt.Fprint(w, `{"error":"解析失败"}`)
		}
	}))
	t.Cleanup(tool.Close)
	bed.WeComService = &WeComService{dir: t.TempDir(), toolURL: tool.URL, http: tool.Client(), send: func(_ context.Context, chat, text string) error {
		bed.sent = append(bed.sent, chat+" "+text)
		return nil
	}}
	bed.sql("CREATE TABLE MESSAGE(LID INTEGER, conv_id INTEGER, sender_id INTEGER, content_type INTEGER, send_time INTEGER, content BLOB); CREATE TABLE CONVERSATION(RID INTEGER, name TEXT, conversationtype INTEGER)")
	bed.sql("INSERT INTO MESSAGE VALUES(0,10006,99,1,0,x'00')") // the user is 99
	for i, name := range chats {
		bed.sql(fmt.Sprintf("INSERT INTO CONVERSATION VALUES(%d,'%s',0)", i+1, name))
	}
	return bed
}

func (b *wecomTestBed) sql(statement string) {
	b.t.Helper()
	if out, err := exec.Command("/usr/bin/sqlite3", b.db, statement).CombinedOutput(); err != nil {
		b.t.Fatalf("%v: %s", err, out)
	}
}

func (b *wecomTestBed) card(chat, sender int) {
	content := appendProtoField(nil, 1, []byte("https://channels.weixin.qq.com/finder-preview/pages/feed?eid=export/abc"))
	content = appendProtoField(content, 3, []byte("[视频号]标题"))
	b.lid++
	b.sql(fmt.Sprintf("INSERT INTO MESSAGE VALUES(%d,%d,%d,13,0,x'%s')", b.lid, chat, sender, hex.EncodeToString(content)))
}

func (b *wecomTestBed) check(want ...string) {
	b.t.Helper()
	if err := b.handleNew(context.Background(), "profile", b.db); err != nil {
		b.t.Fatal(err)
	}
	if got := strings.Join(b.sent, "|"); got != strings.Join(want, "|") {
		b.t.Fatalf("sent %q, want %q", got, want)
	}
	b.sent = nil
}

func TestWeComNeverAnswersOldCards(t *testing.T) {
	bed := newWeComTestBed(t, true, "王敏")
	bed.card(1, 7)
	// The very first read fails: this must not make old cards look new.
	if err := bed.handleNew(context.Background(), "profile", filepath.Join(t.TempDir(), "missing.db")); err == nil {
		t.Fatal("unreadable database was accepted")
	}
	bed.check()
	bed.card(1, 7)
	bed.check("王敏 视频链接：https://weixin.qq.com/sph/A")
	bed.check()
	if got := bed.state.Records; len(got) != 1 || got[0].Status != "replied" || got[0].Title != "标题" || got[0].Error != "" {
		t.Fatalf("records: %+v", got)
	}
	// Another account has its own old messages.
	if err := bed.handleNew(context.Background(), "other", bed.db); err != nil || len(bed.sent) != 0 {
		t.Fatal(err, bed.sent)
	}
}

func TestWeComDoesNotGuessTheRecipient(t *testing.T) {
	bed := newWeComTestBed(t, true, "王敏", "王敏", "赵工")
	bed.check()
	bed.card(1, 7)
	bed.card(3, 99)
	bed.check()
	if got := bed.state.Records; len(got) != 1 || !strings.Contains(got[0].Error, "同名") || got[0].Link == "" {
		t.Fatalf("records: %+v", got)
	}
}

func TestWeComRecognizesTheUser(t *testing.T) {
	const self, other = 1688001, 1688002
	bed := newWeComTestBed(t, true, "王敏", "赵工")
	bed.sql("DELETE FROM MESSAGE")
	bed.check()
	bed.card(1, self) // could be anyone: nothing may be sent
	bed.check()
	if got := bed.state.Records; len(got) != 1 || !strings.Contains(got[0].Error, "认不出") {
		t.Fatalf("records: %+v", got)
	}
	bed.card(2, self) // the only one writing in two single chats
	bed.card(1, other)
	bed.check("王敏 视频链接：https://weixin.qq.com/sph/A")
	bed.sql("DELETE FROM MESSAGE WHERE conv_id=2")
	bed.card(1, self)
	bed.check() // remembered
	if raw, _ := os.ReadFile(bed.stateFile()); !strings.Contains(string(raw), `"profile": 1688001`) {
		t.Fatalf("not saved: %s", raw)
	}
	if bed.parsed != 0 {
		t.Fatal("short links were sent to the third-party parser")
	}
}

func TestWeComPublicLink(t *testing.T) {
	for _, works := range []bool{true, false} {
		bed := newWeComTestBed(t, works, "王敏")
		os.WriteFile(filepath.Join(bed.dir, "reply.json"), []byte(`{"reply":"public"}`), 0o600)
		bed.check()
		bed.card(1, 7)
		link, note := "https://cdn.example.com/a.mp4", ""
		if !works {
			link, note = "https://weixin.qq.com/sph/A", "没拿到公网直链，已改发短链"
		}
		bed.check("王敏 视频链接：" + link)
		if got := bed.state.Records[0]; got.Status != "replied" || got.Error != note {
			t.Fatalf("record: %+v", got)
		}
	}
}

func TestWeComExplainsAMissingLink(t *testing.T) {
	for reply, want := range map[string]string{
		`{"code":400,"msg":"please initialize the client socket connection first"}`:               "电脑微信里没有打开视频号页面",
		`{"code":0,"data":{"errCode":0,"errMsg":"ok","data":{"object":{"id":"1"},"urlList":[]}}}`: "微信没有给出这条视频的短链",
	} {
		tool := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, reply) }))
		s := &WeComService{toolURL: tool.URL, http: tool.Client()}
		if _, _, err := s.resolveSphLink(context.Background(), "export/abc"); err == nil || err.Error() != want {
			t.Fatalf("got %v, want %s", err, want)
		}
		tool.Close()
	}
}

func TestWeComSendsNothingAfterTurningOff(t *testing.T) {
	bed := newWeComTestBed(t, true, "王敏")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	bed.answer(ctx, wecomCard{EID: "export/abc"}, "王敏", nil)
	if len(bed.sent) != 0 || len(bed.state.Records) != 0 {
		t.Fatal("answered after listening was turned off:", bed.sent, bed.state.Records)
	}
}

func TestWeComListeningSurvivesRestart(t *testing.T) {
	t.Setenv("HOME", t.TempDir()) // no WeCom data
	svc := &WeComService{dir: t.TempDir(), http: &http.Client{}}
	enabled := func() bool {
		var state wecomStateFile
		raw, _ := os.ReadFile(svc.stateFile())
		json.Unmarshal(raw, &state)
		return state.Enabled
	}
	svc.state.Enabled = true
	svc.saveStateLocked()
	svc.listening, svc.cancel, svc.stopped = true, func() {}, make(chan struct{})
	time.AfterFunc(50*time.Millisecond, func() { close(svc.stopped) })
	svc.Stop()
	if svc.Status().Listening || !enabled() {
		t.Fatal("quitting the app turned listening off for good")
	}
	svc.SetListening(false)
	if enabled() {
		t.Fatal("turning it off was not remembered")
	}
}

func TestWeComErrorStaysUntilListeningRecovers(t *testing.T) {
	svc := &WeComService{dir: t.TempDir()}
	want := func(step, text string) {
		t.Helper()
		if svc.lastErr != text {
			t.Fatalf("%s: got %q, want %q", step, svc.lastErr, text)
		}
	}
	svc.setErr("扫描失败的原因")
	svc.reportTick(errWeComNoKey)
	want("the reason of a failed scan was replaced", "扫描失败的原因")
	svc.reportTick(errors.New("解密失败"))
	svc.reportTick(errors.New("解密失败"))
	want("listening error is not shown", "解密失败")
	if raw, _ := os.ReadFile(svc.logFile()); strings.Count(string(raw), "解密失败") != 1 {
		t.Fatalf("the same error fills the log: %s", raw)
	}
	svc.reportTick(fmt.Errorf("读取失败：%w", errWeComBusy))
	want("a busy database is not an error", "解密失败")
	svc.reportTick(nil)
	want("error is still shown after recovery", "")
	svc.setErr("还原失败")
	svc.reportTick(nil)
	want("an unrelated error was cleared", "还原失败")
}

func TestWeComCopyAppKeepsTheOldOneOnFailure(t *testing.T) {
	dir := t.TempDir()
	bundle := func(name, version string) string {
		app := filepath.Join(dir, name, "Test.app")
		os.MkdirAll(filepath.Join(app, "Contents", "MacOS"), 0o755)
		os.WriteFile(filepath.Join(app, "Contents", "Info.plist"), []byte(`<?xml version="1.0"?><plist version="1.0"><dict><key>CFBundleExecutable</key><string>t</string><key>CFBundleIdentifier</key><string>test.t</string><key>CFBundleVersion</key><string>`+version+`</string></dict></plist>`), 0o644)
		if out, err := exec.Command("cp", "/bin/echo", filepath.Join(app, "Contents", "MacOS", "t")).CombinedOutput(); err != nil {
			t.Fatal(string(out))
		}
		if out, err := exec.Command("codesign", "--force", "--sign", "-", app).CombinedOutput(); err != nil {
			t.Fatal(string(out))
		}
		return app
	}
	installed, backup := bundle("installed", "1"), bundle("backup", "2")
	if wecomSameVersion(installed, backup) {
		t.Fatal("different versions look the same")
	}
	if err := wecomCopyApp(backup, installed); err != nil || !wecomSameVersion(installed, backup) {
		t.Fatal("not replaced:", err)
	}
	broken := bundle("broken", "3")
	os.WriteFile(filepath.Join(broken, "Contents", "Info.plist"), []byte("changed"), 0o644)
	if err := wecomCopyApp(broken, installed); err == nil || !wecomSameVersion(installed, backup) {
		t.Fatal("a broken copy replaced the working app:", err)
	}
	if left, _ := os.ReadDir(filepath.Dir(installed)); len(left) != 1 {
		t.Fatal("temporary copies were left behind:", left)
	}
}
