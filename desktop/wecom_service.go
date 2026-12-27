package main

// WeCom message listener + auto reply service.
//
// Pipeline:
//   WeCom local DB (decrypted via wecom_key/wecom_crypto, WAL merged)
//     -> new MESSAGE rows (LID watermark)
//     -> content_type=13 video card -> eid
//     -> local Channels tool: /api/channels/feed/profile?eid=... -> numeric oid
//                             /api/channels/feed/share_url?oid=... -> feedH5Url (sph)
//     -> wecomAXSend (Accessibility, real account) replies in the same chat.

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

const wecomMaxRecords = 200

type WeComRecord struct {
	Time     int64  `json:"time"`
	Chat     string `json:"chat"`
	Title    string `json:"title"`
	Nickname string `json:"nickname"`
	EID      string `json:"eid,omitempty"`
	Link     string `json:"link"`
	Video    string `json:"video,omitempty"` // public direct link
	Error    string `json:"error"`
	Status   string `json:"status"` // replied | recorded | error
}

type wecomStateFile struct {
	Enabled bool             `json:"enabled"`
	DryRun  bool             `json:"dry_run"`
	Records []WeComRecord    `json:"records"`
	Self    map[string]int64 `json:"self,omitempty"` // the user's own ID per profile
}

type WeComStatus struct {
	Installed      bool          `json:"installed"`
	Running        bool          `json:"running"`
	PID            int           `json:"pid"`
	Sign           string        `json:"sign"`
	SignNote       string        `json:"sign_note"`
	Backup         bool          `json:"backup"`
	Key            string        `json:"key"` // ready | missing | scanning
	Listening      bool          `json:"listening"`
	Busy           string        `json:"busy"`
	Progress       string        `json:"progress"`
	Error          string        `json:"error"`
	DryRun         bool          `json:"dry_run"`
	AXTrusted      bool          `json:"ax_trusted"`
	FullDiskAccess bool          `json:"full_disk_access"`
	ReplyMode      string        `json:"reply_mode"`
	Records        []WeComRecord `json:"records"`
}

type WeComService struct {
	mu        sync.Mutex
	dir       string
	toolURL   string
	state     wecomStateFile
	keys      map[string][]byte
	listening bool
	busy      string
	progress  string
	lastErr   string
	tickErr   string // the part of lastErr that came from listening
	cancel    context.CancelFunc
	stopped   chan struct{} // closed when the listening goroutine has ended
	http      *http.Client
	send      func(ctx context.Context, chat, text string) error
	nextScan  time.Time // automatic key scans are far apart, they are expensive

	// Only touched by the listening goroutine.
	baseline string // profile whose older messages have been skipped
	lastLID  int64
	hasStamp bool
	lastMain fileStamp
	lastWal  fileStamp
}

func NewWeComService(dir, toolURL string) *WeComService {
	s := &WeComService{dir: dir, toolURL: strings.TrimRight(toolURL, "/"), keys: wecomLoadKeys(wecomKeysPath(dir)), http: &http.Client{Timeout: 30 * time.Second}, send: wecomSend}
	if raw, err := os.ReadFile(s.stateFile()); err == nil {
		_ = json.Unmarshal(raw, &s.state)
	}
	os.Remove(s.snapshotFile()) // plaintext messages left by a crash
	if s.state.Enabled {
		go s.start()
	}
	return s
}

func (s *WeComService) stateFile() string { return filepath.Join(s.dir, "wecom_state.json") }
func (s *WeComService) logFile() string   { return filepath.Join(s.dir, "wecom.log") }
func (s *WeComService) snapshotFile() string {
	return filepath.Join(s.dir, "wecom-listen.db")
}

func (s *WeComService) logEvent(format string, args ...any) {
	if info, err := os.Stat(s.logFile()); err == nil && info.Size() > 1<<20 {
		os.Rename(s.logFile(), s.logFile()+".old")
	}
	line := time.Now().Format("2006-01-02 15:04:05") + " " + fmt.Sprintf(format, args...) + "\n"
	if f, err := os.OpenFile(s.logFile(), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600); err == nil {
		f.WriteString(line)
		f.Close()
	}
}

