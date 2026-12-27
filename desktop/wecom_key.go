package main

// WeCom (macOS) memory key finder + profile discovery.
//
// The WeCom client keeps a 16-byte raw key for each wxSQLite3 database in its
// process memory. After the app has been ad-hoc re-signed with get-task-allow
// (see wecom_resign.go), task_for_pid lets us read its memory read-only and
// try every 16-byte window against the first encrypted page of each database.
// Ported from tzwkb/wecom-agent find_key_fast.py + validate.c; pure Go.

import (
	"context"
	"crypto/aes"
	"crypto/md5"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unsafe"

	"github.com/ebitengine/purego"
)

var (
	wecomPuregoOnce sync.Once
	wecomPuregoErr  error
	wecomTaskSelf   uint32
	wecomTaskForPID func(self uint32, pid int32, task *uint32) int32
	wecomVMRegion   func(task uint32, address *uint64, size *uint64, flavor int32, info unsafe.Pointer, infoCnt *uint32, objectName *uint32) int32
	wecomVMRead     func(task uint32, address uint64, size uint64, data unsafe.Pointer, outSize *uint64) int32
)

func wecomInitMach() error {
	wecomPuregoOnce.Do(func() {
		handle, err := purego.Dlopen("/usr/lib/libSystem.B.dylib", purego.RTLD_LAZY|purego.RTLD_GLOBAL)
		if err != nil {
			wecomPuregoErr = err
			return
		}
		purego.RegisterLibFunc(&wecomTaskForPID, handle, "task_for_pid")
		purego.RegisterLibFunc(&wecomVMRegion, handle, "mach_vm_region")
		purego.RegisterLibFunc(&wecomVMRead, handle, "mach_vm_read_overwrite")
		sym, err := purego.Dlsym(handle, "mach_task_self_")
		if err != nil {
			wecomPuregoErr = err
			return
		}
		wecomTaskSelf = *(*uint32)(unsafe.Pointer(sym))
	})
	return wecomPuregoErr
}

// wecomFullDiskAccess reports whether the app can read WeCom's container.
// (A missing directory means WeCom has never logged in, not a permission error.)
func wecomFullDiskAccess() bool {
	home, err := os.UserHomeDir()
	if err != nil {
		return false
	}
	base := filepath.Join(home, "Library", "Containers", "com.tencent.WeWorkMac", "Data", "Documents", "Profiles")
	_, err = os.ReadDir(base)
	if err == nil || os.IsNotExist(err) {
		return true
	}
	return !os.IsPermission(err)
}

// wecomProfileDir returns the WeCom account profile directory that contains
// Messages1/Info.db.
func wecomProfileDir() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	base := filepath.Join(home, "Library", "Containers", "com.tencent.WeWorkMac", "Data", "Documents", "Profiles")
	entries, err := os.ReadDir(base)
	if err != nil {
		if os.IsPermission(err) {
			return "", errors.New("没有「完全磁盘访问权限」：请在 系统设置 → 隐私与安全性 → 完全磁盘访问权限 里勾选「视频号转链接」，然后重试")
		}
		return "", fmt.Errorf("找不到企业微信数据目录：%w", err)
	}
	best, bestTime := "", time.Time{}
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		dir := filepath.Join(base, e.Name())
		info, err := os.Stat(filepath.Join(dir, "Messages1", "Info.db"))
		if err != nil {
			continue
		}
		if best == "" || info.ModTime().After(bestTime) {
			best, bestTime = dir, info.ModTime()
		}
	}
	if best == "" {
		return "", errors.New("企业微信还没有登录过（找不到 Messages1/Info.db）")
	}
	return best, nil
}

type wecomKeyTarget struct {
	name     string
	rel      string
	required bool
	page1    []byte
	frag     [8]byte
	cb0      [16]byte
	iv       [16]byte
	found    atomic.Bool
	mu       sync.Mutex
	key      [16]byte
}

var wecomKeyDBs = []struct {
	name, rel string
	required  bool
}{
	{"messages", "Messages1/Info.db", true},
	{"session", "Messages1/Session.db", false},
	{"contact", "Contact/Contact.db", false},
}

func wecomKeysPath(dir string) string { return filepath.Join(dir, "wecom_keys.json") }

func wecomLoadKeys(path string) map[string][]byte {
	out := map[string][]byte{}
	raw, err := os.ReadFile(path)
	if err != nil {
		return out
	}
	var stored map[string]string
	if json.Unmarshal(raw, &stored) != nil {
		return out
	}
	for k, v := range stored {
		if b, err := hex.DecodeString(v); err == nil && len(b) == 16 {
			out[k] = b
		}
	}
	return out
}

