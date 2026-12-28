// Package cursoragent answers a plain text prompt with a local Cursor SDK
// agent that has no tools, billed to the plan of the key's owner. Cursor
// offers no model inference API, so this is an agent run and not a completion.
package cursoragent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"time"

	"github.com/storm-software/mindctl/internal/config"
	"github.com/storm-software/mindctl/internal/domain"
	"github.com/storm-software/mindctl/internal/inference"
	"github.com/storm-software/mindctl/internal/provider"
	"github.com/storm-software/mindctl/internal/upstreamauth"
)

const (
	// ModelPrefix sets Cursor's models apart from the same models elsewhere.
	// What follows it is the SDK's model ID.
	ModelPrefix = config.ProtocolCursorAgent + "/"

	runTimeout = 5 * time.Minute
)

// Client runs one agent for each request, in a sandbox of its own.
type Client struct {
	bwrap, bridge, key string
	owner              func(context.Context) bool
	// ponytail: one run at a time; raise the capacity if the owner needs more.
	slot chan struct{}
}

// New returns a client for the SDK Bridge executable at bridge. owner reports
// whether a request comes from the person whose key this is. It fails where
// runs cannot be isolated.
func New(bridge, key string, owner func(context.Context) bool) (*Client, error) {
	bwrap, err := exec.LookPath("bwrap")
	if err != nil {
		return nil, errors.New("cursor-agent needs Linux with bubblewrap; install the bubblewrap package")
	}
	if bridge, err = filepath.EvalSymlinks(bridge); err != nil {
		return nil, fmt.Errorf("cursor-agent bridge: %w", err)
	}
	if info, err := os.Stat(bridge); err != nil || !info.Mode().IsRegular() || info.Mode()&0o111 == 0 {
		return nil, fmt.Errorf("cursor-agent bridge %s is not an executable file", bridge)
	}
	if owner == nil {
		return nil, errors.New("cursor-agent needs an owner")
	}
	return &Client{bwrap: bwrap, bridge: bridge, key: key, owner: owner, slot: make(chan struct{}, 1)}, nil
}

// Stream is refused: the order of deltas, cancellation and late errors of the
// bridge are not verified.
func (c *Client) Stream(context.Context, domain.Model, inference.Request) (provider.Stream, error) {
	return nil, rejected("cursor-agent models do not stream; set stream to false")
}

// Execute runs one prompt. None of its errors may be retried: once the prompt
// is sent, a failed run can have used the plan too.
func (c *Client) Execute(ctx context.Context, model domain.Model, request inference.Request) (inference.Result, error) {
	prompt, err := promptOf(request)
	if err != nil {
		return inference.Result{}, err
	}
	modelID, ok := strings.CutPrefix(model.UpstreamID, ModelPrefix)
	if !ok || modelID == "" || model.PriceBorrowed {
		return inference.Result{}, rejected("only configured cursor-agent models can be used")
	}
	if !c.owner(ctx) {
		return inference.Result{}, rejected("this model is only for the owner of its Cursor account")
	}
	if attempt, ok := upstreamauth.AttemptFrom(ctx); c.key == "" || ok && attempt.APIKey != c.key {
		return inference.Result{}, rejected("cursor-agent models use only the configured key")
	}
	select {
	case c.slot <- struct{}{}:
		defer func() { <-c.slot }()
	case <-ctx.Done():
		return inference.Result{}, failed(provider.ErrorRetryable, "queue", ctx.Err())
	}
	ctx, cancel := context.WithTimeout(ctx, runTimeout)
	defer cancel()

	b, err := c.start(ctx)
	if err != nil {
		// Nothing was sent, so the plan was not used.
		return inference.Result{}, unsent(failed(provider.ErrorRetryable, "bridge_start", err))
	}
	defer b.close()
	agent, err := b.createAgent(ctx, c.key, modelID)
	if err != nil {
		return inference.Result{}, unsent(err)
	}
	return b.send(ctx, agent, modelID, prompt)
}