func (s *WeComService) saveStateLocked() {
	raw, _ := json.MarshalIndent(s.state, "", "  ")
	tmp := s.stateFile() + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err == nil {
		os.Rename(tmp, s.stateFile())
	}
}

func (s *WeComService) Status() WeComStatus {
	// Slow lookups stay outside the lock so they never hold up a reply.
	info := wecomAppInfo()
	pid, pidErr := wecomFindPID()
	profile, profileErr := wecomProfileDir()
	s.mu.Lock()
	defer s.mu.Unlock()
	keyState := "missing"
	if s.busy == "scan" {
		keyState = "scanning"
	} else if profileErr == nil && wecomValidMessagesKey(profile, s.keys["messages"]) {
		keyState = "ready"
	}
	return WeComStatus{
		Installed: info.Installed, Running: pidErr == nil, PID: pid,
		Sign: info.State, SignNote: info.Note, Backup: wecomBackupExists(s.dir),
		Key: keyState, Listening: s.listening, Busy: s.busy, Progress: s.progress,
		Error: s.lastErr, DryRun: s.state.DryRun, AXTrusted: wecomAXTrusted(), FullDiskAccess: wecomFullDiskAccess(), ReplyMode: s.replyMode(),
		Records: append([]WeComRecord{}, s.state.Records...),
	}
}

var wecomTasks = map[string]string{"scan": "获取密钥", "resign": "处理企业微信", "restore": "还原企业微信"}

// begin claims the service for one of wecomTasks; only one runs at a time.
func (s *WeComService) begin(task string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.busy != "" {
		return fmt.Errorf("正在%s，请稍候", wecomTasks[s.busy])
	}
	s.busy, s.progress = task, "准备"+wecomTasks[task]+"…"
	return nil
}

func (s *WeComService) end() {
	s.mu.Lock()
	s.busy, s.progress = "", ""
	s.mu.Unlock()
}

func (s *WeComService) setProgress(msg string) {
	s.mu.Lock()
	s.progress = msg
	s.mu.Unlock()
}

func (s *WeComService) setErr(msg string) {
	s.mu.Lock()
	s.lastErr = msg
	s.mu.Unlock()
}

// ScanKeys starts the memory key scan in the background. The previous error
// stays visible until a scan succeeds.
func (s *WeComService) ScanKeys() error {
	if err := s.begin("scan"); err != nil {
		return err
	}
	go func() {
		defer s.end()
		if err := s.scanKeys(); err != nil {
			s.setErr(err.Error())
			s.logEvent("scan failed: %v", err)
			return
		}
		s.setErr("")
		s.logEvent("keys found")
	}()
	return nil
}

func (s *WeComService) scanKeys() error {
	profile, err := wecomProfileDir()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	keys, err := wecomScanKeys(ctx, profile, s.setProgress)
	if errors.Is(err, context.DeadlineExceeded) {
		return errors.New("获取密钥超时，请重试")
	}
	if err != nil {
		return err
	}
	if err := wecomSaveKeys(wecomKeysPath(s.dir), keys); err != nil {
		return fmt.Errorf("保存密钥失败：%w", err)
	}
	s.mu.Lock()
	s.keys = keys
	s.mu.Unlock()
	return nil
}

// Resign backs up and ad-hoc re-signs WeCom with get-task-allow.
func (s *WeComService) Resign() error { return s.changeApp("resign", wecomResign) }

// Restore puts the original signed WeCom app back from backup.
func (s *WeComService) Restore() error { return s.changeApp("restore", wecomRestore) }

