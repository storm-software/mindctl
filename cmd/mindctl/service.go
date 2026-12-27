package main

import (
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"html"
	"io"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"github.com/storm-software/mindctl/internal/config"
)

const (
	systemdUnit = "mindctl.service"
	launchLabel = "com.stormsoftware.mindctl"
)

// serverConfig is what a machine needs to run agents for another router and
// nothing else. Its secrets are made on the machine and never leave it.
const serverConfig = `# Written by "mindctl serve service install" for a machine that runs agents
# for another router. The secrets it names are in service.env beside it.
listen: 127.0.0.1:0
client_auth:
  token_env: MINDCTL_GATEWAY_TOKEN
routing:
  enabled: false
compression:
  enabled: false
sqlite:
  path: %s
encryption:
  active_key_id: local
  keys:
    local: MINDCTL_ENCRYPTION_KEY
management:
  enabled: true
  token_env: MINDCTL_MANAGEMENT_TOKEN
  control:
    enabled: true
`

func serviceEnvPath(configPath string) string {
	return filepath.Join(filepath.Dir(configPath), "service.env")
}

// ensureServerConfig turns harness control on in the user's configuration,
// or writes one for a machine that has none.
func ensureServerConfig() (string, error) {
	path, err := userConfigPath()
	if err != nil {
		return "", err
	}
	if _, err := os.Stat(path); err == nil {
		document, err := readConfig(path)
		if err != nil {
			return "", err
		}
		enabled, err := parseConfigValue("true")
		if err != nil {
			return "", err
		}
		if err := setConfigValue(document, "management.control.enabled", enabled); err != nil {
			return "", err
		}
		return path, writeConfig(path, document)
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", fmt.Errorf("inspect user config: %w", err)
	}
	providers, err := config.ProvidersPath()
	if err != nil {
		return "", err
	}
	state := filepath.Dir(providers)
	for _, dir := range []string{filepath.Dir(path), state} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return "", err
		}
	}
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		return "", err
	}
	secrets := fmt.Sprintf("MINDCTL_GATEWAY_TOKEN=%s\nMINDCTL_MANAGEMENT_TOKEN=%s\nMINDCTL_ENCRYPTION_KEY=%s\n",
		rand.Text()+rand.Text(), rand.Text()+rand.Text(), base64.StdEncoding.EncodeToString(key))
	if err := os.WriteFile(serviceEnvPath(path), []byte(secrets), 0o600); err != nil {
		return "", err
	}
	body := fmt.Sprintf(serverConfig, strconv.Quote(filepath.Join(state, "mindctl.db")))
	return path, os.WriteFile(path, []byte(body), 0o600)
}

func servicePath() (string, error) {
	switch runtime.GOOS {
	case "linux":
		dir, err := os.UserConfigDir()
		return filepath.Join(dir, "systemd", "user", systemdUnit), err
	case "darwin":
		home, err := os.UserHomeDir()
		return filepath.Join(home, "Library", "LaunchAgents", launchLabel+".plist"), err
	}
	return "", fmt.Errorf("mindctl cannot install a service on %s; run `mindctl serve` under your own service manager", runtime.GOOS)
}

// systemctl runs for the user's own manager, also from an SSH session that
// was not given the manager's address.
func systemctl(arguments ...string) error {
	command := exec.Command("systemctl", append([]string{"--user"}, arguments...)...)
	command.Env = os.Environ()
	if os.Getenv("XDG_RUNTIME_DIR") == "" {
		command.Env = append(command.Env, "XDG_RUNTIME_DIR=/run/user/"+strconv.Itoa(os.Getuid()))
	}
	if output, err := command.CombinedOutput(); err != nil {
		return fmt.Errorf("systemctl %s: %s", strings.Join(arguments, " "), firstNonEmptyLine(string(output), err.Error()))
	}
	return nil
}

func firstNonEmptyLine(text, otherwise string) string {
	for line := range strings.Lines(text) {
		if line = strings.TrimSpace(line); line != "" {
			return line
		}
	}
	return otherwise
}

// launchDomain is where launchd runs an agent, and the session type that its
// file must name to run there.
type launchDomain struct{ name, session string }

func launchDomains() []launchDomain {
	uid := strconv.Itoa(os.Getuid())
	// The desktop session has the user's keychain, where agents may keep their
	// logins. A Mac that is reached over SSH only has no such session.
	return []launchDomain{{"gui/" + uid, "Aqua"}, {"user/" + uid, "Background"}}
}

func stopLaunchAgent() {
	for _, domain := range launchDomains() {
		_ = exec.Command("launchctl", "bootout", domain.name+"/"+launchLabel).Run()
	}
}

