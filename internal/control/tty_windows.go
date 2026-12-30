package control

import (
	"os"
	"os/exec"
)

// The pty package has no Windows support.
const ttySupported = false

var errNoWindowsTTY = fail("the agent's terminal does not work on Windows yet")

func startTTY(*exec.Cmd, ttySize) (*os.File, error) { return nil, errNoWindowsTTY }

func resizeTTY(*os.File, ttySize) error { return errNoWindowsTTY }

func hangUp(command *exec.Cmd) { killGroup(command) }
