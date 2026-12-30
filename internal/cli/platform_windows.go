//go:build windows

package cli

import (
	"errors"
	"os"
	"os/exec"
	"strings"
	"syscall"
)

const (
	createNewProcessGroup = 0x00000200
	detachedProcess       = 0x00000008
)

func detachProcess(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{
		CreationFlags: detachedProcess | createNewProcessGroup,
	}
}

func terminateProcess(pid int) error {
	process, err := os.FindProcess(pid)
	if err != nil {
		return err
	}
	return process.Kill()
}

func isAddrInUse(err error) bool {
	const wsaeAddrInUse syscall.Errno = 10048
	if errors.Is(err, wsaeAddrInUse) {
		return true
	}
	return strings.Contains(strings.ToLower(err.Error()), "address already in use")
}
