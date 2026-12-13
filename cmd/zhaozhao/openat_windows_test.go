//go:build windows

package main

import (
	"runtime"
	"strings"
	"testing"
	"unsafe"

	"golang.org/x/sys/windows"
)

func getClipboard(t *testing.T) string {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if r, _, _ := procOpenClipboard.Call(0); r == 0 {
		t.Fatal("打不开剪贴板")
	}
	defer procCloseClipboard.Call()
	h, _, _ := procGetClipboardData.Call(13)
	if h == 0 {
		return ""
	}
	p, _, _ := procGlobalLock.Call(h)
	defer procGlobalUnlock.Call(h)
	buf := make([]uint16, 256)
	procRtlMoveMemory.Call(uintptr(unsafe.Pointer(&buf[0])), p, uintptr(len(buf)*2-2))
	return windows.UTF16ToString(buf)
}

func TestClipboardAndDefaultApp(t *testing.T) {
	if err := setClipboard("违约金 axolotl"); err != nil {
		t.Skipf("这台机器上没有可用的剪贴板：%v", err)
	}
	if got := getClipboard(t); got != "违约金 axolotl" {
		t.Fatalf("剪贴板：%q", got)
	}
	app := defaultApp("txt")
	t.Logf("txt → %s；pdf → %s；docx → %s", app, defaultApp("pdf"), defaultApp("docx"))
	if app != "" && !strings.HasSuffix(strings.ToLower(app), ".exe") {
		t.Fatalf("默认程序应是 exe：%q", app)
	}
	if a := defaultApp("zz-no-such-ext"); a != "" {
		t.Fatalf("没有关联的扩展名应返回空：%q", a)
	}
}
