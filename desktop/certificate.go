package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"regexp"
	"time"
)

const ownCertificate = "wx_channels_download"

// The tool falls back to an existing mitmproxy certificate or its built-in one
// when these are empty.
var sharedCertificate = map[string]any{"cert.file": "", "cert.key": "", "cert.name": "Echo"}

// callTool posts to the tool, which reports failures as a non-zero code. It
// waits long enough for the user to type the Mac password.
func callTool(url string, body any) error {
	raw, _ := json.Marshal(body)
	resp, err := (&http.Client{Timeout: 5 * time.Minute}).Post(url, "application/json", bytes.NewReader(raw))
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	var result struct {
		Code int    `json:"code"`
		Msg  string `json:"msg"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return fmt.Errorf("转换工具返回异常（HTTP %d）", resp.StatusCode)
	}
	if result.Code != 0 {
		return errors.New(result.Msg)
	}
	return nil
}

// useOwnCertificate creates a certificate for this Mac and trusts it. The
// previous one is left installed because other programs may depend on it.
func useOwnCertificate(toolURL string) error {
	if err := callTool(toolURL+"/api/proxy/certificate/generate", map[string]any{"name": ownCertificate}); err != nil {
		return err
	}
	if err := callTool(toolURL+"/api/proxy/certificate/install", nil); err != nil {
		if undo := callTool(toolURL+"/api/proxy/config", map[string]any{"values": sharedCertificate}); undo != nil {
			return fmt.Errorf("新证书没有装上，也没能换回原来的：%w", undo)
		}
		return errors.New("新证书没有装上，继续使用原来的")
	}
	return callTool(toolURL+"/api/proxy/restart", nil)
}

func dropOwnCertificate(toolURL string) error {
	if err := callTool(toolURL+"/api/proxy/certificate/uninstall_by_name", map[string]any{"name": ownCertificate}); err != nil {
		return errors.New("证书没有卸载")
	}
	return callTool(toolURL+"/api/proxy/config", map[string]any{"values": sharedCertificate, "restart": true})
}

var (
	autoInstall   = regexp.MustCompile(`(?i)(skipInstallRootCert:\s*)false`)
	updateSection = regexp.MustCompile(`(?m)^update:.*(?:\n(?:[ \t].*)?)*`)
	enabledSource = regexp.MustCompile(`(enabled:\s*)true`)
)

// prepareConfig writes the first config and keeps the tool from doing two
// things by itself. Installing its built-in certificate: everyone has its
// private key, so the app asks the user to install one of their own instead.
// Updating to the official build: that one lacks our patch and cannot reply.
func prepareConfig(file string, defaults []byte) error {
	raw, err := os.ReadFile(file)
	if os.IsNotExist(err) {
		raw, err = defaults, nil
	}
	if err != nil {
		return err
	}
	raw = autoInstall.ReplaceAll(raw, []byte("${1}true"))
	raw = updateSection.ReplaceAllFunc(raw, func(section []byte) []byte {
		return enabledSource.ReplaceAll(section, []byte("${1}false"))
	})
	return os.WriteFile(file, raw, 0o600)
}
