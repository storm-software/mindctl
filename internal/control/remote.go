package control

import (
	"bytes"
	"context"
	"crypto/rand"
	_ "embed"
	"fmt"
	"math/big"
	"net"
	"net/url"
	"os/exec"
	"regexp"
	"strings"
	"time"
)

const (
	setupTimeout  = 10 * time.Minute
	leaveTimeout  = time.Minute
	maxTunnelWait = 30 * time.Second
	// joinedMark starts the line in which the setup script says how the
	// server reaches the router: direct or tunnel.
	joinedMark = "mindctl-joined="
)

// sshCommand is the system's SSH client. It reads the user's configuration,
// agent and known hosts, so mindctl holds no keys of its own.
var sshCommand = "ssh"

//go:embed remote.sh
var setupScript string

// An SSH destination: a host, user@host, an alias of ~/.ssh/config, or an
// ssh:// URL. It never starts with a dash, which ssh would read as an option.
var sshTarget = regexp.MustCompile(`^[A-Za-z0-9\[][A-Za-z0-9_.@:/\[\]%+-]*$`)

// NewServer is a machine to set up over SSH.
type NewServer struct {
	// Target is what one would pass to ssh.
	Target string `json:"target"`
	Name   string `json:"name"`
	// Router is the origin at which the server can reach this router. Without
	// one, or if the server cannot reach it, the server connects through an
	// SSH tunnel that this router keeps open.
	Router string `json:"router"`
	// Tunnel uses the tunnel even if the server can reach Router.
	Tunnel bool `json:"tunnel"`
}

// sshOptions never ask for a password or passphrase: nobody could answer.
func sshOptions(extra ...string) []string {
	return append([]string{"-o", "BatchMode=yes", "-o", "ConnectTimeout=15"}, extra...)
}

func forward(port int, listen string) []string {
	return []string{"-o", "ExitOnForwardFailure=yes", "-R", fmt.Sprintf("127.0.0.1:%d:%s", port, listen)}
}

// loopback is where this router listens, as this machine reaches it.
func loopback(listen string) (string, bool) {
	host, port, err := net.SplitHostPort(listen)
	if err != nil || port == "" || port == "0" {
		return "", false
	}
	// One that listens on a single address answers at no other.
	if ip := net.ParseIP(host); ip == nil || ip.IsUnspecified() {
		host = "127.0.0.1"
	}
	return net.JoinHostPort(host, port), true
}

func shellQuote(value string) string {
	return "'" + strings.ReplaceAll(value, "'", `'\''`) + "'"
}

// lastLines keeps the end of a command's output, where its error is.
func lastLines(output []byte, count int) string {
	lines := strings.Split(strings.TrimSpace(string(output)), "\n")
	return strings.Join(lines[max(0, len(lines)-count):], "\n")
}

