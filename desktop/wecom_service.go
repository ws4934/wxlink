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
	Video    string `json:"video,omitempty"` // local playable direct link (tool /play)
	Error    string `json:"error"`
	Status   string `json:"status"` // replied | recorded | error
}

type wecomStateFile struct {
	Enabled bool            `json:"enabled"`
	DryRun  bool            `json:"dry_run"`
	LastLID int64           `json:"last_lid"`
	Records []WeComRecord   `json:"records"`
	Replied map[string]bool `json:"replied"`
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
	LastLID        int64         `json:"last_lid"`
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
	wg        sync.WaitGroup
	http      *http.Client
	hasStamp  bool
	lastMain  fileStamp
	lastWal   fileStamp
}

func NewWeComService(dir, toolURL string) *WeComService {
	s := &WeComService{dir: dir, toolURL: strings.TrimRight(toolURL, "/"), keys: wecomLoadKeys(wecomKeysPath(dir)), http: &http.Client{Timeout: 30 * time.Second}}
	s.state = wecomStateFile{Replied: map[string]bool{}}
	if raw, err := os.ReadFile(s.stateFile()); err == nil {
		_ = json.Unmarshal(raw, &s.state)
	}
	if s.state.Replied == nil {
		s.state.Replied = map[string]bool{}
	}
	if s.state.Enabled {
		go s.SetListening(true)
	}
	return s
}

func (s *WeComService) stateFile() string { return filepath.Join(s.dir, "wecom_state.json") }
func (s *WeComService) logFile() string   { return filepath.Join(s.dir, "wecom.log") }

func (s *WeComService) logEvent(format string, args ...any) {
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
	s.mu.Lock()
	defer s.mu.Unlock()
	info := wecomAppInfo()
	pid, pidErr := wecomFindPID()
	keyState := "missing"
	if _, ok := wecomValidMessagesKeyForCached(s.keys); ok {
		keyState = "ready"
	}
	if s.busy == "scan" {
		keyState = "scanning"
	}
	records := append([]WeComRecord(nil), s.state.Records...)
	if records == nil {
		records = []WeComRecord{}
	}
	return WeComStatus{
		Installed: info.Installed, Running: pidErr == nil, PID: pid,
		Sign: info.State, SignNote: info.Note, Backup: wecomBackupExists(s.dir),
		Key: keyState, Listening: s.listening, Busy: s.busy, Progress: s.progress,
		Error: s.lastErr, DryRun: s.state.DryRun, AXTrusted: wecomAXTrusted(), FullDiskAccess: wecomFullDiskAccess(), ReplyMode: s.replyMode(),
		LastLID: s.state.LastLID, Records: records,
	}
}

func wecomValidMessagesKeyForCached(keys map[string][]byte) ([]byte, bool) {
	key := keys["messages"]
	if len(key) != 16 {
		return nil, false
	}
	profile, err := wecomProfileDir()
	if err != nil {
		return nil, false
	}
	return wecomValidMessagesKey(profile, keys)
}

// ScanKeys starts the memory key scan in the background.
func (s *WeComService) ScanKeys() error {
	s.mu.Lock()
	if s.busy != "" {
		busy := s.busy
		s.mu.Unlock()
		return fmt.Errorf("正在%s，请稍候", busy)
	}
	s.busy = "scan"
	s.progress = "准备扫描企业微信内存…"
	s.mu.Unlock()
	go func() {
		defer func() {
			s.mu.Lock()
			s.busy = ""
			s.mu.Unlock()
		}()
		profile, err := wecomProfileDir()
		if err != nil {
			s.setErr(err.Error())
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
		defer cancel()
		keys, err := wecomScanKeys(ctx, profile, func(msg string) {
			s.mu.Lock()
			s.progress = msg
			s.mu.Unlock()
		})
		if err != nil {
			s.setErr(err.Error())
			s.logEvent("scan failed: %v", err)
			return
		}
		if err := wecomSaveKeys(wecomKeysPath(s.dir), keys); err != nil {
			s.setErr("保存密钥失败：" + err.Error())
			return
		}
		s.mu.Lock()
		s.keys = keys
		s.progress = ""
		s.lastErr = ""
		s.mu.Unlock()
		s.logEvent("keys found")
	}()
	return nil
}

func (s *WeComService) setErr(msg string) {
	s.mu.Lock()
	s.lastErr = msg
	s.mu.Unlock()
}

// Resign backs up (once) and ad-hoc re-signs WeCom with get-task-allow.
func (s *WeComService) Resign() error {
	s.mu.Lock()
	if s.busy != "" {
		busy := s.busy
		s.mu.Unlock()
		return fmt.Errorf("正在%s，请稍候", busy)
	}
	s.busy = "resign"
	s.progress = "准备处理企业微信…"
	s.lastErr = ""
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		s.busy = ""
		s.mu.Unlock()
	}()
	err := wecomResign(s.dir, func(msg string) {
		s.mu.Lock()
		s.progress = msg
		s.mu.Unlock()
	})
	s.mu.Lock()
	s.progress = ""
	s.mu.Unlock()
	if err != nil {
		s.setErr(err.Error())
		s.logEvent("resign failed: %v", err)
		return err
	}
	s.logEvent("resigned WeCom")
	return nil
}

