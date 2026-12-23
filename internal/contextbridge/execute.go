package contextbridge

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

const (
	// MaxCommands bounds one batch.
	MaxCommands = 16
	maxLabel    = 120
	tmpfsBytes  = "1073741824"
	// ponytail: the memory limit is per process; use a cgroup if commands
	// exhaust memory by forking.
	limits = `set -e; ulimit -c 0; ulimit -d 4194304; ulimit -u 512; exec bash -c "$1"`
)

// Command is one shell command of a batch.
type Command struct {
	Label   string `json:"label,omitempty"`
	Command string `json:"command"`
}

// Outcome describes one command and where its output is in the batch's text.
type Outcome struct {
	Label     string `json:"label"`
	Status    string `json:"status"` // passed, failed, timed_out, not_run or cancelled
	ExitCode  int    `json:"exit_code"`
	StartLine int    `json:"start_line,omitempty"`
	EndLine   int    `json:"end_line,omitempty"`
	Truncated bool   `json:"truncated,omitempty"`
}

// Sandbox runs commands that can read one project and nothing else of the
// user's: no network, no writes outside temporary storage, no credentials.
type Sandbox struct {
	bwrap, home, workspace string
	read                   []string
}

// NewSandbox returns a sandbox for workspace, or an error where commands cannot
// be isolated. There is no unsandboxed fallback.
func NewSandbox(ctx context.Context, home, workspace string, read []string) (*Sandbox, error) {
	if runtime.GOOS != "linux" || len(seccompFilter(runtime.GOARCH)) == 0 {
		return nil, errors.New("running commands needs Linux on x86-64 or ARM64")
	}
	bwrap, err := exec.LookPath("bwrap")
	if err != nil {
		return nil, errors.New("running commands needs bubblewrap; install the bubblewrap package")
	}
	home, err = filepath.EvalSymlinks(home)
	if err != nil {
		return nil, err
	}
	workspace, err = filepath.EvalSymlinks(workspace)
	if err != nil {
		return nil, err
	}
	// The project is mounted over the hidden home directory, so a project that
	// contains it would expose everything in it.
	if inside, err := filepath.Rel(workspace, home); err != nil || filepath.IsLocal(inside) {
		return nil, errors.New("the project directory contains your home directory; start the agent in a project")
	}
	sandbox := &Sandbox{bwrap: bwrap, home: home, workspace: workspace, read: read}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	output := &capped{left: 1024}
	if err := sandbox.run(ctx, "exit 0", output); err != nil {
		return nil, err
	}
	if output.status != "passed" {
		return nil, fmt.Errorf("bubblewrap (0.8 or later) cannot isolate commands on this machine: %s", shorten(output.kept.String(), 300))
	}
	return sandbox, nil
}

func (s *Sandbox) command(ctx context.Context, command string) *exec.Cmd {
	args := []string{
		"--unshare-all", "--unshare-user", "--disable-userns", "--cap-drop", "ALL", "--die-with-parent", "--new-session", "--seccomp", "3",
	}
	for _, path := range []string{
		"/usr", "/bin", "/sbin", "/lib", "/lib32", "/lib64", "/etc", "/opt",
		"/nix/store", "/nix/var/nix/profiles", "/run/current-system",
	} {
		args = append(args, "--ro-bind-try", path, path)
	}
	args = append(args, "--proc", "/proc", "--dev", "/dev", "--size", tmpfsBytes, "--tmpfs", "/tmp", "--size", tmpfsBytes, "--tmpfs", s.home)
	for _, path := range s.read {
		args = append(args, "--ro-bind-try", path, path)
	}
	args = append(args, "--ro-bind", s.workspace, s.workspace, "--chdir", s.workspace, "bash", "-c", limits, "bash", command)

	cmd := exec.CommandContext(ctx, s.bwrap, args...)
	// The bridge's own environment holds the gateway credential.
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + s.home, "TMPDIR=/tmp", "LANG=C.UTF-8", "TERM=dumb"}
	cmd.WaitDelay = 2 * time.Second
	return cmd
}

