package a2a

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"strings"
)

const maxCard = 1 << 20

// Client calls an agent.
type Client struct {
	// Card is the agent's card, for a client that Fetch returned.
	Card   AgentCard
	url    string
	token  string
	tenant string
}

// NewClient returns a client for an agent whose address is known. It sends
// token, if there is one, as a bearer token.
func NewClient(address, token string) *Client { return &Client{url: address, token: token} }

// Fetch reads an agent's card and returns a client for the first interface
// on it that this package speaks.
func Fetch(ctx context.Context, cardURL, token string) (*Client, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, cardURL, nil)
	if err != nil {
		return nil, err
	}
	request.Header.Set("Accept", "application/json")
	request.Header.Set(VersionHeader, Version)
	if token != "" {
		request.Header.Set("Authorization", "Bearer "+token)
	}
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		return nil, fmt.Errorf("read the agent card: %w", err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("read the agent card: the agent answered %s", response.Status)
	}
	client := &Client{token: token}
	if err := json.NewDecoder(io.LimitReader(response.Body, maxCard)).Decode(&client.Card); err != nil {
		return nil, fmt.Errorf("read the agent card: %w", err)
	}
	for _, known := range client.Card.SupportedInterfaces {
		if known.ProtocolBinding != BindingJSONRPC || known.ProtocolVersion != Version {
			continue
		}
		target, err := url.Parse(known.URL)
		if err != nil || target.Host == "" || target.Scheme != "http" && target.Scheme != "https" {
			return nil, errors.New("the agent card has an invalid address")
		}
		// The card says where the token goes, so it must not go to another
		// host in the clear.
		if token != "" && target.Scheme != "https" && target.Host != request.URL.Host {
			return nil, errors.New("the agent card leads to another host without https; the token is not sent there")
		}
		client.url, client.tenant = known.URL, known.Tenant
		return client, nil
	}
	return nil, fmt.Errorf("the agent does not offer A2A %s over JSON-RPC", Version)
}

// SendMessage sends a message. The answer has a task or a message.
func (c *Client) SendMessage(ctx context.Context, request SendMessageRequest) (StreamResponse, error) {
	request.Tenant = c.tenant
	var result StreamResponse
	err := c.call(ctx, "SendMessage", request, &result)
	if err == nil && result.Task == nil && result.Message == nil {
		err = errors.New("the agent answered without a task or a message")
	}
	return result, err
}

// SendStreamingMessage sends a message and passes on each event until the
// agent ends the stream or each returns an error, which is then returned.
func (c *Client) SendStreamingMessage(ctx context.Context, request SendMessageRequest, each func(StreamResponse) error) error {
	request.Tenant = c.tenant
	return c.stream(ctx, "SendStreamingMessage", request, each)
}

// GetTask returns a task.
func (c *Client) GetTask(ctx context.Context, request GetTaskRequest) (task Task, err error) {
	request.Tenant = c.tenant
	return task, c.call(ctx, "GetTask", request, &task)
}

// ListTasks returns a page of tasks.
func (c *Client) ListTasks(ctx context.Context, request ListTasksRequest) (page ListTasksResponse, err error) {
	request.Tenant = c.tenant
	return page, c.call(ctx, "ListTasks", request, &page)
}

// CancelTask asks the agent to stop a task.
func (c *Client) CancelTask(ctx context.Context, id string) (task Task, err error) {
	return task, c.call(ctx, "CancelTask", CancelTaskRequest{Tenant: c.tenant, ID: id}, &task)
}

// SubscribeToTask follows a task that has not ended, as SendStreamingMessage
// does.
func (c *Client) SubscribeToTask(ctx context.Context, id string, each func(StreamResponse) error) error {
	return c.stream(ctx, "SubscribeToTask", SubscribeToTaskRequest{Tenant: c.tenant, ID: id}, each)
}

// GetExtendedAgentCard returns the card for authenticated clients.
func (c *Client) GetExtendedAgentCard(ctx context.Context) (card AgentCard, err error) {
	return card, c.call(ctx, "GetExtendedAgentCard", struct{}{}, &card)
}

func (c *Client) post(ctx context.Context, method, accept string, params any) (*http.Response, error) {
	encoded, err := json.Marshal(params)
	if err != nil {
		return nil, err
	}
	body, err := json.Marshal(rpcRequest{Version: "2.0", ID: json.RawMessage("1"), Method: method, Params: encoded})
	if err != nil {
		return nil, err
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, c.url, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Accept", accept)
	request.Header.Set(VersionHeader, Version)
	if c.token != "" {
		request.Header.Set("Authorization", "Bearer "+c.token)
	}
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		return nil, fmt.Errorf("reach the agent: %w", err)
	}
	if response.StatusCode < 300 {
		return response, nil
	}
	defer response.Body.Close()
	var refusal struct{ Error struct{ Message string } }
	if json.NewDecoder(io.LimitReader(response.Body, 64<<10)).Decode(&refusal) == nil && refusal.Error.Message != "" {
		return nil, errors.New(refusal.Error.Message)
	}
	return nil, fmt.Errorf("the agent answered %s", response.Status)
}

func decodeResult(body []byte, result any) error {
	var response struct {
		Result json.RawMessage
		Error  *rpcError
	}
	switch err := json.Unmarshal(body, &response); {
	case err != nil:
		return fmt.Errorf("read the agent's answer: %w", err)
	case response.Error != nil:
		return &Error{Code: response.Error.Code, Message: response.Error.Message}
	case len(response.Result) == 0:
		return errors.New("the agent answered without a result")
	}
	if err := json.Unmarshal(response.Result, result); err != nil {
		return fmt.Errorf("read the agent's answer: %w", err)
	}
	return nil
}

func (c *Client) call(ctx context.Context, method string, params, result any) error {
	response, err := c.post(ctx, method, "application/json", params)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	return readResult(response.Body, result)
}

func readResult(from io.Reader, result any) error {
	body, err := io.ReadAll(io.LimitReader(from, maxBody+1))
	if err != nil {
		return fmt.Errorf("read the agent's answer: %w", err)
	}
	if len(body) > maxBody {
		return errors.New("the agent's answer is too large")
	}
	return decodeResult(body, result)
}

func (c *Client) stream(ctx context.Context, method string, params any, each func(StreamResponse) error) error {
	response, err := c.post(ctx, method, "text/event-stream", params)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	if kind, _, _ := mime.ParseMediaType(response.Header.Get("Content-Type")); kind != "text/event-stream" {
		// A refusal comes as a single answer.
		var only StreamResponse
		if err := readResult(response.Body, &only); err != nil {
			return err
		}
		return each(only)
	}
	lines := bufio.NewScanner(response.Body)
	lines.Buffer(nil, maxBody)
	data := []string{}
	for lines.Scan() {
		line := lines.Text()
		if value, found := strings.CutPrefix(line, "data:"); found {
			data = append(data, strings.TrimPrefix(value, " "))
			continue
		}
		if line != "" || len(data) == 0 {
			continue // A comment, or a field that is not used here.
		}
		var event StreamResponse
		if err := decodeResult([]byte(strings.Join(data, "\n")), &event); err != nil {
			return err
		}
		data = data[:0]
		if err := each(event); err != nil {
			return err
		}
	}
	if err := lines.Err(); err != nil {
		return fmt.Errorf("follow the agent: %w", err)
	}
	return nil
}