// Restore puts the original signed WeCom app back from backup.
func (s *WeComService) Restore() error {
	s.mu.Lock()
	if s.busy != "" {
		busy := s.busy
		s.mu.Unlock()
		return fmt.Errorf("正在%s，请稍候", busy)
	}
	s.busy = "restore"
	s.progress = "准备还原企业微信…"
	s.lastErr = ""
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		s.busy = ""
		s.mu.Unlock()
	}()
	err := wecomRestore(s.dir, func(msg string) {
		s.mu.Lock()
		s.progress = msg
		s.mu.Unlock()
	})
	s.mu.Lock()
	s.progress = ""
	s.mu.Unlock()
	if err != nil {
		s.setErr(err.Error())
		s.logEvent("restore failed: %v", err)
		return err
	}
	s.logEvent("restored original WeCom")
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
func (s *WeComService) fetchPublicURL(link string) (string, error) {
	if !strings.HasPrefix(link, "https://weixin.qq.com/sph/") {
		return "", errors.New("不是视频号短链")
	}
	raw, err := s.toolGet(s.toolURL + "/api/reply/public_url?link=" + url.QueryEscape(link))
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

// SetListening starts or stops the WAL polling loop.
func (s *WeComService) SetListening(on bool) {
	s.mu.Lock()
	if on == s.listening {
		s.mu.Unlock()
		return
	}
	if !on {
		s.listening = false
		s.state.Enabled = false
		s.saveStateLocked()
		cancel := s.cancel
		s.cancel = nil
		s.mu.Unlock()
		if cancel != nil {
			cancel()
		}
		s.reportTick(nil)
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	s.listening = true
	s.state.Enabled = true
	s.cancel = cancel
	s.lastErr = ""
	s.saveStateLocked()
	s.mu.Unlock()
	if !wecomAXTrusted() {
		wecomAXPromptTrust()
	}
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		s.loop(ctx)
	}()
}

func (s *WeComService) Stop() {
	s.SetListening(false)
	s.wg.Wait()
}

func (s *WeComService) ClearRecords() {
	s.mu.Lock()
	s.state.Records = nil
	s.saveStateLocked()
	s.mu.Unlock()
}

var errWeComNoKey = errors.New("还没有可用的密钥，正在尝试从企业微信内存获取")

// reportTick shows a listening error until listening works again. A missing key
// is left to the scan, which knows the actual reason.
func (s *WeComService) reportTick(err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	switch {
	case errors.Is(err, errWeComNoKey):
	case err != nil:
		s.lastErr, s.tickErr = err.Error(), err.Error()
	case s.tickErr != "":
		if s.lastErr == s.tickErr {
			s.lastErr = ""
		}
		s.tickErr = ""
	}
}

func (s *WeComService) loop(ctx context.Context) {
	// initialize watermark to the newest LID on first run
	s.mu.Lock()
	needInit := s.state.LastLID == 0
	s.mu.Unlock()
	if needInit {
		if err := s.tick(ctx, true); err != nil {
			s.logEvent("init tick: %v", err)
		}
	}
	ticker := time.NewTicker(500 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			err := s.tick(ctx, false)
			s.reportTick(err)
			if err != nil {
				s.logEvent("tick: %v", err)
			}
		}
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

func wecomQuerySelfUID(dbPath string) int64 {
	var rows []struct {
		SenderID string `json:"sender_id"`
	}
	_ = wecomQueryJSON(dbPath, "SELECT CAST(sender_id AS TEXT) AS sender_id FROM MESSAGE WHERE conv_id=10006 AND sender_id NOT IN (0,10006) GROUP BY sender_id ORDER BY COUNT(*) DESC LIMIT 1", &rows)
	if len(rows) == 0 {
		return 0
	}
	v, _ := strconv.ParseInt(rows[0].SenderID, 10, 64)
	return v
}

func wecomQueryMaxLID(dbPath string) int64 {
	var rows []struct {
		LID string `json:"lid"`
	}
	_ = wecomQueryJSON(dbPath, "SELECT CAST(MAX(LID) AS TEXT) AS lid FROM MESSAGE", &rows)
	if len(rows) == 0 {
		return 0
	}
	v, _ := strconv.ParseInt(rows[0].LID, 10, 64)
	return v
}

// resolveSphLink asks the local Channels tool to turn an export id into a sph link.
func (s *WeComService) resolveSphLink(eid string) (link, title string, err error) {
	if !strings.HasPrefix(eid, "export/") {
		return "", "", errors.New("卡片 eid 不是 export/ 形式")
	}
	// 1) eid -> numeric object id
	profileURL := s.toolURL + "/api/channels/feed/profile?eid=" + url.QueryEscape(eid)
	raw, err := s.toolGet(profileURL)
	if err != nil {
		return "", "", fmt.Errorf("视频号工具连接失败：%w", err)
	}
	var wrapper struct {
		Code int             `json:"code"`
		Msg  string          `json:"msg"`
		Data json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(raw, &wrapper); err != nil {
		return "", "", err
	}
	if wrapper.Code != 0 {
		return "", "", errors.New(wrapper.Msg)
	}
	var profile struct {
		ErrCode int    `json:"errCode"`
		ErrMsg  string `json:"errMsg"`
		Data    struct {
			Object struct {
				ID            string `json:"id"`
				ObjectNonceId string `json:"objectNonceId"`
				ObjectDesc    struct {
					Description string `json:"description"`
				} `json:"objectDesc"`
			} `json:"object"`
		} `json:"data"`
	}
	if err := json.Unmarshal(wrapper.Data, &profile); err != nil {
		return "", "", err
	}
	oid := profile.Data.Object.ID
	if oid == "" {
		msg := profile.ErrMsg
		if msg == "" {
			msg = "视频号没有返回作品 ID（电脑微信里需要打开视频号页面）"
		}
		return "", msg, errors.New(msg)
	}
	title = profile.Data.Object.ObjectDesc.Description
	// 2) oid -> sph short link
	shareURL := s.toolURL + "/api/channels/feed/share_url?oid=" + url.QueryEscape(oid)
	raw2, err := s.toolGet(shareURL)
	if err != nil {
		return "", title, fmt.Errorf("视频号工具连接失败：%w", err)
	}
	var wrapper2 struct {
		Code int             `json:"code"`
		Msg  string          `json:"msg"`
		Data json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(raw2, &wrapper2); err != nil {
		return "", title, err
	}
	if wrapper2.Code != 0 {
		return "", title, errors.New(wrapper2.Msg)
	}
	var share struct {
		ErrCode int    `json:"errCode"`
		ErrMsg  string `json:"errMsg"`
		Data    struct {
			FeedH5Url string `json:"feedH5Url"`
		} `json:"data"`
	}
	if err := json.Unmarshal(wrapper2.Data, &share); err != nil {
		return "", title, err
	}
	if share.ErrCode != 0 || share.Data.FeedH5Url == "" {
		msg := share.ErrMsg
		if msg == "" {
			msg = "没有拿到短链"
		}
		return "", title, errors.New(msg)
	}
	return share.Data.FeedH5Url, title, nil
}

func (s *WeComService) toolGet(u string) ([]byte, error) {
	resp, err := s.http.Get(u)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	return body, nil
}

// tick reads the latest WAL snapshot, processes new messages and replies.
func (s *WeComService) tick(ctx context.Context, initOnly bool) error {
	profile, err := wecomProfileDir()
	if err != nil {
		return err
	}
	infoPath := filepath.Join(profile, "Messages1", "Info.db")
	s.mu.Lock()
	key := s.keys["messages"]
	s.mu.Unlock()
	keyOK := false
	if len(key) == 16 {
		_, keyOK = wecomValidMessagesKey(profile, map[string][]byte{"messages": key})
	}
	if !keyOK {
		if initOnly {
			return errors.New("还没有密钥")
		}
		// try to obtain the key automatically
		s.mu.Lock()
		idle := s.busy == ""
		s.mu.Unlock()
		if idle {
			_ = s.ScanKeys()
		}
		return errWeComNoKey
	}
	// Skip the expensive decrypt+query when neither Info.db nor its WAL changed.
	mainStamp, _ := wecomFileStamp(infoPath)
	walStamp, _ := wecomFileStamp(infoPath + "-wal")
	s.mu.Lock()
	unchanged := s.hasStamp && s.lastMain == mainStamp && s.lastWal == walStamp
	s.mu.Unlock()
	if unchanged && !initOnly {
		return nil
	}
	plain, err := wecomDecryptDatabase(infoPath, key)
	if err != nil {
		return err
	}
	snapshot := filepath.Join(s.dir, "wecom-listen.db")
	tmp := snapshot + ".tmp"
	if err := os.WriteFile(tmp, plain, 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp, snapshot); err != nil {
		return err
	}
	mainStamp, _ = wecomFileStamp(infoPath)
	walStamp, _ = wecomFileStamp(infoPath + "-wal")
	s.mu.Lock()
	s.hasStamp, s.lastMain, s.lastWal = true, mainStamp, walStamp
	s.mu.Unlock()
	if initOnly {
		s.mu.Lock()
		s.state.LastLID = wecomQueryMaxLID(snapshot)
		s.saveStateLocked()
		s.mu.Unlock()
		return nil
	}
	s.mu.Lock()
	after := s.state.LastLID
	s.mu.Unlock()
	msgs, err := wecomQueryNewMessages(snapshot, after)
	var convs map[int64]wecomConversation
	if err == nil && len(msgs) > 0 {
		convs, err = wecomQueryConversations(snapshot)
	}
	if err != nil {
		s.mu.Lock()
		s.hasStamp = false // read the same messages again next time
		s.mu.Unlock()
		return err
	}
	if len(msgs) == 0 {
		return nil
	}
	selfUID := wecomQuerySelfUID(snapshot)
	pid, _ := wecomFindPID()
	for _, m := range msgs {
		s.mu.Lock()
		s.state.LastLID = maxInt64(s.state.LastLID, m.LID)
		dryRun := s.state.DryRun
		s.mu.Unlock()
		if ctx.Err() != nil {
			break
		}
		if m.SenderID == selfUID {
			continue
		}
		conv, ok := convs[m.ConvID]
		if !ok || conv.Type != 0 {
			continue
		}
		if m.ConvID == 10006 || m.ConvID == 10004 || m.ConvID == 10031 || m.ConvID == 10120 {
			continue
		}
		if m.ContentType != 13 && !strings.Contains(string(m.Content), "finder-preview/pages/feed") {
			continue
		}
		card, ok := wecomParseCard(m.Content)
		if !ok {
			continue
		}
		record := WeComRecord{Time: time.Now().UnixMilli(), Chat: conv.Name, Title: card.Title, Nickname: card.Nickname, EID: card.EID}
		s.logEvent("card lid=%d chat=%s eid=%s", m.LID, conv.Name, card.EID)
		var link, title string
		var err error
		for attempt := 0; attempt < 3; attempt++ {
			link, title, err = s.resolveSphLink(card.EID)
			if err == nil || ctx.Err() != nil {
				break
			}
			time.Sleep(1500 * time.Millisecond)
		}
		if title != "" && record.Title == "" {
			record.Title = title
		}
		if err != nil {
			record.Error = err.Error()
			record.Status = "error"
			s.addRecord(record)
			s.logEvent("resolve failed lid=%d: %v", m.LID, err)
			continue
		}
		record.Link = link
		// Public direct link from the tool's third-party parser (the same
		// source as the "公网直链" setting for WeChat replies).
		if pub, perr := s.fetchPublicURL(link); perr == nil && pub != "" {
			record.Video = pub
		} else if perr != nil {
			s.logEvent("public direct link failed lid=%d: %v", m.LID, perr)
		}
		if dryRun {
			record.Status = "recorded"
			s.addRecord(record)
			continue
		}
		replyLink := link
		if s.replyMode() == "public" && record.Video != "" {
			replyLink = record.Video
		}
		reply := "视频链接：" + replyLink
		// Background reply: wait briefly if the user is actively using WeCom
		// (we must not steal focus or type into their active conversation).
		for wait := 0; wait < 20 && wecomIsFrontmost(); wait++ {
			if ctx.Err() != nil {
				break
			}
			time.Sleep(500 * time.Millisecond)
		}
		if err := wecomAXSend(pid, conv.Name, reply); err != nil {
			record.Error = err.Error()
			record.Status = "error"
			s.addRecord(record)
			s.logEvent("reply failed lid=%d: %v", m.LID, err)
			continue
		}
		record.Status = "replied"
		s.addRecord(record)
		s.mu.Lock()
		s.state.Replied[strconv.FormatInt(m.LID, 10)] = true
		s.mu.Unlock()
		s.logEvent("replied lid=%d chat=%s link=%s", m.LID, conv.Name, link)
	}
	s.mu.Lock()
	s.saveStateLocked()
	s.mu.Unlock()
	return nil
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

func maxInt64(a, b int64) int64 {
	if a > b {
		return a
	}
	return b
}
