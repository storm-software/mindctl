package contextbridge

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// project returns a home directory with a secret and a project inside it.
func project(t *testing.T) (home, workspace string) {
	t.Helper()
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	workspace = filepath.Join(home, "work")
	for path, body := range map[string]string{
		"secret": "private-secret", "shared/lib.txt": "shared-library", "work/a.txt": "project-file\n",
	} {
		path = filepath.Join(home, path)
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	return home, workspace
}

func sandbox(t *testing.T, home, workspace string, read ...string) *Sandbox {
	t.Helper()
	sandbox, err := NewSandbox(context.Background(), home, workspace, read)
	if err != nil {
		t.Skipf("no sandbox here: %v", err)
	}
	return sandbox
}

func TestSandboxDeniesEverythingButTheProject(t *testing.T) {
	home, workspace := project(t)
	t.Setenv("MINDCTL_GATEWAY_TOKEN", "private-token")
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	_, port, _ := net.SplitHostPort(listener.Addr().String())
	// Unix socket paths are short, so this one is opened relative to its directory.
	t.Chdir(workspace)
	docker, err := net.Listen("unix", "docker.sock")
	if err != nil {
		t.Fatal(err)
	}
	defer docker.Close()
	if err := os.Symlink(filepath.Join(home, "secret"), filepath.Join(workspace, "link")); err != nil {
		t.Fatal(err)
	}

	sandbox := sandbox(t, home, workspace, filepath.Join(home, "shared"))
	for name, test := range map[string]struct{ command, want string }{
		"project file":      {"cat a.txt", "passed"},
		"approved read":     {"cat ../shared/lib.txt", "passed"},
		"temporary file":    {"echo x > /tmp/x && echo y > ~/y && cat /tmp/x ~/y", "passed"},
		"home":              {"cat ../secret", "failed"},
		"symlink":           {"cat link", "failed"},
		"process root":      {"cat /proc/1/root" + home + "/secret /proc/$PPID/root" + home + "/secret", "failed"},
		"project write":     {"echo x > a.txt", "failed"},
		"approved write":    {"echo x > ../shared/lib.txt", "failed"},
		"environment":       {"env | grep -q private-token", "failed"},
		"other processes":   {"cat /proc/*/environ | grep -aq private-token", "failed"},
		"network":           {"exec 3<>/dev/tcp/127.0.0.1/" + port, "failed"},
		"nested namespace":  {"unshare -Ur true", "failed"},
		"raised limit":      {"ulimit -u 100000", "failed"},
		"failing assertion": {"exit 3", "failed"},
	} {
		t.Run(name, func(t *testing.T) {
			text, outcomes, err := sandbox.Batch(context.Background(), []Command{{Command: test.command}}, 20*time.Second, 1<<20)
			if err != nil || outcomes[0].Status != test.want {
				t.Fatalf("%s = %+v, %v\n%s", test.command, outcomes, err, text)
			}
			if strings.Contains(text, "private-secret") {
				t.Fatalf("secret reached the output: %s", text)
			}
		})
	}
	t.Run("unix socket", func(t *testing.T) {
		script := "python3 -c 'import socket; socket.socketpair(); print(\"pair\"); socket.socket(socket.AF_UNIX).connect(\"docker.sock\"); print(\"connected\")'"
		text, _, err := sandbox.Batch(context.Background(), []Command{{Command: script}}, 20*time.Second, 1<<20)
		if err == nil && strings.Contains(text, "command not found") {
			t.Skip("python3 is not installed")
		}
		if err != nil || !strings.Contains(text, "\npair\n") || !strings.Contains(text, "Operation not permitted") {
			t.Fatalf("socket = %s, %v", text, err)
		}
	})
	if _, err := os.Stat(filepath.Join(home, "y")); !os.IsNotExist(err) {
		t.Fatal("a command wrote to the real home directory")
	}
}

func TestSandboxRefusesUnsafeProjects(t *testing.T) {
	home, workspace := project(t)
	sandbox(t, home, workspace)
	for _, directory := range []string{home, filepath.Dir(home), "/"} {
		if _, err := NewSandbox(context.Background(), home, directory, nil); err == nil {
			t.Errorf("%s was accepted", directory)
		}
	}
	t.Setenv("PATH", t.TempDir())
	if _, err := NewSandbox(context.Background(), home, workspace, nil); err == nil || !strings.Contains(err.Error(), "bubblewrap") {
		t.Fatalf("without bubblewrap = %v", err)
	}
}

func TestBatchReportsPartialFailuresTimeoutsAndLimits(t *testing.T) {
	home, workspace := project(t)
	sandbox := sandbox(t, home, workspace)
	text, outcomes, err := sandbox.Batch(context.Background(), []Command{
		{Label: "first\nline", Command: "echo one"},
		{Command: "echo wrong >&2; exit 7"},
		{Command: "head -c 1000000 /dev/zero | tr '\\0' x"},
		{Command: "echo before; sleep 60 & sleep 60"},
		{Command: "echo never"},
	}, 3*time.Second, 40000)
	if err != nil {
		t.Fatal(err)
	}
	var statuses []string
	for _, outcome := range outcomes {
		statuses = append(statuses, outcome.Status)
	}
	if got := strings.Join(statuses, " "); got != "passed failed passed timed_out not_run" {
		t.Fatalf("statuses = %s", got)
	}
	lines := strings.Split(text, "\n")
	if outcomes[0].Label != "first line" || outcomes[1].ExitCode != 7 || lines[outcomes[1].StartLine] != "wrong" || outcomes[1].EndLine != outcomes[1].StartLine+1 {
		t.Fatalf("outcomes = %+v\n%.200s", outcomes, text)
	}
	if !outcomes[2].Truncated || len(text) > 40000 || !strings.Contains(text, "before\n") || strings.Contains(text, "never\n") {
		t.Fatalf("limits: %d bytes, %+v", len(text), outcomes)
	}

	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(300*time.Millisecond, cancel)
	started := time.Now()
	if _, outcomes, err = sandbox.Batch(ctx, []Command{{Command: "sleep 60"}}, time.Minute, 1000); err != nil || outcomes[0].Status != "cancelled" || time.Since(started) > 10*time.Second {
		t.Fatalf("cancelled = %+v, %v after %s", outcomes, err, time.Since(started))
	}
	for _, commands := range [][]Command{nil, make([]Command, MaxCommands+1), {{Command: " "}}} {
		if _, _, err := sandbox.Batch(context.Background(), commands, time.Second, 1000); err == nil {
			t.Errorf("%d invalid commands were accepted", len(commands))
		}
	}
}

func TestReadFileStaysInTheProject(t *testing.T) {
	home, workspace := project(t)
	if err := os.Symlink(filepath.Join(home, "secret"), filepath.Join(workspace, "link")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(workspace, "binary"), []byte{'a', 0}, 0600); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"a.txt", filepath.Join(workspace, "a.txt")} {
		if text, err := ReadFile(workspace, path, 100); err != nil || text != "project-file\n" {
			t.Errorf("%s = %q, %v", path, text, err)
		}
	}
	for _, path := range []string{"../secret", filepath.Join(home, "secret"), "link", ".", "missing", "binary", ""} {
		if text, err := ReadFile(workspace, path, 100); err == nil || strings.Contains(err.Error(), "private") {
			t.Errorf("%q = %q, %v", path, text, err)
		}
	}
	if _, err := ReadFile(workspace, "a.txt", 5); err == nil {
		t.Error("an oversized file was read")
	}
}

