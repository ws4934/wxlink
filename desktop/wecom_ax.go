package main

// Minimal macOS Accessibility (AXUIElement) automation for sending a WeCom
// message as the currently logged-in member (no bot/app identity). Pure Go via
// purego; no AppleScript / Python. Requires Accessibility permission for the
// host app. The pane layout mirrors WeCom 5.x on macOS (same structure that
// ppXD/wecom-agent drives).

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
	"unsafe"

	"github.com/ebitengine/purego"
)

const (
	cfUTF8             = 0x08000100
	wecomKeycodeReturn = 36
	wecomFlagCommand   = 1 << 20
)

var (
	wecomAXOnce sync.Once
	wecomAXErr  error

	cfRelease                     func(cf uintptr)
	cfRetain                      func(cf uintptr) uintptr
	cfStringCreateWithCString     func(alloc uintptr, cstr *byte, encoding uint32) uintptr
	cfStringGetLength             func(str uintptr) int64
	cfStringGetMaximumSizeForEnc  func(length int64, encoding uint32) int64
	cfStringGetCString            func(str uintptr, buf *byte, bufSize int64, encoding uint32) uint8
	cfArrayGetCount               func(arr uintptr) int64
	cfArrayGetValueAtIndex        func(arr uintptr, idx int64) uintptr
	cfGetTypeID                   func(cf uintptr) uint64
	cfStringGetTypeID             func() uint64
	cfArrayGetTypeID              func() uint64
	cfBooleanTrue                 uintptr
	cfBooleanFalse                uintptr
	cfBooleanGetTypeID            func() uint64
	cfBooleanGetValue             func(v uintptr) uint8
	axUIElementCreateApplication  func(pid int32) uintptr
	axUIElementCopyAttributeValue func(el uintptr, attr uintptr, value *uintptr) int32
	axUIElementSetAttributeValue  func(el uintptr, attr uintptr, value uintptr) int32
	axUIElementPerformAction      func(el uintptr, action uintptr) int32
	axIsProcessTrusted            func() uint8
	axIsProcessTrustedWithOptions func(options uintptr) uint8
	cfDictionaryCreate            func(alloc uintptr, keys *uintptr, values *uintptr, numValues int64, keyCallbacks uintptr, valueCallbacks uintptr) uintptr
	axTrustedPromptKey            uintptr
	cgEventCreateKeyboardEvent    func(source uintptr, keycode uint16, down uint8) uintptr
	cgEventSetFlags               func(event uintptr, flags uint64)
	cgEventPostToPid              func(pid int32, event uintptr)
	cgSecondsSinceLastEvent       func(state int32, eventType uint32) float64
)

