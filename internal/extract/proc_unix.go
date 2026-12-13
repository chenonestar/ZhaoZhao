//go:build !windows

package extract

import (
	"os/exec"
	"syscall"
)

// setProcAttr 让子进程独立成组，超时时可连同其子进程一起终止。
func setProcAttr(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
}

// IsSharingViolation：文件被别的程序独占打开（只有 Windows 有）。
func IsSharingViolation(error) bool { return false }

// outlookRunning：只有 Windows 有 Outlook（测试里替换）。
var outlookRunning = func() bool { return false }
