//go:build windows

package main

import (
	"context"
	"encoding/base64"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"
	"unicode/utf16"
	"unsafe"

	"github.com/chenonestar/zhaozhao/internal/logx"
	"github.com/chenonestar/zhaozhao/internal/openat"
	"golang.org/x/sys/windows"
)

var (
	procAssocQueryString = windows.NewLazySystemDLL("shlwapi.dll").NewProc("AssocQueryStringW")
	kernel32Clip         = windows.NewLazySystemDLL("kernel32.dll")
	procGlobalAlloc      = kernel32Clip.NewProc("GlobalAlloc")
	procGlobalFree       = kernel32Clip.NewProc("GlobalFree")
	procGlobalLock       = kernel32Clip.NewProc("GlobalLock")
	procGlobalUnlock     = kernel32Clip.NewProc("GlobalUnlock")
	procRtlMoveMemory    = kernel32Clip.NewProc("RtlMoveMemory")
	procOpenClipboard    = user32.NewProc("OpenClipboard")
	procCloseClipboard   = user32.NewProc("CloseClipboard")
	procEmptyClipboard   = user32.NewProc("EmptyClipboard")
	procSetClipboardData = user32.NewProc("SetClipboardData")
	procGetClipboardData = user32.NewProc("GetClipboardData")
)

// defaultApp 返回这台电脑上打开 .ext 文件的默认程序（完整路径），取不到时为空。
func defaultApp(ext string) string {
	e, err := windows.UTF16PtrFromString("." + ext)
	if err != nil {
		return ""
	}
	verb, _ := windows.UTF16PtrFromString("open")
	buf := make([]uint16, 1024)
	n := uint32(len(buf))
	const assocstrExecutable = 2
	r, _, _ := procAssocQueryString.Call(0, assocstrExecutable, uintptr(unsafe.Pointer(e)), uintptr(unsafe.Pointer(verb)),
		uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&n)))
	if r != 0 || n == 0 || int(n) > len(buf) {
		return ""
	}
	app := windows.UTF16ToString(buf[:n])
	if strings.EqualFold(filepath.Base(app), "OpenWith.exe") {
		return "" // 没有关联的程序：Windows 返回「选择打开方式」对话框
	}
	return app
}

// openAt 打开文件并跳到命中位置（F-RES-09），返回给用户看的说明。
func openAt(path, ext string, textLike bool, h openat.Hit) (string, error) {
	app := defaultApp(ext)
	plan := openat.Decide(path, ext, app, textLike, h)
	switch plan.How {
	case openat.Run:
		cmd := exec.Command(plan.Exe, plan.Args...)
		if err := cmd.Start(); err == nil {
			go cmd.Wait()
			log.Printf("打开到命中位置：用 %s %s（%s）", plan.App, plan.Note, logx.P(path))
			return "已用 " + plan.App + " 打开并" + plan.Note, nil
		} else {
			log.Printf("打开到命中位置：启动 %s 失败，改为普通打开：%v", logx.P(plan.Exe), err)
		}
	case openat.Script:
		go runOfficeScript(plan, path, h)
		return "正在用 " + plan.App + " 打开并" + plan.Note + "…", nil
	}
	return plainOpen(path, h)
}

// plainOpen 用默认程序打开，并把命中的文字放进剪贴板，方便在打开的程序里查找。
func plainOpen(path string, h openat.Hit) (string, error) {
	if err := openFile(path); err != nil {
		return "", err
	}
	if h.InImage() {
		return "已打开。命中的文字在「" + h.Loc + "」上（图片里认出的字，在打开的程序里查找不到）。", nil
	}
	t := strings.TrimSpace(h.Text)
	if t == "" {
		return "", nil
	}
	if err := setClipboard(t); err != nil {
		return "", nil
	}
	return "已打开。「" + shortText(t) + "」已复制到剪贴板：在打开的程序里按 Ctrl+F、再按 Ctrl+V 就能找到。", nil
}

func shortText(s string) string {
	rs := []rune(s)
	if len(rs) > 20 {
		return string(rs[:20]) + "…"
	}
	return s
}

// runOfficeScript 运行 Office/WPS 自动化脚本；文件没能打开时改为普通打开。
func runOfficeScript(plan openat.Plan, path string, h openat.Hit) {
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	ps := filepath.Join(os.Getenv("SystemRoot"), "System32", "WindowsPowerShell", "v1.0", "powershell.exe")
	u := utf16.Encode([]rune(plan.Script))
	b := make([]byte, len(u)*2)
	for i, c := range u {
		b[2*i], b[2*i+1] = byte(c), byte(c>>8)
	}
	cmd := exec.CommandContext(ctx, ps, "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-EncodedCommand", base64.StdEncoding.EncodeToString(b))
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: windows.CREATE_NO_WINDOW}
	cmd.Env = os.Environ()
	for k, v := range plan.Env {
		cmd.Env = append(cmd.Env, k+"="+v)
	}
	start := time.Now()
	out, err := cmd.CombinedOutput()
	s := string(out)
	switch {
	case strings.Contains(s, "found"):
		log.Printf("打开到命中位置：用 %s %s（%.1f 秒，%s）", plan.App, plan.Note, time.Since(start).Seconds(), logx.P(path))
	case strings.Contains(s, "opened"):
		log.Printf("打开到命中位置：%s 打开了文件，但没有定位到（%s）：%s", plan.App, logx.P(path), tail(s, err))
	default:
		log.Printf("打开到命中位置：调用 %s 失败，改为普通打开（%s）：%s", plan.App, logx.P(path), tail(s, err))
		if _, err := plainOpen(path, h); err != nil {
			log.Printf("打开文件失败：%v", err)
		}
	}
}

func tail(s string, err error) string {
	s = strings.TrimSpace(s)
	if len(s) > 400 {
		s = "…" + s[len(s)-400:]
	}
	if err != nil {
		s = strings.TrimSpace(s + " " + err.Error())
	}
	return s
}

// setClipboard 把文字放进剪贴板。
func setClipboard(s string) error {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	opened := false
	for i := 0; i < 20 && !opened; i++ {
		if r, _, _ := procOpenClipboard.Call(0); r != 0 {
			opened = true
		} else {
			time.Sleep(25 * time.Millisecond)
		}
	}
	if !opened {
		return fmt.Errorf("剪贴板被别的程序占用")
	}
	defer procCloseClipboard.Call()
	procEmptyClipboard.Call()
	u, err := windows.UTF16FromString(s)
	if err != nil {
		return err
	}
	const gmemMoveable, cfUnicodeText = 0x0002, 13
	h, _, _ := procGlobalAlloc.Call(gmemMoveable, uintptr(len(u)*2))
	if h == 0 {
		return fmt.Errorf("分配内存失败")
	}
	p, _, _ := procGlobalLock.Call(h)
	if p == 0 {
		procGlobalFree.Call(h)
		return fmt.Errorf("分配内存失败")
	}
	procRtlMoveMemory.Call(p, uintptr(unsafe.Pointer(&u[0])), uintptr(len(u)*2))
	procGlobalUnlock.Call(h)
	if r, _, _ := procSetClipboardData.Call(cfUnicodeText, h); r == 0 {
		procGlobalFree.Call(h)
		return fmt.Errorf("写入剪贴板失败")
	}
	return nil
}