func wecomAXInit() error {
	wecomAXOnce.Do(func() {
		cf, err := purego.Dlopen("/System/Library/Frameworks/CoreFoundation.framework/CoreFoundation", purego.RTLD_LAZY|purego.RTLD_GLOBAL)
		if err != nil {
			wecomAXErr = err
			return
		}
		as, err := purego.Dlopen("/System/Library/Frameworks/ApplicationServices.framework/ApplicationServices", purego.RTLD_LAZY|purego.RTLD_GLOBAL)
		if err != nil {
			wecomAXErr = err
			return
		}
		cg, err := purego.Dlopen("/System/Library/Frameworks/CoreGraphics.framework/CoreGraphics", purego.RTLD_LAZY|purego.RTLD_GLOBAL)
		if err != nil {
			wecomAXErr = err
			return
		}
		purego.RegisterLibFunc(&cfRelease, cf, "CFRelease")
		purego.RegisterLibFunc(&cfRetain, cf, "CFRetain")
		purego.RegisterLibFunc(&cfStringCreateWithCString, cf, "CFStringCreateWithCString")
		purego.RegisterLibFunc(&cfStringGetLength, cf, "CFStringGetLength")
		purego.RegisterLibFunc(&cfStringGetMaximumSizeForEnc, cf, "CFStringGetMaximumSizeForEncoding")
		purego.RegisterLibFunc(&cfStringGetCString, cf, "CFStringGetCString")
		purego.RegisterLibFunc(&cfArrayGetCount, cf, "CFArrayGetCount")
		purego.RegisterLibFunc(&cfArrayGetValueAtIndex, cf, "CFArrayGetValueAtIndex")
		purego.RegisterLibFunc(&cfGetTypeID, cf, "CFGetTypeID")
		purego.RegisterLibFunc(&cfStringGetTypeID, cf, "CFStringGetTypeID")
		purego.RegisterLibFunc(&cfArrayGetTypeID, cf, "CFArrayGetTypeID")
		purego.RegisterLibFunc(&cfBooleanGetTypeID, cf, "CFBooleanGetTypeID")
		purego.RegisterLibFunc(&cfBooleanGetValue, cf, "CFBooleanGetValue")
		purego.RegisterLibFunc(&axUIElementCreateApplication, as, "AXUIElementCreateApplication")
		purego.RegisterLibFunc(&axUIElementCopyAttributeValue, as, "AXUIElementCopyAttributeValue")
		purego.RegisterLibFunc(&axUIElementSetAttributeValue, as, "AXUIElementSetAttributeValue")
		purego.RegisterLibFunc(&axUIElementPerformAction, as, "AXUIElementPerformAction")
		purego.RegisterLibFunc(&axIsProcessTrusted, as, "AXIsProcessTrusted")
		purego.RegisterLibFunc(&axIsProcessTrustedWithOptions, as, "AXIsProcessTrustedWithOptions")
		purego.RegisterLibFunc(&cfDictionaryCreate, cf, "CFDictionaryCreate")
		purego.RegisterLibFunc(&cgEventCreateKeyboardEvent, cg, "CGEventCreateKeyboardEvent")
		purego.RegisterLibFunc(&cgEventSetFlags, cg, "CGEventSetFlags")
		purego.RegisterLibFunc(&cgEventPostToPid, cg, "CGEventPostToPid")
		purego.RegisterLibFunc(&cgSecondsSinceLastEvent, cg, "CGEventSourceSecondsSinceLastEventType")
		if sym, err := purego.Dlsym(cf, "kCFBooleanTrue"); err == nil {
			cfBooleanTrue = *(*uintptr)(unsafe.Pointer(sym))
		}
		if sym, err := purego.Dlsym(cf, "kCFBooleanFalse"); err == nil {
			cfBooleanFalse = *(*uintptr)(unsafe.Pointer(sym))
		}
		if sym, err := purego.Dlsym(as, "kAXTrustedCheckOptionPrompt"); err == nil {
			axTrustedPromptKey = *(*uintptr)(unsafe.Pointer(sym))
		}
	})
	return wecomAXErr
}

func wecomAXTrusted() bool {
	if err := wecomAXInit(); err != nil {
		return false
	}
	return axIsProcessTrusted() != 0
}

// wecomAXPromptTrust asks macOS to show the Accessibility permission prompt
// (the user still has to enable the app in System Settings).
func wecomAXPromptTrust() {
	if err := wecomAXInit(); err != nil || wecomAXTrusted() {
		return
	}
	if axTrustedPromptKey == 0 || cfDictionaryCreate == nil || axIsProcessTrustedWithOptions == nil {
		return
	}
	keys := []uintptr{axTrustedPromptKey}
	values := []uintptr{cfBooleanTrue}
	dict := cfDictionaryCreate(0, &keys[0], &values[0], 1, 0, 0)
	if dict != 0 {
		axIsProcessTrustedWithOptions(dict)
		cfRelease(dict)
	}
}

func cfStr(s string) uintptr {
	b := append([]byte(s), 0)
	return cfStringCreateWithCString(0, &b[0], cfUTF8)
}

func cfGoString(v uintptr) (string, bool) {
	if v == 0 || cfGetTypeID(v) != cfStringGetTypeID() {
		return "", false
	}
	length := cfStringGetLength(v)
	max := cfStringGetMaximumSizeForEnc(length, cfUTF8) + 1
	if max < 8 {
		max = 8
	}
	buf := make([]byte, max)
	if cfStringGetCString(v, &buf[0], max, cfUTF8) == 0 {
		return "", false
	}
	if idx := bytes.IndexByte(buf, 0); idx >= 0 {
		buf = buf[:idx]
	}
	return string(buf), true
}