// promptOf returns the only input this adapter takes: one user message of
// text. Everything else a request can hold is refused, also what is added to
// it later.
func promptOf(request inference.Request) (string, error) {
	rest := request
	// These identify the request and do not change its answer.
	rest.ID, rest.Model, rest.SessionKey, rest.PromptCacheKey, rest.ClientMetadata = "", "", "", "", nil
	rest.Input = nil
	if len(rest.Tools) == 0 {
		rest.Tools = nil
		if rest.ToolChoice == "auto" || rest.ToolChoice == "none" {
			rest.ToolChoice = ""
		}
	}
	if len(rest.Include) == 0 {
		rest.Include = nil
	}
	if !reflect.DeepEqual(rest, inference.Request{}) {
		return "", rejected("cursor-agent models take one plain user message, without instructions, tools, output limits or other controls")
	}
	if len(request.Input) != 1 {
		return "", rejected("cursor-agent models take one user message, without history")
	}
	item := request.Input[0]
	text := item.Text
	for _, part := range item.Content {
		if part.Type != "input_text" && part.Type != "text" {
			return "", rejected("cursor-agent models take only text")
		}
	}
	item.ID, item.Text, item.Content = "", "", nil
	if !reflect.DeepEqual(item, inference.Item{Type: "message", Role: "user"}) || strings.TrimSpace(text) == "" {
		return "", rejected("cursor-agent models take one user message of text")
	}
	return text, nil
}

// rejected refuses a request before anything is started for it.
func rejected(message string) *provider.Error {
	return &provider.Error{
		Kind: provider.ErrorInvalidRequest, Status: 400, UpstreamCode: "unsupported_feature", UpstreamMessage: message,
		Final: true, FailureStage: "rejected", Err: errors.New(message),
	}
}

func failed(kind provider.ErrorKind, stage string, err error) *provider.Error {
	return &provider.Error{Kind: kind, FailureStage: stage, Final: true, Err: err}
}

// unsent marks a failure from before the prompt was sent, which is not billed.
func unsent(err error) error {
	var failure *provider.Error
	if errors.As(err, &failure) && failure.Status == 0 {
		failure.Status = 502
	}
	return err
}

var plainCode = regexp.MustCompile(`^[A-Za-z0-9_]{1,64}$`)

// coded classifies a code of the bridge. Its messages are dropped, because
// they can quote the request.
func coded(stage, code string) *provider.Error {
	if !plainCode.MatchString(code) {
		code = "unknown"
	}
	has := func(parts ...string) bool {
		for _, part := range parts {
			if strings.Contains(strings.ToLower(code), part) {
				return true
			}
		}
		return false
	}
	kind := provider.ErrorRetryable
	switch {
	case has("usage_limit", "rate_limit", "resource_exhausted", "quota"):
		kind = provider.ErrorRateLimit
	case has("unauth", "api_key", "plan_required", "forbidden", "permission_denied"):
		kind = provider.ErrorAuthentication
	case has("invalid_model", "validation", "invalid_argument"):
		kind = provider.ErrorInvalidRequest
	}
	failure := failed(kind, stage, errors.New("cursor bridge: "+code))
	failure.UpstreamCode = code
	return failure
}

type tokenUsage struct {
	Input      int64 `json:"inputTokens,string"`
	Output     int64 `json:"outputTokens,string"`
	CacheRead  int64 `json:"cacheReadTokens,string"`
	CacheWrite int64 `json:"cacheWriteTokens,string"`
}

// normalized counts the cache among the input, as mindctl does for every
// provider but Anthropic. The SDK reports them apart.
func (u *tokenUsage) normalized() inference.Usage {
	if u == nil || min(u.Input, u.Output, u.CacheRead, u.CacheWrite) < 0 {
		return inference.Usage{}
	}
	return inference.Usage{
		InputTokens: u.Input + u.CacheRead + u.CacheWrite, OutputTokens: u.Output,
		CachedInputTokens: u.CacheRead, CacheWriteInputTokens: u.CacheWrite, Known: true,
	}
}

type runMessage struct {
	SDKMessage *struct{ Type string } `json:"sdkMessage"`
	Result     *struct {
		Status    string
		ErrorCode string
		RunID     string `json:"runId"`
		Result    struct {
			Result    string
			ErrorCode string
			RequestID string `json:"requestId"`
			Model     *struct{ ID string }
			Usage     *tokenUsage
		}
	}
	Done json.RawMessage
}
