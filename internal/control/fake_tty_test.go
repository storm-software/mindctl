//go:build !windows

package control

import (
	"bufio"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"strings"
	"syscall"

	"github.com/creack/pty"
)

// fakeInterface stands for a harness's own interface. It says how it was
// started, repeats each line it gets, and shows its size when that changes. It
// takes a paste only after "trust", "ask" stands for a question that shows no
// text, and "exit" ends it.
func fakeInterface() {
	size := func() {
		rows, cols, _ := pty.Getsize(os.Stdin)
		fmt.Printf("[size %dx%d]\n", cols, rows)
	}
	changes := make(chan os.Signal, 8)
	signal.Notify(changes, syscall.SIGWINCH)
	go func() {
		for range changes {
			size()
		}
	}()
	fmt.Printf("[args %s] [term %s] [secret %s]\n", strings.Join(os.Args[1:], " "), os.Getenv("TERM"), os.Getenv("MINDCTL_SECRET"))
	for lines := bufio.NewScanner(os.Stdin); lines.Scan(); {
		switch lines.Text() {
		case "trust":
			// In two writes, as a terminal may deliver it.
			fmt.Print("\x1b[?20")
			fmt.Print("04h[ready]\n")
		case "ask": // As at the start of Claude Code, which takes a paste there.
			silent := exec.Command("stty", "-echo")
			silent.Stdin = os.Stdin
			_ = silent.Run()
			fmt.Print("\x1b[?2004h[asking]\n")
		case "exit":
			return
		default:
			fmt.Printf("[got %q]\n", lines.Text())
		}
	}
}
