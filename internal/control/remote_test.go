package control

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"
	"time"
)

// fakeSSH stands in for ssh. A setup saves its arguments and the script it
// was given, and ends when the test lets it. A tunnel runs until it is ended.
func fakeSSH(t *testing.T) (dir string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the fake ssh is a shell script")
	}
	dir = t.TempDir()
	script := fmt.Sprintf(`#!/bin/sh
case "$*" in
*" -N "*) echo "$*" >>%[1]s/tunnels; exec sleep 600 ;;
*"relay leave"*) echo "$*" >%[1]s/left; exit 0 ;;
esac
echo "$*" >%[1]s/arguments
cat >%[1]s/script.new && mv %[1]s/script.new %[1]s/script
while [ ! -f %[1]s/result ]; do sleep 0.02; done
cat %[1]s/result
[ ! -f %[1]s/fail ]
`, dir)
	path := filepath.Join(dir, "ssh")
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	old := sshCommand
	sshCommand = path
	t.Cleanup(func() { sshCommand = old })
	return dir
}

func waitFile(t *testing.T, path string) string {
	t.Helper()
	for end := time.Now().Add(10 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		// A shell makes the file before it writes to it.
		if body, err := os.ReadFile(path); err == nil && len(body) > 0 {
			return string(body)
		}
	}
	t.Fatalf("%s did not appear", path)
	return ""
}

func TestAddServer(t *testing.T) {
	dir := fakeSSH(t)
	m, err := New(Options{Store: testStore(t), Dir: t.TempDir(), Listen: ":8080", Version: "1.2.3"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = m.Close() })

	for _, target := range []string{"", "-oProxyCommand=evil", "host; rm -rf /", "a b"} {
		if _, err := m.AddServer(t.Context(), NewServer{Target: target}); err == nil {
			t.Errorf("accepted the destination %q", target)
		}
	}

	type result struct {
		view DeviceView
		err  error
	}
	add := func(request NewServer, output string, fails bool, join func(code string)) result {
		t.Helper()
		for _, name := range []string{"script", "result", "fail"} {
			_ = os.Remove(filepath.Join(dir, name))
		}
		done := make(chan result)
		go func() {
			view, err := m.AddServer(context.Background(), request)
			done <- result{view, err}
		}()
		script := waitFile(t, filepath.Join(dir, "script"))
		code := regexp.MustCompile(`CODE='([A-Z0-9]+)'`).FindStringSubmatch(script)
		if code == nil || !strings.Contains(script, "VERSION='1.2.3'") || !strings.Contains(script, "mindctl relay join") {
			t.Fatalf("the script: %s", script)
		}
		join(code[1])
		if fails {
			_ = os.WriteFile(filepath.Join(dir, "fail"), nil, 0o600)
		}
		if err := os.WriteFile(filepath.Join(dir, "result"), []byte(output), 0o600); err != nil {
			t.Fatal(err)
		}
		return <-done
	}
	pair := func(name string) func(string) {
		return func(code string) {
			if _, _, err := m.Pair(code, name); err != nil {
				t.Errorf("pair: %v", err)
			}
		}
	}

	// A server that cannot reach the router gets a tunnel, which is kept.
	added := add(NewServer{Target: "build@10.0.0.7", Name: "it's"}, joinedMark+"tunnel\n", false, pair("it's"))
	if added.err != nil || added.view.Name != "it's" || added.view.SSH != "build@10.0.0.7" {
		t.Fatalf("added: %+v", added)
	}
	arguments := waitFile(t, filepath.Join(dir, "arguments"))
	forwarded := regexp.MustCompile(`-R 127\.0\.0\.1:(\d+):127\.0\.0\.1:8080 -- build@10\.0\.0\.7 sh`).FindStringSubmatch(arguments)
	if forwarded == nil || !strings.Contains(arguments, "BatchMode=yes") {
		t.Fatalf("ssh got: %s", arguments)
	}
	if script := waitFile(t, filepath.Join(dir, "script")); !strings.Contains(script, `NAME='it'\''s'`) ||
		!strings.Contains(script, "TUNNEL='http://127.0.0.1:"+forwarded[1]+"'") {
		t.Fatalf("the script: %.200s", script)
	}
	if tunnel := waitFile(t, filepath.Join(dir, "tunnels")); !strings.Contains(tunnel, "-R 127.0.0.1:"+forwarded[1]+":127.0.0.1:8080 -- build@10.0.0.7") {
		t.Fatalf("the tunnel: %s", tunnel)
	}

	// Removing it ends the tunnel and tells the server to leave.
	if err := m.DeleteDevice(added.view.ID); err != nil {
		t.Fatal(err)
	}
	if left := waitFile(t, filepath.Join(dir, "left")); !strings.Contains(left, "build@10.0.0.7") || !strings.Contains(left, "service uninstall") {
		t.Fatalf("leaving: %s", left)
	}
	m.mu.Lock()
	tunnels := len(m.tunnels)
	m.mu.Unlock()
	if tunnels != 0 {
		t.Fatalf("%d tunnels are left", tunnels)
	}

	// A server that reaches the router itself needs no tunnel.
	_ = os.Remove(filepath.Join(dir, "tunnels"))
	direct := add(NewServer{Target: "gpu", Router: "https://router.example.com"}, joinedMark+"direct\n", false, pair("gpu"))
	if direct.err != nil || direct.view.Name != "gpu" {
		t.Fatalf("direct: %+v", direct)
	}
	m.mu.Lock()
	port, tunnels := m.devices[direct.view.ID].Port, len(m.tunnels)
	m.mu.Unlock()
	if port != 0 || tunnels != 0 {
		t.Fatalf("a direct server has port %d and %d tunnels", port, tunnels)
	}

	// Adding it again replaces it, and does not tell the server to leave.
	_ = os.Remove(filepath.Join(dir, "left"))
	again := add(NewServer{Target: "gpu", Name: "again"}, joinedMark+"tunnel\n", false, pair("again"))
	if devices := m.Devices(); again.err != nil || len(devices) != 2 || devices[1].ID != again.view.ID {
		t.Fatalf("added again: %+v, machines %+v", again, devices)
	}
	if _, err := os.Stat(filepath.Join(dir, "left")); err == nil {
		t.Fatal("the server was told to leave when it was added again")
	}

	// A failed setup says why, and leaves no machine behind.
	failed := add(NewServer{Target: "broken"}, "mindctl has no build for riscv64\n", true, pair("broken"))
	if failed.err == nil || !strings.Contains(failed.err.Error(), "no build for riscv64") {
		t.Fatalf("failed: %+v", failed)
	}
	if devices := m.Devices(); len(devices) != 2 {
		t.Fatalf("machines after a failure: %+v", devices)
	}
	// The code of a setup that ended lets nobody in.
	silent := add(NewServer{Target: "silent"}, "", false, func(string) {})
	if silent.err == nil {
		t.Fatal("a server that did not join was added")
	}
	script := waitFile(t, filepath.Join(dir, "script"))
	if _, _, err := m.Pair(regexp.MustCompile(`CODE='([A-Z0-9]+)'`).FindStringSubmatch(script)[1], "late"); err == nil {
		t.Fatal("a code worked after its setup ended")
	}
}