func wecomSaveKeys(path string, keys map[string][]byte) error {
	stored := map[string]string{}
	for k, v := range keys {
		stored[k] = hex.EncodeToString(v)
	}
	raw, _ := json.MarshalIndent(stored, "", "  ")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// wecomValidMessagesKey returns the cached key that decrypts the current Info.db.
func wecomValidMessagesKey(profile string, keys map[string][]byte) ([]byte, bool) {
	key := keys["messages"]
	if len(key) != 16 {
		return nil, false
	}
	page1, err := wecomReadPage1(filepath.Join(profile, "Messages1", "Info.db"))
	if err != nil {
		return nil, false
	}
	return key, wecomVerifyKey(key, page1)
}

func wecomReadPage1(path string) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	buf := make([]byte, wecomPageSize)
	n, err := f.Read(buf)
	if err != nil || n < wecomPageSize {
		return nil, errors.New("database page 1 is incomplete")
	}
	return buf, nil
}

// wecomFindPID returns the running WeCom main process id.
func wecomFindPID() (int, error) {
	out, err := exec.Command("pgrep", "-f", "/Applications/企业微信.app/Contents/MacOS/企业微信").Output()
	if err != nil {
		return 0, errors.New("企业微信没有运行")
	}
	for _, field := range strings.Fields(string(out)) {
		if pid, err := strconv.Atoi(field); err == nil && pid > 0 {
			return pid, nil
		}
	}
	return 0, errors.New("企业微信没有运行")
}

func wecomProcessRunning(pid int) bool {
	if pid <= 0 {
		return false
	}
	return exec.Command("ps", "-p", strconv.Itoa(pid)).Run() == nil
}

// wecomPassesCandidate is the cheap entropy prefilter from validate.c: the raw
// key is high-entropy binary, so text/pointers are rejected before MD5+AES.
func wecomPassesCandidate(w []byte) bool {
	var seen [4]uint64
	distinct, nonASCII := 0, 0
	for _, b := range w {
		idx, bit := b>>6, uint64(1)<<(b&63)
		if seen[idx]&bit == 0 {
			seen[idx] |= bit
			distinct++
		}
		if b < 0x20 || b > 0x7e {
			nonASCII++
		}
	}
	return distinct >= 11 && nonASCII >= 3
}

type wecomScanState struct {
	targets []*wecomKeyTarget
}

// done reports whether all required keys (currently only the messages key,
// which is all the listener needs) have been found.
func (s *wecomScanState) done() bool {
	for _, t := range s.targets {
		if t.required && !t.found.Load() {
			return false
		}
	}
	return true
}

func (s *wecomScanState) tryCandidate(w []byte) {
	if !wecomPassesCandidate(w) {
		return
	}
	s.tryKeyWindow(w)
}

// tryKeyWindow checks one 16-byte window that already passed the entropy
// prefilter: page key = MD5(w || 01000000 || "sAlT"), then AES block decrypt
// of the first cipher block of page 1 compared with the plaintext header
// fragment (same math as tzwkb validate.c).
func (s *wecomScanState) tryKeyWindow(w []byte) {
	if s.done() {
		return
	}
	var mat [24]byte
	copy(mat[:16], w)
	mat[16] = 1
	mat[20], mat[21], mat[22], mat[23] = 's', 'A', 'l', 'T'
	pk := md5.Sum(mat[:])
	block, err := aes.NewCipher(pk[:])
	if err != nil {
		return
	}
	for _, t := range s.targets {
		if t.found.Load() {
			continue
		}
		var pt [16]byte
		block.Decrypt(pt[:], t.cb0[:])
		ok := true
		for i := 0; i < 8; i++ {
			if pt[i]^t.iv[i] != t.frag[i] {
				ok = false
				break
			}
		}
		if !ok {
			continue
		}
		t.mu.Lock()
		if !t.found.Load() {
			copy(t.key[:], w)
			t.found.Store(true)
		}
		t.mu.Unlock()
	}
}

// scanRange slides a 16-byte window over buf while maintaining the distinct
// byte count and non-ASCII count incrementally (O(1) per window instead of
// re-scanning 16 bytes for every offset), then runs MD5+AES only on windows
// that pass the entropy filter.
func (s *wecomScanState) scanRange(buf []byte, stride int) {
	n := len(buf)
	if stride < 1 {
		stride = 1
	}
	if n < 16 {
		return
	}
	var freq [256]int
	distinct, nonASCII := 0, 0
	add := func(b byte) {
		if freq[b] == 0 {
			distinct++
		}
		freq[b]++
		if b < 0x20 || b > 0x7e {
			nonASCII++
		}
	}
	rem := func(b byte) {
		freq[b]--
		if freq[b] == 0 {
			distinct--
		}
		if b < 0x20 || b > 0x7e {
			nonASCII--
		}
	}
	for i := 0; i < 16; i++ {
		add(buf[i])
	}
	for off := 0; off+16 <= n; off++ {
		if off > 0 {
			rem(buf[off-1])
			add(buf[off+15])
		}
		if off%stride == 0 && distinct >= 11 && nonASCII >= 3 {
			s.tryKeyWindow(buf[off : off+16])
		}
	}
}

