package main

import (
	"errors"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

// Tool runs wx_video_download in the background and makes sure the system proxy
// is given back whenever it stops.
type Tool struct {
	bin, dir     string
	ports        []string // must be free before the tool starts
	restoreProxy func()

	mu     sync.Mutex
	cmd    *exec.Cmd
	exited chan struct{}
	err    string
}

func (t *Tool) pidFile() string { return filepath.Join(t.dir, "tool.pid") }

func (t *Tool) Status() (running bool, lastError string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.cmd != nil, t.err
}

func (t *Tool) Start() error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.cmd != nil {
		return nil
	}
	t.err = ""
	t.stopLeftover()
	for _, port := range t.ports {
		listener, err := net.Listen("tcp", "127.0.0.1:"+port)
		if err != nil {
			t.err = "端口 " + port + " 被其他程序占用，关掉它后再打开开关"
			return errors.New(t.err)
		}
		listener.Close()
	}
	log, err := os.Create(filepath.Join(t.dir, "tool.log"))
	if err != nil {
		return err
	}
	defer log.Close()
	cmd := exec.Command(t.bin, "--config", filepath.Join(t.dir, "config.yaml"))
	cmd.Dir, cmd.Stdout, cmd.Stderr = t.dir, log, log
	if err := cmd.Start(); err != nil {
		t.err = err.Error()
		return err
	}
	os.WriteFile(t.pidFile(), []byte(strconv.Itoa(cmd.Process.Pid)), 0o600)
	exited := make(chan struct{})
	t.cmd, t.exited = cmd, exited
	go func() {
		cmd.Wait()
		t.restoreProxy()
		t.mu.Lock()
		if t.cmd == cmd { // 不是用户主动停的
			t.cmd = nil
			t.err = "转换工具意外退出，日志在 " + filepath.Join(t.dir, "tool.log")
		}
		t.mu.Unlock()
		os.Remove(t.pidFile())
		close(exited)
	}()
	return nil
}

func (t *Tool) Stop() {
	t.mu.Lock()
	cmd, exited := t.cmd, t.exited
	t.cmd = nil
	t.mu.Unlock()
	if cmd == nil {
		return
	}
	cmd.Process.Signal(syscall.SIGINT) // 正常退出，工具会自己还原代理
	select {
	case <-exited:
	case <-time.After(8 * time.Second):
		cmd.Process.Kill()
		<-exited
	}
}

// stopLeftover ends a tool that outlived a crashed app.
func (t *Tool) stopLeftover() {
	raw, err := os.ReadFile(t.pidFile())
	if err != nil {
		return
	}
	pid, _ := strconv.Atoi(string(raw))
	command, _ := exec.Command("ps", "-o", "comm=", "-p", strconv.Itoa(pid)).Output()
	if pid > 0 && strings.HasSuffix(strings.TrimSpace(string(command)), filepath.Base(t.bin)) {
		syscall.Kill(pid, syscall.SIGINT)
		for i := 0; i < 50 && !errors.Is(syscall.Kill(pid, 0), syscall.ESRCH); i++ {
			time.Sleep(100 * time.Millisecond)
		}
	}
	os.Remove(t.pidFile())
}

// disableOwnProxy turns the macOS system proxy off, but only where it points to
// the tool, so other proxy apps are left alone.
func disableOwnProxy() {
	services, _ := exec.Command("networksetup", "-listallnetworkservices").Output()
	for _, service := range strings.Split(string(services), "\n") {
		for _, kind := range []string{"webproxy", "securewebproxy"} {
			out, _ := exec.Command("networksetup", "-get"+kind, service).Output()
			if s := string(out); strings.Contains(s, "Enabled: Yes") && strings.Contains(s, "Server: 127.0.0.1") && strings.Contains(s, "Port: 2023") {
				exec.Command("networksetup", "-set"+kind+"state", service, "off").Run()
			}
		}
	}
}

var (
	ansi    = regexp.MustCompile(`\x1b\[[0-9;]*m`)
	request = regexp.MustCompile(`^\[GIN\]`)
)

// Log returns the recent output of the tool without colors and request noise.
func (t *Tool) Log() string {
	raw, err := os.ReadFile(filepath.Join(t.dir, "tool.log"))
	if err != nil {
		return ""
	}
	if len(raw) > 1<<20 {
		raw = raw[len(raw)-1<<20:]
	}
	var lines []string
	for _, line := range strings.Split(ansi.ReplaceAllString(string(raw), ""), "\n") {
		if line = strings.TrimSpace(line); line != "" && !request.MatchString(line) {
			lines = append(lines, line)
		}
	}
	if len(lines) > 300 {
		lines = lines[len(lines)-300:]
	}
	return strings.Join(lines, "\n")
}