func TestFetchChecksEveryHop(t *testing.T) {
	var server *httptest.Server
	reached := false
	server = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, port, _ := net.SplitHostPort(server.Listener.Addr().String())
		switch r.URL.Path {
		case "/ok":
			_, _ = w.Write([]byte("documentation"))
		case "/again":
			http.Redirect(w, r, "/ok", http.StatusFound)
		case "/host":
			http.Redirect(w, r, "https://localhost:"+port+"/reached", http.StatusFound)
		case "/plain":
			http.Redirect(w, r, "http://"+r.Host+"/reached", http.StatusFound)
		case "/private":
			http.Redirect(w, r, "https://127.0.0.2:"+port+"/reached", http.StatusFound)
		case "/loop":
			http.Redirect(w, r, "/loop", http.StatusFound)
		case "/reached":
			reached = true
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	host := server.Listener.Addr().String()
	_, port, _ := net.SplitHostPort(host)
	fetcher := func(allowed func(netip.Addr) bool) *Fetcher {
		fetcher := newFetcher([]string{host, "127.0.0.2:" + port}, allowed)
		fetcher.transport.TLSClientConfig = server.Client().Transport.(*http.Transport).TLSClientConfig
		return fetcher
	}
	first := fetcher(func(address netip.Addr) bool { return address.String() == "127.0.0.1" })
	for _, path := range []string{"/ok", "/again"} {
		if text, err := first.Fetch(context.Background(), server.URL+path, 100); err != nil || text != "documentation" {
			t.Errorf("%s = %q, %v", path, text, err)
		}
	}
	for path, want := range map[string]string{
		"/host": "not approved", "/plain": "only https", "/private": "private network", "/loop": "too many redirects", "/missing": "404",
	} {
		if _, err := first.Fetch(context.Background(), server.URL+path, 100); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s = %v, want %s", path, err, want)
		}
	}
	if _, err := first.Fetch(context.Background(), server.URL+"/ok", 5); err == nil {
		t.Error("an oversized page was indexed")
	}
	// The real address check refuses this server although its host is approved.
	if _, err := fetcher(publicAddress).Fetch(context.Background(), server.URL+"/ok", 100); err == nil || !strings.Contains(err.Error(), "private network") {
		t.Errorf("loopback = %v", err)
	}
	for _, address := range []string{"https://other.example/x", "http://" + host + "/ok", "https://user:pass@" + host + "/ok", "file:///etc/passwd", "::"} {
		if _, err := first.Fetch(context.Background(), address, 100); err == nil {
			t.Errorf("%s was fetched", address)
		}
	}
	if reached {
		t.Fatal("a refused redirect was followed")
	}
}

func TestPublicAddress(t *testing.T) {
	for address, want := range map[string]bool{
		"1.1.1.1": true, "2606:4700::1111": true,
		"127.0.0.1": false, "10.0.0.1": false, "172.16.0.1": false, "192.168.1.1": false, "169.254.169.254": false, "100.100.100.200": false,
		"0.0.0.0": false, "0.1.2.3": false, "224.0.0.1": false, "255.255.255.255": false, "198.18.0.1": false,
		"::1": false, "::": false, "fe80::1": false, "fd00::1": false, "64:ff9b::a00:1": false, "2002:a00:1::": false, "2001::1": false, "ff02::1": false,
	} {
		if got := publicAddress(netip.MustParseAddr(address)); got != want {
			t.Errorf("%s = %v", address, got)
		}
	}
}
