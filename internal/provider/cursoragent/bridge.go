package cursoragent

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/storm-software/mindctl/internal/inference"
	"github.com/storm-software/mindctl/internal/provider"
)

const (
	readyPrefix  = "cursor-sdk-bridge ready "
	startTimeout = 30 * time.Second
	maxMessage   = 16 << 20
)

type object = map[string]any

// bridge is one running SDK Bridge, spoken to with the Connect protocol in
// JSON. See https://github.com/cursor/sdk-bridge/tree/v1.7.0/docs.
type bridge struct {
	command         *exec.Cmd
	stderr          *os.File
	dir, url, token string
	http            *http.Client
}

// start runs the bridge where it sees the system's programs and an empty
// directory, and nothing of the user's: no home, settings, projects or
// environment. The network stays, because the bridge has to reach Cursor.
func (c *Client) start(ctx context.Context) (*bridge, error) {
	dir, err := os.MkdirTemp("", "mindctl-cursor-")
	if err != nil {
		return nil, err
	}
	b := &bridge{dir: dir, http: &http.Client{Transport: &http.Transport{DisableKeepAlives: true}}}
	home, work := filepath.Join(dir, "home"), filepath.Join(dir, "work")
	if err := errors.Join(os.Mkdir(home, 0o700), os.Mkdir(work, 0o700)); err != nil {
		b.close()
		return nil, err
	}
	args := []string{
		"--unshare-all", "--share-net", "--unshare-user", "--disable-userns", "--cap-drop", "ALL", "--die-with-parent", "--new-session",
	}
	for _, path := range []string{
		"/usr", "/bin", "/lib", "/lib64", "/nix/store",
		"/etc/resolv.conf", "/etc/hosts", "/etc/nsswitch.conf", "/etc/ssl", "/etc/ca-certificates", "/etc/pki", "/etc/static",
	} {
		args = append(args, "--ro-bind-try", path, path)
	}
	args = append(args, "--proc", "/proc", "--dev", "/dev", "--bind", dir, dir, "--ro-bind", c.bridge, c.bridge, "--chdir", work,
		c.bridge, "--workspace", work, "--state-root", filepath.Join(dir, "state"))
	b.command = exec.CommandContext(ctx, c.bwrap, args...)
	// The key is not an argument, because every user can read those.
	b.command.Env = []string{
		"PATH=/usr/bin:/bin", "LANG=C.UTF-8", "HOME=" + home, "TMPDIR=" + dir,
		"CURSOR_API_KEY=" + c.key, "CURSOR_SDK_CLIENT_LANGUAGE=go",
	}
	reader, writer, err := os.Pipe()
	if err != nil {
		b.command = nil
		b.close()
		return nil, err
	}
	b.stderr, b.command.Stderr = reader, writer
	err = b.command.Start()
	_ = writer.Close()
	if err != nil {
		b.command = nil
		b.close()
		return nil, err
	}
	if err := b.handshake(); err != nil {
		b.close()
		if ctx.Err() != nil {
			err = ctx.Err()
		}
		return nil, err
	}
	return b, nil
}

func (b *bridge) handshake() error {
	_ = b.stderr.SetReadDeadline(time.Now().Add(startTimeout))
	lines := bufio.NewScanner(b.stderr)
	for lines.Scan() {
		line, ok := strings.CutPrefix(lines.Text(), readyPrefix)
		if !ok {
			continue
		}
		var ready struct {
			SchemaVersion       int
			Transport, Protocol string
			Port                uint16
			AuthTokenFile       string
		}
		if json.Unmarshal([]byte(line), &ready) != nil || ready.SchemaVersion != 1 || ready.Transport != "tcp" || ready.Protocol != "connect" || ready.Port == 0 {
			return errors.New("the bridge speaks another protocol")
		}
		token, err := os.ReadFile(ready.AuthTokenFile)
		if err != nil {
			return errors.New("the bridge's token cannot be read")
		}
		b.url, b.token = fmt.Sprintf("http://127.0.0.1:%d/sdk.v1.", ready.Port), strings.TrimSpace(string(token))
		// Keep reading, or a full pipe would stop the bridge.
		_ = b.stderr.SetReadDeadline(time.Time{})
		go func() { _, _ = io.Copy(io.Discard, b.stderr) }()
		return nil
	}
	return errors.New("the bridge did not start")
}

// close ends the bridge with everything it started, which shares its process
// namespace, and removes what it wrote.
func (b *bridge) close() {
	if b.command != nil {
		_ = b.command.Process.Kill()
		_ = b.command.Wait()
	}
	if b.stderr != nil {
		_ = b.stderr.Close()
	}
	_ = os.RemoveAll(b.dir)
}

func (b *bridge) post(ctx context.Context, method, contentType string, body []byte) (*http.Response, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, b.url+method, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	request.Header.Set("Authorization", "Bearer "+b.token)
	request.Header.Set("Content-Type", contentType)
	return b.http.Do(request)
}

