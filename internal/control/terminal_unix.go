//go:build !windows

package control

import (
	"io"
	"os"
	"os/exec"
	"strings"
	"syscall"

	"github.com/creack/pty"
)

// terminalScript runs $1 and then writes the shell's folder and exported
// variables to descriptor 3, which the command itself does not get.
const terminalScript = `eval "$MINDCTL_SHELL_EXPORTS"; unset MINDCTL_SHELL_EXPORTS
trap '__mindctl_code=$?; { pwd; export -p; } >&3; exit $__mindctl_code' EXIT
eval "$1" 3>&-`

// maxExports is below what Linux allows for one variable.
const maxExports = 100 << 10

// start runs the command in a terminal. The result waits for the shell's
// final state, which is empty if a signal ended it.
func (c *command) start(env []string, state shellState) (result func() shellState, err error) {
	shell := "sh"
	if _, err := exec.LookPath("bash"); err == nil {
		shell = "bash"
	}
	reader, writer, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	c.process = exec.Command(shell, "-c", terminalScript, shell, c.Command)
	c.process.Dir = state.cwd
	c.process.ExtraFiles = []*os.File{writer}
	// The output is shown as text, so programs should not draw on it or page.
	c.process.Env = append(append([]string{}, env...), "TERM=dumb", "PAGER=cat", "GIT_PAGER=cat",
		"MINDCTL_SHELL_EXPORTS="+state.exports)
	tty, err := pty.StartWithSize(c.process, &pty.Winsize{Rows: 40, Cols: 120})
	_ = writer.Close()
	if err != nil {
		_ = reader.Close()
		return nil, err
	}
	c.tty = tty
	return func() shellState {
		defer reader.Close()
		body, _ := io.ReadAll(io.LimitReader(reader, maxExports+4<<10))
		cwd, exports, found := strings.Cut(string(body), "\n")
		if !found || len(exports) > maxExports {
			exports = ""
		}
		return shellState{cwd: cwd, exports: exports}
	}, nil
}

// send types input. The terminal itself turns "\x03" into an interrupt.
func (c *command) send(input string) error {
	_, err := io.WriteString(c.tty, input)
	return err
}

func exitCode(state *os.ProcessState) int {
	if status, ok := state.Sys().(syscall.WaitStatus); ok && status.Signaled() {
		return 128 + int(status.Signal())
	}
	return state.ExitCode()
}