// Batch runs commands in order, each in a fresh sandbox, and returns their
// combined output. A failure does not stop later commands. The timeout covers
// the whole batch, and maxBytes its text.
func (s *Sandbox) Batch(ctx context.Context, commands []Command, timeout time.Duration, maxBytes int64) (string, []Outcome, error) {
	if len(commands) == 0 || len(commands) > MaxCommands {
		return "", nil, fmt.Errorf("pass 1 to %d commands", MaxCommands)
	}
	for _, command := range commands {
		if strings.TrimSpace(command.Command) == "" || strings.ContainsRune(command.Command, 0) {
			return "", nil, errors.New("commands must not be empty")
		}
	}
	limited, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	var text strings.Builder
	outcomes := make([]Outcome, len(commands))
	for i, command := range commands {
		outcome := &outcomes[i]
		outcome.Label = label(command)
		if limited.Err() != nil {
			outcome.Status, outcome.ExitCode = "not_run", -1
			continue
		}
		// The margin leaves room for headings and replaced invalid bytes.
		output := &capped{left: int(maxBytes)/len(commands)/2 - 256}
		if err := s.run(limited, command.Command, output); err != nil {
			return "", nil, err
		}
		outcome.Status, outcome.ExitCode, outcome.Truncated = output.status, output.exit, output.dropped
		if ctx.Err() != nil {
			outcome.Status = "cancelled"
		}
		outcome.StartLine = strings.Count(text.String(), "\n") + 1
		fmt.Fprintf(&text, "# %s\n", outcome.Label)
		body := strings.ToValidUTF8(output.kept.String(), "?")
		text.WriteString(body)
		if body != "" && !strings.HasSuffix(body, "\n") {
			text.WriteByte('\n')
		}
		outcome.EndLine = strings.Count(text.String(), "\n")
	}
	return text.String(), outcomes, nil
}

func (s *Sandbox) run(ctx context.Context, command string, output *capped) error {
	reader, writer, err := os.Pipe()
	if err != nil {
		return err
	}
	defer reader.Close()
	// The filter fits in the pipe's buffer, so this cannot block.
	_, err = writer.Write(seccompFilter(runtime.GOARCH))
	if err := errors.Join(err, writer.Close()); err != nil {
		return err
	}
	cmd := s.command(ctx, command)
	cmd.ExtraFiles = []*os.File{reader}
	cmd.Stdout, cmd.Stderr = output, output
	err = cmd.Run()
	if cmd.ProcessState == nil && ctx.Err() == nil {
		return fmt.Errorf("start the sandbox: %w", err)
	}
	output.exit, output.status = -1, "timed_out"
	if ctx.Err() == nil {
		output.exit = cmd.ProcessState.ExitCode()
		if output.status = "passed"; output.exit != 0 {
			output.status = "failed"
		}
	}
	return nil
}

func label(command Command) string {
	text := command.Label
	if strings.TrimSpace(text) == "" {
		text = command.Command
	}
	return shorten(text, maxLabel)
}

// shorten folds text onto one line of at most limit bytes.
func shorten(text string, limit int) string {
	text = strings.Join(strings.Fields(strings.ToValidUTF8(text, "?")), " ")
	if len(text) <= limit {
		return text
	}
	return strings.ToValidUTF8(text[:limit-3], "") + "..."
}

// capped keeps the first bytes and discards the rest, so a noisy command still
// finishes. The buffer is not embedded: its ReadFrom would skip the limit.
type capped struct {
	kept    bytes.Buffer
	left    int
	dropped bool
	status  string
	exit    int
}

func (c *capped) Write(p []byte) (int, error) {
	kept := p[:min(len(p), max(c.left, 0))]
	c.left -= len(kept)
	c.dropped = c.dropped || len(kept) < len(p)
	_, err := c.kept.Write(kept)
	return len(p), err
}

// seccompFilter refuses new Unix sockets. Mounting a project read-only does not
// stop a command from connecting to a socket in it, such as a Docker daemon's,
// which would undo the sandbox. io_uring can also open sockets, so it is
// refused too, as are other architectures' system calls.
func seccompFilter(goarch string) []byte {
	numbers, ok := map[string]struct{ arch, socket uint32 }{
		"amd64": {0xC000003E, 41},
		"arm64": {0xC00000B7, 198},
	}[goarch]
	if !ok {
		return nil
	}
	const (
		load, equal, atLeast, result = 0x20, 0x15, 0x35, 0x06
		allow, deny                  = 0x7FFF0000, 0x00050001 // deny is EPERM
	)
	var program bytes.Buffer
	for _, instruction := range []struct {
		code    uint16
		yes, no uint8
		value   uint32
	}{
		{load, 0, 0, 4},               // architecture
		{equal, 0, 6, numbers.arch},   //
		{load, 0, 0, 0},               // system call
		{atLeast, 4, 0, 0x40000000},   // x32
		{equal, 3, 0, 425},            // io_uring_setup
		{equal, 0, 3, numbers.socket}, //
		{load, 0, 0, 16},              // address family
		{equal, 0, 1, 1},              // AF_UNIX
		{result, 0, 0, deny},
		{result, 0, 0, allow},
	} {
		_ = binary.Write(&program, binary.NativeEndian, instruction)
	}
	return program.Bytes()
}