// The setup script runs here with stand-ins for what it calls, for a user
// whose profile prints a greeting and reads its input.
func TestSetupScript(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the script is for Linux and macOS")
	}
	home := t.TempDir()
	bin := filepath.Join(home, ".local", "bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	for path, body := range map[string]string{
		filepath.Join(home, "login"):  "#!/bin/sh\necho Welcome\ncat >/dev/null\nPATH=/agents:$PATH\nexport PATH\nexec /bin/sh -c \"$2\"\n",
		filepath.Join(bin, "curl"):    "#!/bin/sh\nexit 7\n",
		filepath.Join(bin, "mindctl"): "#!/bin/sh\necho \"$*|$PATH\" >>\"$HOME/calls\"\n",
	} {
		if err := os.WriteFile(path, []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	command := exec.Command("sh")
	command.Env = []string{"HOME=" + home, "SHELL=" + filepath.Join(home, "login"), "PATH=" + os.Getenv("PATH")}
	command.Stdin = strings.NewReader("VERSION=1 ROUTER=https://router.example.com TUNNEL=http://127.0.0.1:40000 CODE=ABC NAME='a b'\n" + setupScript)
	output, err := command.CombinedOutput()
	if err != nil || !strings.HasSuffix(string(output), joinedMark+"tunnel\n") {
		t.Fatalf("the script: %v\n%s", err, output)
	}
	path := "|" + bin + ":/agents:" + os.Getenv("PATH") + "\n"
	want := "serve service" + path + "relay join http://127.0.0.1:40000 ABC --name a b" + path + "serve service install" + path
	if calls := waitFile(t, filepath.Join(home, "calls")); calls != want {
		t.Fatalf("the script ran:\n%swant:\n%s", calls, want)
	}
}

func TestServersKeepTheirTunnelAfterARestart(t *testing.T) {
	dir := fakeSSH(t)
	store, state := testStore(t), t.TempDir()
	m, err := New(Options{Store: store, Dir: state, Listen: "0.0.0.0:9000"})
	if err != nil {
		t.Fatal(err)
	}
	m.mu.Lock()
	device := &Device{ID: "server", Name: "server", Enabled: true, SSH: "host", Port: 41000}
	m.devices[device.ID] = device
	m.touchDevice(device)
	m.mu.Unlock()
	if err := m.Close(); err != nil {
		t.Fatal(err)
	}
	if m, err = New(Options{Store: store, Dir: state, Listen: "0.0.0.0:9000"}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = m.Close() })
	if tunnel := waitFile(t, filepath.Join(dir, "tunnels")); !strings.Contains(tunnel, "-R 127.0.0.1:41000:127.0.0.1:9000 -- host") {
		t.Fatalf("the tunnel: %s", tunnel)
	}
	// A disconnected server has no tunnel.
	off := false
	if err := m.UpdateDevice("server", DeviceChanges{Connected: &off}); err != nil {
		t.Fatal(err)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.tunnels) != 0 {
		t.Fatal("the tunnel of a disconnected server is kept")
	}
}