// axCopyAttr returns a retained CF value; the caller must CFRelease it.
func axCopyAttr(el uintptr, attr string) (uintptr, int32) {
	key := cfStr(attr)
	defer cfRelease(key)
	var val uintptr
	err := axUIElementCopyAttributeValue(el, key, &val)
	return val, err
}

func axString(el uintptr, attr string) string {
	val, err := axCopyAttr(el, attr)
	if err != 0 || val == 0 {
		return ""
	}
	defer cfRelease(val)
	s, _ := cfGoString(val)
	return s
}

// axArray returns retained elements; callers may release them (small leaks are
// acceptable here since AX is only used when actually sending a reply).
func axArray(el uintptr, attr string) []uintptr {
	val, err := axCopyAttr(el, attr)
	if err != 0 || val == 0 {
		return nil
	}
	defer cfRelease(val)
	if cfGetTypeID(val) != cfArrayGetTypeID() {
		return nil
	}
	n := int(cfArrayGetCount(val))
	out := make([]uintptr, 0, n)
	for i := 0; i < n; i++ {
		p := cfArrayGetValueAtIndex(val, int64(i))
		if p != 0 {
			cfRetain(p)
			out = append(out, p)
		}
	}
	return out
}

func axChildren(el uintptr) []uintptr { return axArray(el, "AXChildren") }

func axBool(el uintptr, attr string) (bool, bool) {
	val, err := axCopyAttr(el, attr)
	if err != 0 || val == 0 {
		return false, false
	}
	defer cfRelease(val)
	if cfGetTypeID(val) != cfBooleanGetTypeID() {
		return false, false
	}
	return cfBooleanGetValue(val) != 0, true
}

// wecomFrontApp asks macOS for one property (name, pid) of the active app.
func wecomFrontApp(property string) string {
	out, err := exec.Command("lsappinfo", "front").Output()
	asn := strings.TrimSpace(string(out))
	if err != nil || asn == "" {
		return ""
	}
	info, _ := exec.Command("lsappinfo", "info", "-only", property, asn).Output()
	return string(info)
}

// wecomIsFrontmost reports whether WeCom is the active application.
func wecomIsFrontmost() bool { return strings.Contains(wecomFrontApp("name"), "企业微信") }

var wecomFrontPID = regexp.MustCompile(`"?pid"?\s*=\s*(\d+)`)

