//go:build !windows

package core

import "os/exec"

func quiet(cmd *exec.Cmd) {}
