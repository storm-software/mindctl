package control

import (
	"io"
	"os"
	"os/exec"
)

type pipes struct {
	io.Reader
	io.WriteCloser
}

// start runs the command with pipes, because the pty package has no Windows
// support. Its folder and variables do not carry over to the next command.
func (c *command) start(env []string, state shellState) (result func() shellState, err error) {
	c.process = exec.Command("cmd", "/C", c.Command)
	c.process.Dir, c.process.Env = state.cwd, env
	input, err := c.process.StdinPipe()
	if err != nil {
		return nil, err
	}
	output, err := c.process.StdoutPipe()
	if err != nil {
		return nil, err
	}
	c.process.Stderr = c.process.Stdout
	if err := c.process.Start(); err != nil {
		return nil, err
	}
	c.tty = pipes{output, input}
	return func() shellState { return shellState{} }, nil
}

func (c *command) send(input string) error {
	if input == interruptKey {
		killGroup(c.process)
		return nil
	}
	_, err := io.WriteString(c.tty, input)
	return err
}

func exitCode(state *os.ProcessState) int { return state.ExitCode() }