func (s *WeComService) changeApp(task string, run func(dir string, progress func(string)) error) error {
	if err := s.begin(task); err != nil {
		return err
	}
	defer s.end()
	s.setErr("")
	if err := run(s.dir, s.setProgress); err != nil {
		s.setErr(err.Error())
		s.logEvent("%s failed: %v", task, err)
		return err
	}
	s.logEvent("%s done", task)
	return nil
}

// SetDryRun toggles reply suppression (records are still kept).
func (s *WeComService) SetDryRun(on bool) {
	s.mu.Lock()
	s.state.DryRun = on
	s.saveStateLocked()
	s.mu.Unlock()
}

// replyMode reads the existing "回复内容" setting (short | public) from the
// tool's reply.json in the shared data directory.
func (s *WeComService) replyMode() string {
	raw, err := os.ReadFile(filepath.Join(s.dir, "reply.json"))
	if err != nil {
		return "short"
	}
	var st struct {
		Reply string `json:"reply"`
	}
	if json.Unmarshal(raw, &st) != nil || (st.Reply != "public" && st.Reply != "short") {
		return "short"
	}
	return st.Reply
}

// wecomUnescapeLink repairs JSON/HTML escaped ampersands that sometimes leak
// into links (\u0026 from Go's encoding/json HTML escaping, &amp; from HTML).
func wecomUnescapeLink(raw string) string {
	s := strings.TrimSpace(raw)
	s = strings.ReplaceAll(s, `\u0026`, "&")
	s = strings.ReplaceAll(s, `\u0026amp;`, "&")
	s = strings.ReplaceAll(s, "&amp;", "&")
	return s
}

