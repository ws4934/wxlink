package main

// WeCom (macOS) code-signature management.
//
// WeCom ships with Hardened Runtime and without get-task-allow, so reading its
// memory for database keys is denied by macOS. The desktop app can:
//   - back up the original app once (ditto),
//   - ad-hoc re-sign it in two passes (deep preserve-metadata, then outer
//     bundle with original entitlements + com.apple.security.get-task-allow),
//   - restore the original signed app from the backup.
//
// The two-pass approach is deliberate: passing --entitlements together with
// --deep applies the main app's entitlements to every helper, which crashes
// the GPU helper and prevents WeCom from starting.

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const wecomAppPath = "/Applications/企业微信.app"

type wecomSignInfo struct {
	Installed bool   `json:"installed"`
	State     string `json:"state"` // missing | official | adhoc | ready
	Note      string `json:"note"`
}

func wecomBackupPath(dir string) string {
	return filepath.Join(dir, "wecom-backup", "企业微信.app")
}

func wecomAppInstalled() bool {
	info, err := os.Stat(filepath.Join(wecomAppPath, "Contents", "Info.plist"))
	return err == nil && info.Mode().IsRegular()
}

func wecomBackupExists(dir string) bool {
	info, err := os.Stat(filepath.Join(wecomBackupPath(dir), "Contents", "Info.plist"))
	return err == nil && info.Mode().IsRegular()
}

// wecomAppInfoOf inspects the signature state of an app bundle.
func wecomAppInfoOf(app string) wecomSignInfo {
	if info, err := os.Stat(filepath.Join(app, "Contents", "Info.plist")); err != nil || !info.Mode().IsRegular() {
		return wecomSignInfo{State: "missing", Note: "没有安装企业微信"}
	}
	raw, _ := exec.Command("codesign", "-dv", "--verbose=2", app).CombinedOutput()
	text := string(raw)
	adhoc := strings.Contains(text, "Signature=adhoc") || strings.Contains(text, "flags=0x2(adhoc)")
	official := strings.Contains(text, "TeamIdentifier=") && !strings.Contains(text, "TeamIdentifier=not set")
	entRaw, _ := exec.Command("codesign", "-d", "--entitlements", ":-", app).CombinedOutput()
	hasGetTaskAllow := strings.Contains(string(entRaw), "com.apple.security.get-task-allow")
	switch {
	case adhoc && hasGetTaskAllow:
		return wecomSignInfo{Installed: true, State: "ready", Note: "已处理（ad-hoc 签名 + 内存读取授权）"}
	case adhoc:
		return wecomSignInfo{Installed: true, State: "adhoc", Note: "已 ad-hoc 签名，但缺少内存读取授权，需要重新处理"}
	case official:
		return wecomSignInfo{Installed: true, State: "official", Note: "官方签名（尚未处理，无法读取内存密钥）"}
	default:
		return wecomSignInfo{Installed: true, State: "unknown", Note: "签名状态无法识别"}
	}
}

var wecomSignCache struct {
	sync.Mutex
	stamp fileStamp
	info  wecomSignInfo
}

// wecomAppInfo is wecomAppInfoOf the installed app. The interface asks all the
// time, so codesign only runs again when the program file has changed.
func wecomAppInfo() wecomSignInfo {
	stamp, ok := wecomFileStamp(filepath.Join(wecomAppPath, "Contents", "MacOS", "企业微信"))
	if !ok {
		return wecomAppInfoOf(wecomAppPath)
	}
	wecomSignCache.Lock()
	defer wecomSignCache.Unlock()
	if wecomSignCache.info.State == "" || wecomSignCache.stamp != stamp {
		wecomSignCache.stamp, wecomSignCache.info = stamp, wecomAppInfoOf(wecomAppPath)
	}
	return wecomSignCache.info
}

// wecomSameVersion compares the Info.plist of two app bundles.
func wecomSameVersion(a, b string) bool {
	left, err1 := os.ReadFile(filepath.Join(a, "Contents", "Info.plist"))
	right, err2 := os.ReadFile(filepath.Join(b, "Contents", "Info.plist"))
	return err1 == nil && err2 == nil && bytes.Equal(left, right)
}

// wecomCopyApp replaces dst with a verified copy of src. dst is left as it was
// when anything goes wrong.
func wecomCopyApp(src, dst string) error {
	fresh := filepath.Join(filepath.Dir(dst), ".wxlink-new-"+filepath.Base(dst))
	old := filepath.Join(filepath.Dir(dst), ".wxlink-old-"+filepath.Base(dst))
	os.RemoveAll(fresh)
	defer os.RemoveAll(fresh)
	if out, err := wecomRun("ditto", src, fresh); err != nil {
		return fmt.Errorf("复制失败：%s", out)
	}
	if out, err := wecomRun("codesign", "--verify", "--deep", "--strict", fresh); err != nil {
		return fmt.Errorf("校验失败：%s", out)
	}
	os.RemoveAll(old)
	if err := os.Rename(dst, old); err != nil && !os.IsNotExist(err) {
		return err
	}
	if err := os.Rename(fresh, dst); err != nil {
		os.Rename(old, dst)
		return err
	}
	os.RemoveAll(old)
	return nil
}

func wecomRun(name string, args ...string) (string, error) {
	cmd := exec.Command(name, args...)
	out, err := cmd.CombinedOutput()
	return strings.TrimSpace(string(out)), err
}

