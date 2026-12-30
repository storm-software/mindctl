//go:build !windows

package control

import (
	"os"
	"os/exec"
	"syscall"

	"github.com/creack/pty"
)

const ttySupported = true

func (s ttySize) window() *pty.Winsize {
	return &pty.Winsize{Cols: uint16(s.cols), Rows: uint16(s.rows)}
}

// startTTY runs the command in a terminal and in a process group of its own.
func startTTY(command *exec.Cmd, size ttySize) (*os.File, error) {
	return pty.StartWithSize(command, size.window())
}

func resizeTTY(file *os.File, size ttySize) error { return pty.Setsize(file, size.window()) }

// hangUp tells the program that its terminal is gone.
func hangUp(command *exec.Cmd) { _ = syscall.Kill(-command.Process.Pid, syscall.SIGHUP) }