// createAgent makes a local agent without tools, settings, rules or servers.
func (b *bridge) createAgent(ctx context.Context, key, modelID string) (string, error) {
	body, err := json.Marshal(object{"options": object{
		"model": object{"id": modelID}, "apiKey": key,
		// An empty list means no tools. Without the list there are all of them.
		"tools": object{"names": []string{}},
		"local": object{"cwd": []string{filepath.Join(b.dir, "work")}},
	}})
	if err != nil {
		return "", failed(provider.ErrorInvalidRequest, "agent_create", err)
	}
	response, err := b.post(ctx, "SdkAgentService/CreateAgent", "application/json", body)
	if err != nil {
		return "", failed(provider.ErrorRetryable, "agent_create", err)
	}
	defer response.Body.Close()
	payload, err := io.ReadAll(io.LimitReader(response.Body, maxMessage))
	if err != nil {
		return "", failed(provider.ErrorRetryable, "agent_create", err)
	}
	if response.StatusCode != http.StatusOK {
		return "", connectError("agent_create", payload)
	}
	var created struct {
		AgentID string `json:"agentId"`
		Model   struct{ ID string }
	}
	if json.Unmarshal(payload, &created) != nil || created.AgentID == "" {
		return "", failed(provider.ErrorRetryable, "agent_create", errors.New("invalid bridge response"))
	}
	if created.Model.ID != modelID {
		return "", failed(provider.ErrorRetryable, "agent_create", errors.New("the bridge selected another model"))
	}
	return created.AgentID, nil
}

// send runs the prompt and waits for its answer. From here on the plan may
// have been used, so failures carry no status that says otherwise.
func (b *bridge) send(ctx context.Context, agent, modelID, prompt string) (inference.Result, error) {
	broken := func(err error) (inference.Result, error) {
		return inference.Result{}, failed(provider.ErrorRetryable, "run", errors.Join(ctx.Err(), err))
	}
	body, err := json.Marshal(object{"agentId": agent, "message": object{"text": prompt}})
	if err != nil {
		return broken(err)
	}
	frame := binary.BigEndian.AppendUint32([]byte{0}, uint32(len(body)))
	response, err := b.post(ctx, "SdkAgentService/Send", "application/connect+json", append(frame, body...))
	if err != nil {
		return broken(err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		payload, _ := io.ReadAll(io.LimitReader(response.Body, maxMessage))
		return inference.Result{}, connectError("run", payload)
	}
	var result *inference.Result
	for {
		var head [5]byte
		if _, err := io.ReadFull(response.Body, head[:]); err != nil {
			return broken(errors.New("the bridge's answer was cut off"))
		}
		size := binary.BigEndian.Uint32(head[1:])
		if size > maxMessage || head[0]&^2 != 0 {
			return broken(errors.New("invalid bridge message"))
		}
		payload := make([]byte, size)
		if _, err := io.ReadFull(response.Body, payload); err != nil {
			return broken(errors.New("the bridge's answer was cut off"))
		}
		if head[0] == 2 { // the end of the stream
			var end struct{ Error json.RawMessage }
			if json.Unmarshal(payload, &end) != nil {
				return broken(errors.New("invalid bridge message"))
			}
			if len(end.Error) > 0 {
				return inference.Result{}, connectError("run", end.Error)
			}
			if result == nil {
				return broken(errors.New("the run ended without a result"))
			}
			return *result, nil
		}
		var message runMessage
		if json.Unmarshal(payload, &message) != nil {
			return broken(errors.New("invalid bridge message"))
		}
		if message.SDKMessage != nil && (message.SDKMessage.Type == "tool_call" || message.SDKMessage.Type == "task") {
			return inference.Result{}, failed(provider.ErrorRetryable, "tool_attempt", errors.New("the agent used a tool although it has none"))
		}
		if message.Result == nil {
			continue // Progress, a keepalive or a message this adapter does not know.
		}
		run := message.Result
		if run.Status != "RUN_LIFECYCLE_STATUS_FINISHED" {
			code := run.ErrorCode
			if code == "" {
				code = run.Result.ErrorCode
			}
			return inference.Result{}, coded("run", code)
		}
		if run.Result.Model != nil && run.Result.Model.ID != modelID {
			return broken(errors.New("another model answered"))
		}
		if run.Result.Result == "" {
			return broken(errors.New("the run ended without text"))
		}
		requestID := run.Result.RequestID
		if requestID == "" {
			requestID = run.RunID
		}
		result = &inference.Result{
			ID: run.RunID, Model: ModelPrefix + modelID, ProviderRequestID: requestID, Status: "completed",
			Output: []inference.Item{{Type: "message", Role: "assistant", Text: run.Result.Result}},
			Usage:  run.Result.Usage.normalized(),
		}
	}
}

func connectError(stage string, payload []byte) *provider.Error {
	var body struct {
		Code    string
		Details []struct {
			Debug struct{ SDKErrorCode string }
		}
	}
	_ = json.Unmarshal(payload, &body)
	for _, detail := range body.Details {
		if detail.Debug.SDKErrorCode != "" {
			return coded(stage, detail.Debug.SDKErrorCode)
		}
	}
	return coded(stage, body.Code)
}