func wecomQuitApp() {
	if pid, err := wecomFindPID(); err != nil || pid <= 0 {
		return
	}
	wecomRun("osascript", "-e", `tell application "企业微信" to quit`)
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := wecomFindPID(); err != nil {
			return
		}
		time.Sleep(200 * time.Millisecond)
	}
	wecomRun("pkill", "-TERM", "-f", "/Applications/企业微信.app/Contents/MacOS/企业微信")
	for i := 0; i < 25; i++ {
		if _, err := wecomFindPID(); err != nil {
			return
		}
		time.Sleep(200 * time.Millisecond)
	}
}

func wecomOpenApp() error {
	if _, err := wecomFindPID(); err == nil {
		return nil
	}
	if out, err := wecomRun("open", "-a", wecomAppPath); err != nil {
		return fmt.Errorf("启动企业微信失败：%s", out)
	}
	for i := 0; i < 50; i++ {
		if _, err := wecomFindPID(); err == nil {
			return nil
		}
		time.Sleep(200 * time.Millisecond)
	}
	return errors.New("企业微信已启动但还没有就绪，请稍后查看状态")
}

// wecomEntitlementsXML returns the original entitlements of the backup app
// with get-task-allow added.
func wecomEntitlementsXML(backup string) (string, error) {
	raw, _ := exec.Command("codesign", "-d", "--entitlements", ":-", backup).CombinedOutput()
	text := string(raw)
	start := strings.Index(text, "<?xml")
	if start < 0 {
		return "", errors.New("读取企业微信原始 entitlements 失败")
	}
	xml := text[start:]
	end := strings.LastIndex(xml, "</plist>")
	if end < 0 {
		return "", errors.New("企业微信 entitlements 格式不认识")
	}
	xml = xml[:end+len("</plist>")]
	if !strings.Contains(xml, "com.apple.security.get-task-allow") {
		idx := strings.LastIndex(xml, "</dict>")
		if idx < 0 {
			return "", errors.New("企业微信 entitlements 缺少字典结尾")
		}
		xml = xml[:idx] + "\t<key>com.apple.security.get-task-allow</key>\n\t<true/>\n" + xml[idx:]
	}
	return xml, nil
}

// wecomResign backs up the original WeCom app once and re-signs it ad-hoc with
// get-task-allow so the key scanner can read its memory.
func wecomResign(dir string, progress func(string)) error {
	if !wecomAppInstalled() {
		return errors.New("没有安装企业微信（/Applications/企业微信.app）")
	}
	backup := wecomBackupPath(dir)
	// Never back up an already-modified app as the "original". After WeCom has
	// updated itself the old backup would downgrade it, so take a new one.
	if wecomAppInfoOf(wecomAppPath).State == "official" {
		if !wecomSameVersion(wecomAppPath, backup) {
			progress("正在备份原版企业微信…")
			if err := os.MkdirAll(filepath.Dir(backup), 0o700); err != nil {
				return err
			}
			if err := wecomCopyApp(wecomAppPath, backup); err != nil {
				return fmt.Errorf("备份企业微信失败：%w", err)
			}
		}
	} else if !wecomBackupExists(dir) {
		return errors.New("没有找到企业微信原版备份，而当前企业微信不是官方签名状态；请先重新安装企业微信，或把原版备份放到 " + backup)
	}
	entXML, err := wecomEntitlementsXML(backup)
	if err != nil {
		return err
	}
	progress("正在退出企业微信…")
	wecomQuitApp()
	entFile := filepath.Join(dir, "wecom_entitlements.plist")
	if err := os.WriteFile(entFile, []byte(entXML), 0o600); err != nil {
		return err
	}
	defer os.Remove(entFile)

	progress("正在重签企业微信（第 1 步：全部组件 ad-hoc）…")
	if out, err := wecomRun("codesign", "--force", "--deep", "--sign", "-", "--preserve-metadata=entitlements", wecomAppPath); err != nil {
		return fmt.Errorf("重签第 1 步失败：%s", out)
	}
	progress("正在重签企业微信（第 2 步：主程序加内存读取授权）…")
	if out, err := wecomRun("codesign", "--force", "--sign", "-", "--entitlements", entFile, wecomAppPath); err != nil {
		return fmt.Errorf("重签第 2 步失败：%s", out)
	}
	if out, err := wecomRun("codesign", "--verify", "--deep", "--strict", wecomAppPath); err != nil {
		return fmt.Errorf("重签后校验失败：%s", out)
	}
	info := wecomAppInfoOf(wecomAppPath)
	if info.State != "ready" {
		return fmt.Errorf("重签后状态异常：%s", info.Note)
	}
	progress("正在启动企业微信…")
	return wecomOpenApp()
}

// wecomRestore puts the original signed app back from the backup.
func wecomRestore(dir string, progress func(string)) error {
	if !wecomBackupExists(dir) {
		return errors.New("没有找到企业微信原版备份（还没有处理过）")
	}
	progress("正在退出企业微信…")
	wecomQuitApp()
	progress("正在还原官方签名版本…")
	if err := wecomCopyApp(wecomBackupPath(dir), wecomAppPath); err != nil {
		return fmt.Errorf("还原企业微信失败：%w", err)
	}
	progress("已还原，正在启动企业微信…")
	return wecomOpenApp()
}
