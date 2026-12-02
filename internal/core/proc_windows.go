//go:build windows

package core

import (
	"os/exec"
	"syscall"
)

// quiet keeps helper programs from flashing a console window.
func quiet(cmd *exec.Cmd) { cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true} }