func (s *wecomScanState) scanBuffer(buf []byte, stride int) {
	const chunk = 4 << 20
	workers := 8
	if n := len(buf) / (1 << 20); n < workers {
		workers = n
	}
	if workers < 1 {
		workers = 1
	}
	jobs := make(chan int, workers)
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for start := range jobs {
				if s.done() {
					continue
				}
				end := start + chunk
				if end > len(buf) {
					end = len(buf)
				}
				if end < len(buf) {
					end += 15
				}
				s.scanRange(buf[start:end], stride)
			}
		}()
	}
	for start := 0; start < len(buf); start += chunk {
		if s.done() {
			break
		}
		jobs <- start
	}
	close(jobs)
	wg.Wait()
}

// wecomScanKeys reads WeCom memory and finds the raw keys for the messages,
// session and contact databases. It can take about a minute.
func wecomScanKeys(ctx context.Context, profile string, progress func(string)) (map[string][]byte, error) {
	pid, err := wecomFindPID()
	if err != nil {
		return nil, err
	}
	state := &wecomScanState{}
	iv := wecomIV(1)
	for _, db := range wecomKeyDBs {
		page1, err := wecomReadPage1(filepath.Join(profile, filepath.FromSlash(db.rel)))
		if err != nil {
			if db.required {
				return nil, fmt.Errorf("%s: %w", db.name, err)
			}
			continue
		}
		if !wecomHasPlainHeaderFragment(page1) {
			if db.required {
				return nil, fmt.Errorf("%s 数据库格式不认识（没有明文 SQLite 头片段）", db.name)
			}
			continue
		}
		t := &wecomKeyTarget{name: db.name, rel: db.rel, required: db.required, page1: page1, iv: iv}
		copy(t.frag[:], page1[16:24])
		copy(t.cb0[:8], page1[8:16])
		copy(t.cb0[8:], page1[24:32])
		state.targets = append(state.targets, t)
	}
	if err := wecomInitMach(); err != nil {
		return nil, err
	}
	var task uint32
	if r := wecomTaskForPID(wecomTaskSelf, int32(pid), &task); r != 0 {
		return nil, errors.New("读取企业微信内存被拒绝：需要先在本软件里点「处理企业微信」（重签并授权）")
	}

	start := time.Now()
	var scanned uint64
	var regions int
	// Keys live in writable heap memory and are 4-byte aligned in practice, so
	// first scan writable regions at 4-byte stride (about 4x fewer candidates)
	// and only fall back to a full unaligned scan when that finds nothing.
	for phase, stride := range []int{4, 1} {
		if state.done() {
			break
		}
		addr := uint64(0)
		var info [10]int32
		for {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			size := uint64(0)
			cnt := uint32(10)
			obj := uint32(0)
			if r := wecomVMRegion(task, &addr, &size, 9, unsafe.Pointer(&info[0]), &cnt, &obj); r != 0 {
				break
			}
			if size > 0 && size < 300*1024*1024 && info[0]&2 != 0 {
				buf := make([]byte, size)
				var got uint64
				if wecomVMRead(task, addr, size, unsafe.Pointer(&buf[0]), &got) == 0 {
					state.scanBuffer(buf[:got], stride)
					scanned += got
					regions++
					if regions%100 == 0 && progress != nil {
						progress(fmt.Sprintf("正在扫描企业微信内存（第 %d 轮）：%d MB，%d 个区域", phase+1, scanned>>20, regions))
					}
				}
			}
			addr += size
			if state.done() {
				break
			}
		}
	}
	keys := map[string][]byte{}
	for _, t := range state.targets {
		if !t.found.Load() {
			continue
		}
		key := append([]byte(nil), t.key[:]...)
		if !wecomVerifyKey(key, t.page1) {
			continue
		}
		keys[t.name] = key
	}
	if keys["messages"] == nil {
		return keys, fmt.Errorf("没有在内存里找到消息库密钥（已扫描 %d MB / %d 区，%s）", scanned>>20, regions, time.Since(start).Round(time.Second))
	}
	if progress != nil {
		progress(fmt.Sprintf("密钥已找到（%d MB / %d 区，%s）", scanned>>20, regions, time.Since(start).Round(time.Second)))
	}
	return keys, nil
}