func installService(out io.Writer) error {
	path, err := servicePath()
	if err != nil {
		return err
	}
	configPath, err := ensureServerConfig()
	if err != nil {
		return err
	}
	executable, err := os.Executable()
	if err != nil {
		return err
	}
	if executable, err = filepath.EvalSymlinks(executable); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	// Agents are found on the PATH of whoever installs the service.
	search, envPath := os.Getenv("PATH"), serviceEnvPath(configPath)
	if runtime.GOOS == "linux" {
		unit := fmt.Sprintf("[Unit]\nDescription=Mindctl\nAfter=network-online.target\n\n[Service]\nExecStart=\"%s\" serve\nEnvironmentFile=-%s\nEnvironment=\"PATH=%s\"\nRestart=always\nRestartSec=2\n\n[Install]\nWantedBy=default.target\n",
			strings.ReplaceAll(executable, "%", "%%"), strings.ReplaceAll(envPath, "%", "%%"), strings.ReplaceAll(search, "%", "%%"))
		if err := os.WriteFile(path, []byte(unit), 0o644); err != nil {
			return err
		}
		// Without lingering, the service ends when the user's last session does.
		if current, err := user.Current(); err != nil || exec.Command("loginctl", "enable-linger", current.Username).Run() != nil {
			fmt.Fprintln(out, "Could not turn on lingering, so mindctl stops when you log out. Run `loginctl enable-linger` to keep it.")
		}
		for _, arguments := range [][]string{{"daemon-reload"}, {"enable", systemdUnit}, {"restart", systemdUnit}} {
			if err := systemctl(arguments...); err != nil {
				return err
			}
		}
	} else {
		variables := "<key>PATH</key><string>" + html.EscapeString(search) + "</string>"
		secrets, err := os.ReadFile(envPath)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		for line := range strings.Lines(string(secrets)) {
			if name, value, found := strings.Cut(strings.TrimSpace(line), "="); found {
				variables += "<key>" + html.EscapeString(name) + "</key><string>" + html.EscapeString(value) + "</string>"
			}
		}
		home, err := os.UserHomeDir()
		if err != nil {
			return err
		}
		plist := func(session string) []byte {
			return fmt.Appendf(nil, `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0"><dict>
<key>Label</key><string>%s</string>
<key>ProgramArguments</key><array><string>%s</string><string>serve</string></array>
<key>EnvironmentVariables</key><dict>%s</dict>
<key>RunAtLoad</key><true/>
<key>KeepAlive</key><true/>
<key>LimitLoadToSessionType</key><string>%s</string>
<key>StandardErrorPath</key><string>%s</string>
</dict></plist>
`, launchLabel, html.EscapeString(executable), variables, session, html.EscapeString(filepath.Join(home, "Library", "Logs", "mindctl.log")))
		}
		stopLaunchAgent()
		var output []byte
		for _, domain := range launchDomains() {
			// The file holds the secrets.
			if err := os.WriteFile(path, plist(domain.session), 0o600); err != nil {
				return err
			}
			if output, err = exec.Command("launchctl", "bootstrap", domain.name, path).CombinedOutput(); err == nil {
				break
			}
		}
		if err != nil {
			return fmt.Errorf("launchctl bootstrap: %s", firstNonEmptyLine(string(output), err.Error()))
		}
	}
	_, err = fmt.Fprintf(out, "Installed and started the mindctl service (%s), with the configuration at %s.\n", path, configPath)
	return err
}

func uninstallService(out io.Writer) error {
	path, err := servicePath()
	if err != nil {
		return err
	}
	if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
		_, err = fmt.Fprintln(out, "The mindctl service is not installed.")
		return err
	}
	if runtime.GOOS == "linux" {
		_ = systemctl("disable", "--now", systemdUnit)
	} else {
		stopLaunchAgent()
	}
	if err := os.Remove(path); err != nil {
		return err
	}
	if runtime.GOOS == "linux" {
		_ = systemctl("daemon-reload")
	}
	_, err = fmt.Fprintln(out, "Stopped and removed the mindctl service. Its configuration and data are kept.")
	return err
}

func newServiceCommand() *cobra.Command {
	service := &cobra.Command{
		Use:   "service",
		Short: "Run mindctl in the background, also after a restart of this machine",
	}
	service.AddCommand(
		&cobra.Command{
			Use:   "install",
			Short: "Install and start mindctl as a service of your user",
			Long: `Install mindctl as a systemd user unit on Linux or a LaunchAgent on macOS, and
start it. Agents that mindctl starts then keep running when you log out.

The service turns on management.control.enabled, which lets people with
management access run commands as you. A machine without a mindctl
configuration gets one that only runs agents for the router it joined with
` + "`mindctl relay join`" + `. Agents are found on the PATH of the shell that runs this
command.`,
			Args: noArgs("unexpected arguments for service install"),
			RunE: func(command *cobra.Command, _ []string) error { return installService(command.OutOrStdout()) },
		},
		&cobra.Command{
			Use:   "uninstall",
			Short: "Stop and remove the service, keeping configuration and data",
			Args:  noArgs("unexpected arguments for service uninstall"),
			RunE:  func(command *cobra.Command, _ []string) error { return uninstallService(command.OutOrStdout()) },
		},
	)
	return service
}