func TestAddProjectClones(t *testing.T) {
	m := testManager(t, testStore(t), t.TempDir())
	if gitURL.MatchString("ext::sh -c evil") || gitURL.MatchString("-u") || gitURL.MatchString("/a/folder") {
		t.Fatal("something that is no repository URL would be cloned")
	}
	if !gitURL.MatchString("git@github.com:storm-software/mindctl.git") || !gitURL.MatchString("https://github.com/storm-software/mindctl") {
		t.Fatal("a repository URL would not be cloned")
	}
	// A local file URL is not offered to users, but clones the same way.
	old := gitURL
	gitURL = regexp.MustCompile(`^file://`)
	t.Cleanup(func() { gitURL = old })
	source := "file://" + testRepository(t)
	project, err := m.AddProject(source, "")
	if err != nil {
		t.Fatal(err)
	}
	if !project.Git || !strings.HasPrefix(project.Path, filepath.Join(m.dir, "repos")) {
		t.Fatalf("project: %+v", project)
	}
	if again, err := m.AddProject(source, ""); err != nil || again.ID != project.ID {
		t.Fatalf("cloning again: %+v %v", again, err)
	}
	if _, err := m.AddProject("file:///nowhere/"+filepath.Base(project.Path), ""); err == nil {
		t.Fatal("a second repository took the folder of the first")
	}
	if _, err := m.AddProject("file:///nowhere/missing.git", ""); err == nil {
		t.Fatal("a failed clone made a project")
	} else if _, statErr := os.Stat(filepath.Join(m.dir, "repos", "missing")); statErr == nil {
		t.Fatal("a failed clone left its folder")
	}
}

func TestWorktreeSetup(t *testing.T) {
	fakeOnPath(t)
	m := testManager(t, testStore(t), t.TempDir())
	dir := testRepository(t)
	write := func(name, body string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(filepath.Join(dir, name)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write(".gitignore", ".env\nlocal/\nsetup-ran\n")
	write(".mindctl/worktree-setup", "cat .env > setup-ran\n")
	git(t, dir, "add", ".")
	git(t, dir, "commit", "--quiet", "-m", "setup")
	// What Git does not carry: secrets and local settings.
	write(".env", "KEY=1\n")
	write("local/a.json", "{}")
	write("local/skip.txt", "no")
	write(".worktreeinclude", "# copied into worktrees\n.env\nlocal/*.json\n../outside\nkept.txt\nmissing\n")
	project, err := m.AddProject(dir, "")
	if err != nil {
		t.Fatal(err)
	}
	thread, err := m.CreateThread(NewThread{ProjectID: project.ID, Settings: claude, Worktree: true})
	if err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]string{".env": "KEY=1\n", "local/a.json": "{}", "setup-ran": "KEY=1\n", "kept.txt": "original\n"} {
		if body, err := os.ReadFile(filepath.Join(thread.Cwd, name)); err != nil || string(body) != want {
			t.Errorf("%s in the worktree: %q %v", name, body, err)
		}
	}
	if _, err := os.Stat(filepath.Join(thread.Cwd, "local", "skip.txt")); err == nil {
		t.Error("copied a file that was not named")
	}
	if status, err := m.Status(thread.ID); err != nil || status.Changed != 0 {
		t.Errorf("the new worktree has changes: %+v %v", status, err)
	}

	// A setup that fails leaves no worktree or branch behind.
	write(".mindctl/worktree-setup", "echo no network >&2\nexit 3\n")
	git(t, dir, "commit", "--quiet", "-am", "break setup")
	_, err = m.CreateThread(NewThread{ProjectID: project.ID, Settings: claude, Worktree: true, Branch: "second"})
	if err == nil || !strings.Contains(err.Error(), "no network") {
		t.Fatalf("a failed setup: %v", err)
	}
	if branches := git(t, dir, "branch", "--list", "second"); branches != "" {
		t.Fatalf("the branch is left: %q", branches)
	}
	if trees := git(t, dir, "worktree", "list"); strings.Count(trees, "\n") != 1 {
		t.Fatalf("worktrees: %s", trees)
	}
}

func TestLoopback(t *testing.T) {
	for listen, want := range map[string]string{
		":8080": "127.0.0.1:8080", "0.0.0.0:8080": "127.0.0.1:8080", "[::]:8080": "127.0.0.1:8080", "localhost:8080": "127.0.0.1:8080",
		"127.0.0.1:8080": "127.0.0.1:8080", "192.168.1.5:8080": "192.168.1.5:8080", "[::1]:8080": "[::1]:8080", "127.0.0.1:0": "", "": "",
	} {
		if got, ok := loopback(listen); got != want || ok != (want != "") {
			t.Errorf("%q: %q", listen, got)
		}
	}
}