// wecomReopen brings back a closed main window. WeCom makes itself the active
// app when that happens, so it waits for a pause in typing and then gives the
// focus back to the app the user was in.
func wecomReopen(ctx context.Context, app uintptr) uintptr {
	const hidState, keyDown = 1, 10
	for i := 0; i < 50 && cgSecondsSinceLastEvent(hidState, keyDown) < 1.5; i++ {
		if !wecomSleep(ctx, 200*time.Millisecond) {
			return 0
		}
	}
	var previous uintptr
	if match := wecomFrontPID.FindStringSubmatch(wecomFrontApp("pid")); match != nil && !wecomIsFrontmost() {
		pid, _ := strconv.Atoi(match[1])
		previous = axUIElementCreateApplication(int32(pid))
		defer cfRelease(previous)
	}
	wecomRun("open", "-g", wecomAppPath)
	var window uintptr
	for i := 0; i < 60; i++ {
		if window == 0 {
			window = wecomMainWindow(app)
		}
		if active, _ := axBool(app, "AXFrontmost"); active && previous != 0 {
			axSetBool(previous, "AXFrontmost", true)
		} else if window != 0 && i > 10 {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	return window
}

func axRows(table uintptr) []uintptr {
	rows := axArray(table, "AXRows")
	if len(rows) > 0 {
		return rows
	}
	var out []uintptr
	for _, c := range axChildren(table) {
		if axString(c, "AXRole") == "AXRow" {
			out = append(out, c)
		}
	}
	return out
}

func axSetBool(el uintptr, attr string, value bool) int32 {
	key := cfStr(attr)
	defer cfRelease(key)
	v := cfBooleanFalse
	if value {
		v = cfBooleanTrue
	}
	return axUIElementSetAttributeValue(el, key, v)
}

func axSetString(el uintptr, attr, value string) int32 {
	key := cfStr(attr)
	defer cfRelease(key)
	v := cfStr(value)
	defer cfRelease(v)
	return axUIElementSetAttributeValue(el, key, v)
}

func axPerform(el uintptr, action string) int32 {
	key := cfStr(action)
	defer cfRelease(key)
	return axUIElementPerformAction(el, key)
}

func wecomPostKey(pid int, keycode uint16, flags uint64) {
	down := cgEventCreateKeyboardEvent(0, keycode, 1)
	up := cgEventCreateKeyboardEvent(0, keycode, 0)
	if flags != 0 {
		cgEventSetFlags(down, flags)
		cgEventSetFlags(up, flags)
	}
	cgEventPostToPid(int32(pid), down)
	time.Sleep(30 * time.Millisecond)
	cgEventPostToPid(int32(pid), up)
	cfRelease(down)
	cfRelease(up)
}

type wecomPanes struct {
	window       uintptr
	sessionTable uintptr
	msgTable     uintptr
	inputArea    uintptr
	titleField   uintptr
}

func wecomFindRole(children []uintptr, role string) uintptr {
	for _, c := range children {
		if axString(c, "AXRole") == role {
			return c
		}
	}
	return 0
}

// wecomLocatePanes walks the WeCom main window AX tree and returns the chat
// list table, message input area and title field.
func wecomLocatePanes(app uintptr) (wecomPanes, error) {
	var p wecomPanes
	wins := axArray(app, "AXWindows")
	if len(wins) == 0 {
		return p, errors.New("找不到企业微信主窗口（请确认已登录并打开主界面）")
	}
	for _, w := range wins {
		if axString(w, "AXTitle") == "企业微信" {
			p.window = w
			break
		}
	}
	if p.window == 0 {
		p.window = wins[0]
	}
	winChildren := axChildren(p.window)
	root := wecomFindRole(winChildren, "AXSplitGroup")
	if root == 0 {
		return p, errors.New("企业微信界面结构变化：找不到主分栏")
	}
	rootChildren := axChildren(root)
	midRight := wecomFindRole(rootChildren, "AXSplitGroup")
	if midRight == 0 {
		return p, errors.New("企业微信界面结构变化：找不到会话分栏")
	}
	midChildren := axChildren(midRight)
	var textFields []uintptr
	var sessionScroll, chatSplit uintptr
	for _, c := range midChildren {
		switch axString(c, "AXRole") {
		case "AXTextField":
			textFields = append(textFields, c)
		case "AXScrollArea":
			if sessionScroll == 0 {
				sessionScroll = c
			}
		case "AXSplitGroup":
			if chatSplit == 0 {
				chatSplit = c
			}
		}
	}
	if len(textFields) >= 2 {
		p.titleField = textFields[1]
	} else if len(textFields) == 1 {
		p.titleField = textFields[0]
	}
	if sessionScroll != 0 {
		p.sessionTable = wecomFindRole(axChildren(sessionScroll), "AXTable")
	}
	if chatSplit == 0 {
		return p, errors.New("企业微信界面结构变化：找不到聊天区域")
	}
	chatChildren := axChildren(chatSplit)
	inner := wecomFindRole(chatChildren, "AXSplitGroup")
	if inner == 0 {
		inner = chatSplit
	}
	var scrolls []uintptr
	for _, c := range axChildren(inner) {
		if axString(c, "AXRole") == "AXScrollArea" {
			scrolls = append(scrolls, c)
		}
	}
	if len(scrolls) == 0 {
		for _, c := range chatChildren {
			if axString(c, "AXRole") == "AXScrollArea" {
				scrolls = append(scrolls, c)
			}
		}
	}
	if len(scrolls) >= 1 {
		p.msgTable = wecomFindRole(axChildren(scrolls[0]), "AXTable")
	}
	if len(scrolls) >= 2 {
		p.inputArea = wecomFindRole(axChildren(scrolls[len(scrolls)-1]), "AXTextArea")
	}
	if p.inputArea == 0 {
		// input area is usually the last AXTextArea under the chat split
		var walk func(el uintptr, depth int) uintptr
		walk = func(el uintptr, depth int) uintptr {
			if depth > 4 {
				return 0
			}
			var found uintptr
			for _, c := range axChildren(el) {
				if axString(c, "AXRole") == "AXTextArea" {
					found = c
				} else if f := walk(c, depth+1); f != 0 {
					found = f
				}
			}
			return found
		}
		p.inputArea = walk(inner, 0)
	}
	if p.sessionTable == 0 || p.inputArea == 0 {
		return p, errors.New("企业微信界面结构变化：找不到会话列表或输入框")
	}
	return p, nil
}

func wecomCurrentChat(p wecomPanes) string {
	if p.titleField != 0 {
		if s := strings.TrimSpace(axString(p.titleField, "AXValue")); s != "" {
			return s
		}
	}
	if p.sessionTable != 0 {
		sel := axArray(p.sessionTable, "AXSelectedRows")
		if len(sel) > 0 {
			for _, cell := range axChildren(sel[0]) {
				for _, ch := range axChildren(cell) {
					if axString(ch, "AXRole") == "AXStaticText" {
						if v := strings.TrimSpace(axString(ch, "AXValue")); v != "" {
							return v
						}
					}
				}
			}
		}
	}
	return ""
}

func wecomSessionRowName(row uintptr) string {
	for _, cell := range axChildren(row) {
		for _, ch := range axChildren(cell) {
			if axString(ch, "AXRole") == "AXStaticText" {
				if v := strings.TrimSpace(axString(ch, "AXValue")); v != "" {
					return v
				}
			}
		}
	}
	return ""
}

func wecomFindSessionRow(table uintptr, target string) uintptr {
	rows := axRows(table)
	// exact match first
	for _, row := range rows {
		if wecomSessionRowName(row) == target {
			return row
		}
	}
	for _, row := range rows {
		if name := wecomSessionRowName(row); name != "" && strings.Contains(name, target) {
			return row
		}
	}
	return 0
}

func wecomMainWindow(app uintptr) uintptr {
	for _, w := range axArray(app, "AXWindows") {
		if axString(w, "AXTitle") == "企业微信" {
			return w
		}
	}
	return 0
}

// wecomShowWindow opens the main window when it is closed or minimized, while
// the user stays in the app they are using. hide puts it back the way it was.
func wecomShowWindow(ctx context.Context, app uintptr) (hide func()) {
	window := wecomMainWindow(app)
	closed := window == 0
	if closed {
		window = wecomReopen(ctx, app)
	}
	if window == 0 {
		return func() {}
	}
	minimized, _ := axBool(window, "AXMinimized")
	if minimized {
		axSetBool(window, "AXMinimized", false)
		for i := 0; i < 30 && wecomSleep(ctx, 100*time.Millisecond); i++ {
			if still, _ := axBool(window, "AXMinimized"); !still {
				break
			}
		}
	}
	return func() {
		if !closed && !minimized || wecomIsFrontmost() {
			return // the user is looking at it now
		}
		if minimized {
			axSetBool(window, "AXMinimized", true)
		} else if button, err := axCopyAttr(window, "AXCloseButton"); err == 0 && button != 0 {
			axPerform(button, "AXPress")
			cfRelease(button)
		}
	}
}

// wecomAXSend switches WeCom to target chat and sends text as the current user.
// It waits briefly before switching while the user is working in WeCom.
func wecomAXSend(ctx context.Context, pid int, target, text string) error {
	if err := wecomAXInit(); err != nil {
		return err
	}
	if !wecomAXTrusted() {
		wecomAXPromptTrust()
		return errors.New("没有辅助功能权限：请在 系统设置 → 隐私与安全性 → 辅助功能 里打开本软件")
	}
	app := axUIElementCreateApplication(int32(pid))
	if app == 0 {
		return errors.New("无法连接企业微信窗口")
	}
	defer cfRelease(app)
	defer wecomShowWindow(ctx, app)()
	panes, err := wecomLocatePanes(app)
	if err != nil {
		return err
	}
	for wait := 0; wait < 20 && wecomCurrentChat(panes) != target && wecomIsFrontmost(); wait++ {
		if !wecomSleep(ctx, 500*time.Millisecond) {
			break
		}
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if wecomCurrentChat(panes) != target {
		row := wecomFindSessionRow(panes.sessionTable, target)
		if row == 0 {
			return fmt.Errorf("找不到会话：%s", target)
		}
		axSetBool(row, "AXSelected", true)
		switched := false
		for i := 0; i < 20; i++ {
			time.Sleep(40 * time.Millisecond)
			if wecomCurrentChat(panes) == target {
				switched = true
				break
			}
		}
		if !switched {
			// re-locate once in case the pane references changed
			if p2, err2 := wecomLocatePanes(app); err2 == nil {
				panes = p2
				if wecomCurrentChat(panes) != target {
					row = wecomFindSessionRow(panes.sessionTable, target)
					if row != 0 {
						axSetBool(row, "AXSelected", true)
						for i := 0; i < 25; i++ {
							time.Sleep(40 * time.Millisecond)
							if wecomCurrentChat(panes) == target {
								switched = true
								break
							}
						}
					}
				} else {
					switched = true
				}
			}
		}
		if !switched {
			return fmt.Errorf("切换会话失败：%s（当前：%s）", target, wecomCurrentChat(panes))
		}
		panes, err = wecomLocatePanes(app)
		if err != nil {
			return err
		}
		if cur := wecomCurrentChat(panes); cur != target {
			return fmt.Errorf("切换会话后核对失败：期望 %s，实际 %s", target, cur)
		}
	}
	// A background WeCom window can lose its "main" status after being
	// minimized/restored; make it the app's key window via AX (this does not
	// activate the app or change the frontmost application).
	if main, ok := axBool(panes.window, "AXMain"); ok && !main {
		axSetBool(panes.window, "AXMain", true)
		axSetBool(panes.window, "AXFocused", true)
		time.Sleep(60 * time.Millisecond)
	}
	input := panes.inputArea
	if draft := strings.TrimSpace(axString(input, "AXValue")); draft != "" {
		return errors.New("目标会话输入框里有未发送的内容，跳过这次自动回复以免打扰")
	}
	axSetBool(input, "AXFocused", true)
	time.Sleep(80 * time.Millisecond)
	if rc := axSetString(input, "AXValue", text); rc != 0 {
		return fmt.Errorf("写入输入框失败（AXError=%d）", rc)
	}
	time.Sleep(100 * time.Millisecond)
	if cur := wecomCurrentChat(panes); cur != target {
		if strings.TrimSpace(axString(input, "AXValue")) == strings.TrimSpace(text) {
			axSetString(input, "AXValue", "")
		}
		return fmt.Errorf("发送前核对失败：期望 %s，实际 %s", target, cur)
	}
	wecomPostKey(pid, wecomKeycodeReturn, 0)
	time.Sleep(200 * time.Millisecond)
	if remaining := strings.TrimSpace(axString(input, "AXValue")); remaining == strings.TrimSpace(text) {
		// Return did not submit (e.g. newline inserted) — try Cmd+Return.
		wecomPostKey(pid, wecomKeycodeReturn, wecomFlagCommand)
		time.Sleep(200 * time.Millisecond)
		remaining = strings.TrimSpace(axString(input, "AXValue"))
		if remaining == strings.TrimSpace(text) {
			axSetString(input, "AXValue", "")
			return errors.New("发送后输入框没有清空，消息可能没有发出")
		}
	}
	return nil
}