// fetchPublicURL asks the tool's third-party parser for a public direct link
// (same as the "公网直链" setting for WeChat replies).
func (s *WeComService) fetchPublicURL(ctx context.Context, link string) (string, error) {
	if !strings.HasPrefix(link, "https://weixin.qq.com/sph/") {
		return "", errors.New("不是视频号短链")
	}
	raw, err := s.toolGet(ctx, "/api/reply/public_url?link="+url.QueryEscape(link))
	if err != nil {
		return "", err
	}
	var out struct {
		URL   string `json:"url"`
		Error string `json:"error"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return "", err
	}
	if out.URL == "" {
		if out.Error == "" {
			out.Error = "没有拿到公网直链"
		}
		return "", errors.New(out.Error)
	}
	return wecomUnescapeLink(out.URL), nil
}

// SetListening turns listening on or off and remembers the choice.
func (s *WeComService) SetListening(on bool) {
	s.mu.Lock()
	s.state.Enabled = on
	s.saveStateLocked()
	s.mu.Unlock()
	if on {
		s.start()
	} else {
		s.halt()
	}
}

func (s *WeComService) start() {
	s.mu.Lock()
	if s.listening {
		s.mu.Unlock()
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	previous := s.stopped
	stopped := make(chan struct{})
	s.listening, s.cancel, s.stopped = true, cancel, stopped
	s.lastErr, s.nextScan = "", time.Time{}
	s.mu.Unlock()
	wecomAXPromptTrust()
	go func() {
		defer close(stopped)
		if previous != nil {
			<-previous // never two loops at once
		}
		s.loop(ctx)
	}()
}

func (s *WeComService) halt() {
	s.mu.Lock()
	if s.listening {
		s.listening = false
		s.cancel()
	}
	s.mu.Unlock()
	s.reportTick(nil)
}

// Stop ends listening when the app quits; it resumes on the next start.
func (s *WeComService) Stop() {
	s.halt()
	s.mu.Lock()
	stopped := s.stopped
	s.mu.Unlock()
	if stopped != nil {
		<-stopped
	}
}

func (s *WeComService) ClearRecords() {
	s.mu.Lock()
	s.state.Records = nil
	s.saveStateLocked()
	s.mu.Unlock()
}

var (
	errWeComNoKey = errors.New("还没有可用的密钥")
	errWeComBusy  = errors.New("企业微信正在写入消息")
)

// reportTick shows a listening error until listening works again. A missing key
// is left to the scan, which knows the actual reason; a busy database is simply
// read again.
func (s *WeComService) reportTick(err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	switch {
	case errors.Is(err, errWeComNoKey), errors.Is(err, errWeComBusy):
	case err != nil:
		if err.Error() != s.tickErr {
			s.logEvent("listen: %v", err)
		}
		s.lastErr, s.tickErr = err.Error(), err.Error()
	case s.tickErr != "":
		if s.lastErr == s.tickErr {
			s.lastErr = ""
		}
		s.tickErr = ""
	}
}

func (s *WeComService) loop(ctx context.Context) {
	s.baseline, s.hasStamp = "", false
	pause := 500 * time.Millisecond
	for wecomSleep(ctx, pause) {
		started := time.Now()
		err := s.tick(ctx)
		// A huge database takes longer to read; do not do it all the time.
		pause = min(max(500*time.Millisecond, 4*time.Since(started)), 5*time.Second)
		if ctx.Err() == nil {
			s.reportTick(err)
		}
	}
}

// wecomSleep reports false when ctx ended first.
func wecomSleep(ctx context.Context, d time.Duration) bool {
	select {
	case <-ctx.Done():
		return false
	case <-time.After(d):
		return true
	}
}

type wecomDBMessage struct {
	LID         int64
	ConvID      int64
	SenderID    int64
	ContentType int
	SendTime    int64
	Content     []byte
}

func wecomQueryJSON(dbPath, query string, out any) error {
	// immutable=1 lets sqlite3 read the merged snapshot without creating
	// -wal/-shm files next to it (and works with spaces in the path).
	uri := (&url.URL{Scheme: "file", Path: dbPath, RawQuery: "immutable=1"}).String()
	cmd := exec.Command("/usr/bin/sqlite3", "-readonly", "-json", uri, query)
	var stderr strings.Builder
	cmd.Stderr = &stderr
	outBytes, err := cmd.Output()
	if err != nil {
		return fmt.Errorf("查询企业微信数据库失败：%v %s", err, strings.TrimSpace(stderr.String()))
	}
	trimmed := strings.TrimSpace(string(outBytes))
	if trimmed == "" {
		return nil
	}
	return json.Unmarshal([]byte(trimmed), out)
}

func wecomQueryNewMessages(dbPath string, afterLID int64) ([]wecomDBMessage, error) {
	var rows []struct {
		LID         string `json:"lid"`
		ConvID      string `json:"conv_id"`
		SenderID    string `json:"sender_id"`
		ContentType int    `json:"content_type"`
		SendTime    int64  `json:"send_time"`
		ContentHex  string `json:"content"`
	}
	q := fmt.Sprintf("SELECT CAST(LID AS TEXT) AS lid, CAST(conv_id AS TEXT) AS conv_id, CAST(sender_id AS TEXT) AS sender_id, content_type, send_time, hex(content) AS content FROM MESSAGE WHERE LID > %d ORDER BY LID", afterLID)
	if err := wecomQueryJSON(dbPath, q, &rows); err != nil {
		return nil, err
	}
	out := make([]wecomDBMessage, 0, len(rows))
	for _, r := range rows {
		lid, _ := strconv.ParseInt(r.LID, 10, 64)
		conv, _ := strconv.ParseInt(r.ConvID, 10, 64)
		sender, _ := strconv.ParseInt(r.SenderID, 10, 64)
		content, _ := hex.DecodeString(r.ContentHex)
		out = append(out, wecomDBMessage{LID: lid, ConvID: conv, SenderID: sender, ContentType: r.ContentType, SendTime: r.SendTime, Content: content})
	}
	return out, nil
}

type wecomConversation struct {
	ID   int64
	Name string
	Type int
}

func wecomQueryConversations(dbPath string) (map[int64]wecomConversation, error) {
	var rows []struct {
		ID   string `json:"id"`
		Name string `json:"name"`
		Type int    `json:"type"`
	}
	if err := wecomQueryJSON(dbPath, "SELECT CAST(RID AS TEXT) AS id, name, conversationtype AS type FROM CONVERSATION", &rows); err != nil {
		return nil, err
	}
	out := map[int64]wecomConversation{}
	for _, r := range rows {
		id, _ := strconv.ParseInt(r.ID, 10, 64)
		out[id] = wecomConversation{ID: id, Name: r.Name, Type: r.Type}
	}
	return out, nil
}

func wecomQueryNumber(dbPath, query string) (int64, error) {
	var rows []struct {
		Value string `json:"value"`
	}
	if err := wecomQueryJSON(dbPath, query, &rows); err != nil || len(rows) == 0 {
		return 0, err
	}
	return strconv.ParseInt(rows[0].Value, 10, 64)
}

// wecomQuerySelfUID finds the user: the one writing to the file helper, or the
// only one with messages in several single chats. It returns 0 when neither is
// known yet. Small IDs belong to WeCom itself.
func wecomQuerySelfUID(dbPath string) (int64, error) {
	uid, err := wecomQueryNumber(dbPath, "SELECT CAST(sender_id AS TEXT) AS value FROM MESSAGE WHERE conv_id=10006 AND sender_id NOT IN (0,10006) GROUP BY sender_id ORDER BY COUNT(*) DESC LIMIT 1")
	if err != nil || uid != 0 {
		return uid, err
	}
	return wecomQueryNumber(dbPath, "SELECT CAST(MAX(id) AS TEXT) AS value FROM (SELECT sender_id AS id FROM MESSAGE JOIN CONVERSATION ON RID=conv_id WHERE conversationtype=0 AND sender_id NOT BETWEEN 0 AND 100000 GROUP BY sender_id HAVING COUNT(DISTINCT conv_id)>1) HAVING COUNT(*)=1")
}

func wecomQueryMaxLID(dbPath string) (int64, error) {
	return wecomQueryNumber(dbPath, "SELECT CAST(IFNULL(MAX(LID),0) AS TEXT) AS value FROM MESSAGE")
}

// resolveSphLink asks the local Channels tool to turn an export id into a sph link.
func (s *WeComService) resolveSphLink(ctx context.Context, eid string) (link, title string, err error) {
	var profile struct {
		Object struct {
			ID         string `json:"id"`
			ObjectDesc struct {
				Description string `json:"description"`
			} `json:"objectDesc"`
		} `json:"object"`
	}
	msg, err := s.channels(ctx, "/api/channels/feed/profile?eid="+url.QueryEscape(eid), &profile)
	if err != nil {
		return "", "", err
	}
	if profile.Object.ID == "" {
		if msg == "" {
			msg = "视频号没有返回作品 ID（电脑微信里需要打开视频号页面）"
		}
		return "", "", errors.New(msg)
	}
	title = profile.Object.ObjectDesc.Description
	var share struct {
		FeedH5Url string `json:"feedH5Url"`
	}
	msg, err = s.channels(ctx, "/api/channels/feed/share_url?oid="+url.QueryEscape(profile.Object.ID), &share)
	if err != nil {
		return "", title, err
	}
	if share.FeedH5Url == "" {
		if msg == "" {
			msg = "没有拿到短链"
		}
		return "", title, errors.New(msg)
	}
	return share.FeedH5Url, title, nil
}

// channels calls a Channels endpoint of the tool and decodes the inner data.
// msg is what the Channels page itself complained about, if anything.
func (s *WeComService) channels(ctx context.Context, path string, into any) (msg string, err error) {
	raw, err := s.toolGet(ctx, path)
	if err != nil {
		return "", fmt.Errorf("视频号工具连接失败：%w", err)
	}
	var outer struct {
		Code int             `json:"code"`
		Msg  string          `json:"msg"`
		Data json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(raw, &outer); err != nil {
		return "", err
	}
	if outer.Code != 0 {
		return "", errors.New(outer.Msg)
	}
	var inner struct {
		ErrMsg string          `json:"errMsg"`
		Data   json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(outer.Data, &inner); err != nil {
		return "", err
	}
	if len(inner.Data) == 0 {
		return inner.ErrMsg, nil
	}
	return inner.ErrMsg, json.Unmarshal(inner.Data, into)
}

func (s *WeComService) toolGet(ctx context.Context, path string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.toolURL+path, nil)
	if err != nil {
		return nil, err
	}
	resp, err := s.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		var failure struct {
			Error string `json:"error"`
		}
		if json.Unmarshal(body, &failure) == nil && failure.Error != "" {
			return nil, errors.New(failure.Error)
		}
		return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	return body, nil
}

// tick decrypts the message database when it changed and handles new messages.
func (s *WeComService) tick(ctx context.Context) error {
	profile, err := wecomProfileDir()
	if err != nil {
		return err
	}
	s.mu.Lock()
	key := s.keys["messages"]
	s.mu.Unlock()
	if !wecomValidMessagesKey(profile, key) {
		s.autoScan()
		return errWeComNoKey
	}
	// The stamps are taken before reading, so a message written meanwhile
	// causes another round. They are kept only when everything went well.
	infoPath := filepath.Join(profile, "Messages1", "Info.db")
	mainStamp, _ := wecomFileStamp(infoPath)
	walStamp, _ := wecomFileStamp(infoPath + "-wal")
	if s.hasStamp && s.lastMain == mainStamp && s.lastWal == walStamp {
		return nil
	}
	plain, err := wecomDecryptDatabase(infoPath, key)
	if err != nil {
		return fmt.Errorf("读取企业微信消息库失败：%w", err)
	}
	snapshot := s.snapshotFile()
	defer os.Remove(snapshot) // all messages in plain text, do not leave them around
	if err := os.WriteFile(snapshot, plain, 0o600); err != nil {
		return err
	}
	if err := s.handleNew(ctx, profile, snapshot); err != nil {
		return err
	}
	s.hasStamp, s.lastMain, s.lastWal = true, mainStamp, walStamp
	return nil
}

func (s *WeComService) autoScan() {
	s.mu.Lock()
	due := s.busy == "" && time.Now().After(s.nextScan)
	if due {
		s.nextScan = time.Now().Add(5 * time.Minute)
	}
	s.mu.Unlock()
	if due {
		_ = s.ScanKeys()
	}
}

// handleNew answers the cards that arrived since the last call. The first call
// for an account only notes where its messages end: older cards must never be
// answered.
func (s *WeComService) handleNew(ctx context.Context, profile, snapshot string) error {
	selfUID, err := s.selfUID(profile, snapshot)
	if err != nil {
		return err
	}
	if s.baseline != profile {
		lid, err := wecomQueryMaxLID(snapshot)
		if err != nil {
			return err
		}
		s.baseline, s.lastLID = profile, lid
		return nil
	}
	msgs, err := wecomQueryNewMessages(snapshot, s.lastLID)
	if err != nil || len(msgs) == 0 {
		return err
	}
	convs, err := wecomQueryConversations(snapshot)
	if err != nil {
		return err
	}
	sameName := map[string]int{}
	for _, conv := range convs {
		sameName[conv.Name]++
	}
	for _, m := range msgs {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		s.lastLID = m.LID
		conv, ok := convs[m.ConvID]
		if !ok || conv.Type != 0 || m.SenderID == selfUID || wecomSystemChats[m.ConvID] {
			continue
		}
		if m.ContentType != 13 && !strings.Contains(string(m.Content), "finder-preview/pages/feed") {
			continue
		}
		if card, ok := wecomParseCard(m.Content); ok {
			s.logEvent("card lid=%d chat=%s eid=%s", m.LID, conv.Name, card.EID)
			var doubt error
			if selfUID == 0 {
				doubt = errors.New("还认不出哪些消息是你自己发的，没有自动回复。给企业微信的「文件传输助手」发一条消息就好")
			} else if sameName[conv.Name] > 1 {
				doubt = errors.New("有同名的会话，分不清该回给谁，没有自动回复")
			}
			s.answer(ctx, card, conv.Name, doubt)
		}
	}
	return nil
}

// selfUID remembers the user's ID, so it stays known when messages are deleted.
func (s *WeComService) selfUID(profile, snapshot string) (int64, error) {
	name := filepath.Base(profile)
	s.mu.Lock()
	uid := s.state.Self[name]
	s.mu.Unlock()
	if uid != 0 {
		return uid, nil
	}
	uid, err := wecomQuerySelfUID(snapshot)
	if err != nil || uid == 0 {
		return 0, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.state.Self == nil {
		s.state.Self = map[string]int64{}
	}
	s.state.Self[name] = uid
	s.saveStateLocked()
	return uid, nil
}

// File helper, mail, drive and news.
var wecomSystemChats = map[int64]bool{10006: true, 10004: true, 10031: true, 10120: true}

// answer turns a card into a link, replies in the chat and records the result.
// With a doubt about the card it is only recorded. Nothing is sent or recorded
// once ctx has ended.
func (s *WeComService) answer(ctx context.Context, card wecomCard, chat string, doubt error) {
	record := WeComRecord{Time: time.Now().UnixMilli(), Chat: chat, Title: strings.TrimPrefix(card.Title, "[视频号]"), Nickname: card.Nickname, EID: card.EID}
	finish := func(status string, err error) {
		record.Status = status
		if err != nil {
			record.Error = err.Error()
		}
		s.addRecord(record)
		s.logEvent("%s chat=%s link=%s %s", status, chat, record.Link, record.Error)
	}

	link, title, err := s.resolveSphLink(ctx, card.EID)
	for attempt := 1; err != nil && attempt < 3 && wecomSleep(ctx, 1500*time.Millisecond); attempt++ {
		link, title, err = s.resolveSphLink(ctx, card.EID)
	}
	if ctx.Err() != nil {
		return
	}
	if record.Title == "" {
		record.Title = title
	}
	if err != nil {
		finish("error", err)
		return
	}
	record.Link = link
	s.mu.Lock()
	dryRun := s.state.DryRun
	s.mu.Unlock()
	if dryRun {
		finish("recorded", nil)
		return
	}
	if doubt != nil {
		finish("error", doubt)
		return
	}
	text := link
	var note error
	if s.replyMode() == "public" {
		// Same source as the "公网直链" setting for WeChat replies.
		if video, err := s.fetchPublicURL(ctx, link); err == nil {
			text, record.Video = video, video
		} else {
			s.logEvent("public link failed: %v", err)
			note = errors.New("没拿到公网直链，已改发短链")
		}
	}
	if err := s.send(ctx, chat, "视频链接："+text); err != nil {
		if ctx.Err() == nil {
			finish("error", err)
		}
		return
	}
	finish("replied", note)
}

// wecomSend replies as the logged-in member. It waits briefly while the user is
// working in WeCom, because switching chats would disturb them.
func wecomSend(ctx context.Context, chat, text string) error {
	for wait := 0; wait < 20 && wecomIsFrontmost(); wait++ {
		if !wecomSleep(ctx, 500*time.Millisecond) {
			break
		}
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	pid, err := wecomFindPID()
	if err != nil {
		return err
	}
	return wecomAXSend(pid, chat, text)
}

func (s *WeComService) addRecord(record WeComRecord) {
	s.mu.Lock()
	s.state.Records = append([]WeComRecord{record}, s.state.Records...)
	if len(s.state.Records) > wecomMaxRecords {
		s.state.Records = s.state.Records[:wecomMaxRecords]
	}
	s.saveStateLocked()
	s.mu.Unlock()
}
