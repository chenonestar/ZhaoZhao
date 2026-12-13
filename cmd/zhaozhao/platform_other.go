//go:build !windows

package main

import (
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/chenonestar/zhaozhao/internal/index"
	"github.com/chenonestar/zhaozhao/internal/openat"
	"github.com/chenonestar/zhaozhao/internal/server"
)

func openFile(path string) error { return exec.Command("xdg-open", path).Start() }

func revealFile(path string) error { return exec.Command("xdg-open", filepath.Dir(path)).Start() }

func launchUI(url string) error { return exec.Command("xdg-open", url).Start() }

func showOrLaunchUI(url string) error { return launchUI(url) }

func hideUI() bool { return false }

func closeUI() {}

func suppressErrorDialogs() {}

type shellCtx struct {
	URL       string
	Mgr       *index.Manager
	Hotkey    string
	Quit      func()
	OpenPanel func(panel string)
	Tip       string
}

func shellReady(c *shellCtx) {}

func applyHotkey(spec string) server.HotkeyState {
	return server.HotkeyState{Hotkey: spec, Message: "全局快捷键只在 Windows 上可用"}
}

func currentHotkey() server.HotkeyState { return applyHotkey("") }

var stop = make(chan struct{}, 1)

func shutdownShell() {
	select {
	case stop <- struct{}{}:
	default:
	}
}

// runShell 在非 Windows 平台只是等待退出信号（托盘和全局快捷键仅 Windows 实现）。
func runShell(c *shellCtx, started time.Time) {
	s := make(chan os.Signal, 1)
	signal.Notify(s, syscall.SIGHUP)
	<-stop
}

// openAt 只有 Windows 版能跳到命中位置；其他系统普通打开。
func openAt(path, ext string, textLike bool, h openat.Hit) (string, error) { return "", openFile(path) }
