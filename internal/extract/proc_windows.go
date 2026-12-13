//go:build windows

package extract

import (
	"errors"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

// setProcAttr 隐藏控制台窗口，超时时用 taskkill 终止整个进程树。
func setProcAttr(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000}
	cmd.Cancel = func() error {
		k := exec.Command("taskkill", "/T", "/F", "/PID", strconv.Itoa(cmd.Process.Pid))
		k.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000}
		return k.Run()
	}
}

// IsSharingViolation：文件被别的程序独占打开（ERROR_SHARING_VIOLATION、ERROR_LOCK_VIOLATION），如 Outlook 开着的
// .pst/.ost。
func IsSharingViolation(err error) bool {
	var en syscall.Errno
	return errors.As(err, &en) && (en == 32 || en == 33)
}

// outlookRunning：Outlook（经典版 OUTLOOK.EXE、新版 olk.exe）是否在运行。
var outlookRunning = func() bool {
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return false
	}
	defer windows.CloseHandle(snap)
	var pe windows.ProcessEntry32
	pe.Size = uint32(unsafe.Sizeof(pe))
	for err = windows.Process32First(snap, &pe); err == nil; err = windows.Process32Next(snap, &pe) {
		switch strings.ToLower(windows.UTF16ToString(pe.ExeFile[:])) {
		case "outlook.exe", "olk.exe":
			return true
		}
	}
	return false
}