// AddServer installs mindctl on a machine over SSH, pairs it with this
// router and starts it there as a service. It takes as long as the download.
func (m *Manager) AddServer(ctx context.Context, request NewServer) (DeviceView, error) {
	target := strings.TrimSpace(request.Target)
	if !sshTarget.MatchString(target) {
		return DeviceView{}, fail("give the server as you would to ssh, such as user@host")
	}
	name := strings.TrimSpace(request.Name)
	if name == "" {
		name = target[strings.LastIndex(target, "@")+1:]
	}
	if len(name) > 100 {
		return DeviceView{}, fail("the machine needs a name of at most 100 characters")
	}
	local, tunnels := loopback(m.listen)
	if !m.adding.TryLock() {
		return DeviceView{}, fail("another server is being set up; try again when it is done")
	}
	defer m.adding.Unlock()
	// Removing a server ends on the server itself, which must not undo this.
	m.leaving.Lock()
	defer m.leaving.Unlock()

	// A port the server is unlikely to use. A clash fails the setup, and the
	// next attempt picks another.
	random, err := rand.Int(rand.Reader, big.NewInt(20000))
	if err != nil {
		return DeviceView{}, err
	}
	port := 40000 + int(random.Int64())
	text := rand.Text()[:10]
	m.mu.Lock()
	m.setup = serverPairing{Pairing: Pairing{Code: text, ExpiresAt: time.Now().Add(setupTimeout)}, ssh: target, port: port}
	m.mu.Unlock()
	defer func() {
		m.mu.Lock()
		m.setup = serverPairing{}
		m.mu.Unlock()
	}()

	// A loopback address would be the server's own.
	router := request.Router
	if parsed, err := url.Parse(router); request.Tunnel || err != nil || parsed.Hostname() == "localhost" || net.ParseIP(parsed.Hostname()).IsLoopback() {
		router = ""
	}
	if !tunnels && router == "" {
		return DeviceView{}, fail("this router's address is not known, so the server needs a URL at which it can reach the router")
	}
	arguments := sshOptions()
	variables := fmt.Sprintf("VERSION=%s ROUTER=%s TUNNEL= CODE=%s NAME=%s\n", shellQuote(m.version), shellQuote(router), shellQuote(text), shellQuote(name))
	if tunnels {
		arguments = append(arguments, forward(port, local)...)
		variables = strings.Replace(variables, "TUNNEL=", "TUNNEL="+shellQuote(fmt.Sprintf("http://127.0.0.1:%d", port)), 1)
	}
	ctx, cancel := context.WithTimeout(ctx, setupTimeout)
	defer cancel()
	command := exec.CommandContext(ctx, sshCommand, append(arguments, "--", target, "sh")...)
	command.Stdin = strings.NewReader(variables + setupScript)
	var output bytes.Buffer
	command.Stdout, command.Stderr = &output, &output
	err = command.Run()

	m.mu.Lock()
	device := m.devices[m.setup.device]
	m.mu.Unlock()
	if err != nil {
		if device != nil {
			_ = m.DeleteDevice(device.ID)
		}
		if ctx.Err() != nil {
			return DeviceView{}, fail("setting up " + target + " took too long")
		}
		return DeviceView{}, fail("setting up " + target + " failed:\n" + lastLines(output.Bytes(), 12))
	}
	if device == nil {
		return DeviceView{}, fail("the server did not join:\n" + lastLines(output.Bytes(), 12))
	}
	m.mu.Lock()
	// A server that is added again joined anew, so what it was before is gone.
	// Left in the list, removing that would stop the service of this one.
	var replaced []*Link
	for _, other := range m.devices {
		if other != device && other.SSH == target {
			replaced = append(replaced, m.forget(other))
		}
	}
	if strings.Contains(output.String(), joinedMark+"direct") {
		device.Port = 0
	}
	m.tunnel(device)
	m.touchDevice(device)
	view := m.deviceView(device)
	m.mu.Unlock()
	for _, link := range replaced {
		link.Close()
	}
	return view, m.flush()
}

// tunnel keeps the SSH tunnel of a server that needs one, and ends the one
// of a server that was disconnected. The caller holds mu.
func (m *Manager) tunnel(device *Device) {
	if stop := m.tunnels[device.ID]; stop != nil {
		stop()
		delete(m.tunnels, device.ID)
	}
	local, ok := loopback(m.listen)
	if device.Port == 0 || !device.Enabled || !ok || m.closed {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	m.tunnels[device.ID] = cancel
	arguments := append(sshOptions("-N", "-o", "ServerAliveInterval=15", "-o", "ServerAliveCountMax=3"), forward(device.Port, local)...)
	arguments = append(arguments, "--", device.SSH)
	m.work.Go(func() {
		wait := time.Second
		for ctx.Err() == nil {
			began := time.Now()
			_ = exec.CommandContext(ctx, sshCommand, arguments...).Run()
			if time.Since(began) > maxTunnelWait {
				wait = time.Second
			}
			select {
			case <-ctx.Done():
			case <-time.After(wait):
			}
			wait = min(wait*2, maxTunnelWait)
		}
	})
}

// leave tells a server that was removed to leave this router and to stop the
// service that was installed for it. The server may be unreachable by now.
func (m *Manager) leave(target string) {
	m.background(func() {
		m.leaving.Lock()
		defer m.leaving.Unlock()
		ctx, cancel := context.WithTimeout(context.Background(), leaveTimeout)
		defer cancel()
		go func() {
			select {
			case <-m.stop:
				cancel()
			case <-ctx.Done():
			}
		}()
		script := `PATH="$HOME/.local/bin:$PATH"; mindctl relay leave; mindctl serve service uninstall`
		_ = exec.CommandContext(ctx, sshCommand, append(sshOptions(), "--", target, script)...).Run()
	})
}
