package control

import (
	"os/exec"
	"strconv"
)

func ownProcessGroup(*exec.Cmd) {}

func killGroup(command *exec.Cmd) {
	_ = exec.Command("taskkill", "/T", "/F", "/PID", strconv.Itoa(command.Process.Pid)).Run()
}
