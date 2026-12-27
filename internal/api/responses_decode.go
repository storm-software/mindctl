package api

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/storm-software/mindctl/internal/domain"
	"github.com/storm-software/mindctl/internal/inference"
)

// Controls are gateway-specific request controls carried in HTTP headers.
type Controls struct {
	MinTier, MaxTier *domain.Tier
	AllowEscalation  *bool
}

// DecodeResponseRequest strictly decodes the supported portable Responses
// subset. It never accepts gateway or provider credentials in the JSON body.
func DecodeResponseRequest(w http.ResponseWriter, r *http.Request, maxBodyBytes int64) (inference.Request, Controls, error) {
	if maxBodyBytes <= 0 {
		return inference.Request{}, Controls{}, inference.Invalid("body", "limit must be positive")
	}
	body := http.MaxBytesReader(w, r.Body, maxBodyBytes)
	defer body.Close()
	var wire responseRequest
	if err := decodeOne(body, &wire); err != nil {
		return inference.Request{}, Controls{}, decodeError(err)
	}
	request, err := wire.request()
	if err != nil {
		return inference.Request{}, Controls{}, err
	}
	controls, err := decodeControls(r)
	if err != nil {
		return inference.Request{}, Controls{}, err
	}
	if err := inference.ValidateRequest(request); err != nil {
		return inference.Request{}, Controls{}, err
	}
	return request, controls, nil
}

type responseRequest struct {
	Model              string              `json:"model"`
	Instructions       string              `json:"instructions"`
	Input              json.RawMessage     `json:"input"`
	Tools              []wireTool          `json:"tools"`
	ToolChoice         string              `json:"tool_choice"`
	ParallelToolCalls  *bool               `json:"parallel_tool_calls"`
	Reasoning          *wireReasoning      `json:"reasoning"`
	Store              *bool               `json:"store"`
	Text               *wireText           `json:"text"`
	Stream             bool                `json:"stream"`
	StreamOptions      *wireStreamOptions  `json:"stream_options"`
	Include            []string            `json:"include"`
	ServiceTier        string              `json:"service_tier"`
	PromptCacheKey     string              `json:"prompt_cache_key"`
	ClientMetadata     map[string]string   `json:"client_metadata"`
	AccessPrograms     *wireAccessPrograms `json:"access_programs"`
	MaxOutputTokens    int64               `json:"max_output_tokens"`
	PreviousResponseID string              `json:"previous_response_id"`
}

type wireReasoning struct {
	Effort  string `json:"effort"`
	Summary string `json:"summary"`
	Context string `json:"context"`
}

type wireStreamOptions struct {
	ReasoningSummaryDelivery string `json:"reasoning_summary_delivery"`
}

type wireAccessPrograms struct {
	Cyber string `json:"cyber"`
}

type wireText struct {
	Verbosity string                `json:"verbosity"`
	Format    *wireJSONSchemaFormat `json:"format"`
}

type wireJSONSchemaFormat struct {
	Type        string          `json:"type"`
	Name        string          `json:"name"`
	Description string          `json:"description"`
	Schema      json.RawMessage `json:"schema"`
	Strict      bool            `json:"strict"`
}

type wireTool struct {
	Type              string          `json:"type"`
	Name              string          `json:"name"`
	Description       string          `json:"description"`
	Parameters        json.RawMessage `json:"parameters"`
	Format            *wireToolFormat `json:"format"`
	DeferLoading      *bool           `json:"defer_loading"`
	ExternalWebAccess *bool           `json:"external_web_access"`
	Tools             []wireTool      `json:"tools"`
	Strict            bool            `json:"strict"`
}

type wireToolFormat struct {
	Type       string `json:"type"`
	Syntax     string `json:"syntax"`
	Definition string `json:"definition"`
}

type wireInputItem struct {
	ID               string          `json:"id"`
	Type             string          `json:"type"`
	Role             string          `json:"role"`
	Author           string          `json:"author"`
	Recipient        string          `json:"recipient"`
	Text             string          `json:"text"`
	CallID           string          `json:"call_id"`
	Name             string          `json:"name"`
	Namespace        string          `json:"namespace"`
	Input            string          `json:"input"`
	Content          json.RawMessage `json:"content"`
	ImageURL         json.RawMessage `json:"image_url"`
	Arguments        json.RawMessage `json:"arguments"`
	Output           json.RawMessage `json:"output"`
	Status           string          `json:"status"`
	Summary          json.RawMessage `json:"summary"`
	EncryptedContent json.RawMessage `json:"encrypted_content"`
	Tools            []wireTool      `json:"tools"`
}

type wireContentPart struct {
	Type             string          `json:"type"`
	Text             string          `json:"text"`
	EncryptedContent string          `json:"encrypted_content"`
	ImageURL         json.RawMessage `json:"image_url"`
	// Codex sends it with every image.
	Detail string `json:"detail"`
}

func (wire responseRequest) request() (inference.Request, error) {
	if wire.Store != nil && *wire.Store {
		return inference.Request{}, inference.Invalid("store", "must be false")
	}
	if wire.ToolChoice != "" && wire.ToolChoice != "auto" {
		return inference.Request{}, inference.Invalid("tool_choice", "only auto is supported")
	}
	input, err := decodeInput(wire.Input)
	if err != nil {
		return inference.Request{}, err
	}
	request := inference.Request{
		Model: wire.Model, Instructions: wire.Instructions, Input: input,
		ToolChoice: wire.ToolChoice, ParallelToolCalls: cloneBool(wire.ParallelToolCalls),
		Include: append([]string(nil), wire.Include...), ServiceTier: wire.ServiceTier,
		PromptCacheKey: wire.PromptCacheKey, ClientMetadata: cloneStrings(wire.ClientMetadata),
		Stream: wire.Stream, MaxOutputTokens: wire.MaxOutputTokens, PreviousResponseID: wire.PreviousResponseID,
	}
	if wire.Reasoning != nil {
		request.Reasoning = &inference.ReasoningOptions{Effort: wire.Reasoning.Effort, Summary: wire.Reasoning.Summary, Context: wire.Reasoning.Context}
	}
	if wire.StreamOptions != nil {
		request.StreamOptions = &inference.StreamOptions{ReasoningSummaryDelivery: wire.StreamOptions.ReasoningSummaryDelivery}
	}
	if wire.AccessPrograms != nil {
		request.AccessPrograms = &inference.AccessPrograms{Cyber: wire.AccessPrograms.Cyber}
	}
	for _, tool := range wire.Tools {
		request.Tools = append(request.Tools, decodeWireTool(tool))
	}
	if wire.Text != nil && wire.Text.Format != nil {
		format := wire.Text.Format
		request.TextFormat = &inference.JSONSchemaFormat{Type: format.Type, Name: format.Name, Description: format.Description, Schema: format.Schema, Strict: format.Strict}
	}
	if wire.Text != nil {
		request.TextVerbosity = wire.Text.Verbosity
	}
	return request, nil
}

func cloneStrings(values map[string]string) map[string]string {
	if values == nil {
		return nil
	}
	cloned := make(map[string]string, len(values))
	for key, value := range values {
		cloned[key] = value
	}
	return cloned
}

func cloneBool(value *bool) *bool {
	if value == nil {
		return nil
	}
	cloned := *value
	return &cloned
}

func decodeInput(raw json.RawMessage) ([]inference.Item, error) {
	if len(raw) == 0 {
		return nil, inference.Invalid("input", "is required")
	}
	var text string
	if err := decodeStrict(raw, &text); err == nil {
		return []inference.Item{{Type: "message", Role: "user", Text: text}}, nil
	}
	var values []json.RawMessage
	if err := decodeStrict(raw, &values); err != nil {
		return nil, inference.Invalid("input", "must be a string or item array")
	}
	items := make([]inference.Item, 0, len(values))
	for index, value := range values {
		var item wireInputItem
		if err := decodeStrict(value, &item); err != nil {
			return nil, inference.Invalid(fmt.Sprintf("input[%d]", index), "contains an unknown or malformed field")
		}
		decoded, err := item.canonical()
		if err != nil {
			return nil, inference.Invalid(fmt.Sprintf("input[%d]", index), err.Error())
		}
		items = append(items, decoded...)
	}
	return items, nil
}

func (wire wireInputItem) canonical() ([]inference.Item, error) {
	switch wire.Type {
	case "message":
		return decodeMessage(wire)
	case "function_call":
		return []inference.Item{{ID: wire.ID, Type: wire.Type, CallID: wire.CallID, Name: wire.Name, Namespace: wire.Namespace, Arguments: wire.Arguments}}, nil
	case "function_call_output":
		return []inference.Item{{ID: wire.ID, Type: wire.Type, CallID: wire.CallID, Output: wire.Output}}, nil
	case "reasoning":
		return []inference.Item{{
			ID: wire.ID, Type: wire.Type, Summary: append(json.RawMessage(nil), wire.Summary...), EncryptedContent: append(json.RawMessage(nil), wire.EncryptedContent...),
			ContinuationProvider: "openai",
		}}, nil
	case "agent_message":
		return decodeAgentMessage(wire)
	case "custom_tool_call":
		return []inference.Item{{ID: wire.ID, Type: wire.Type, CallID: wire.CallID, Name: wire.Name, Namespace: wire.Namespace, Input: wire.Input}}, nil
	case "custom_tool_call_output":
		return []inference.Item{{ID: wire.ID, Type: wire.Type, CallID: wire.CallID, Name: wire.Name, Output: wire.Output}}, nil
	case "additional_tools":
		if len(wire.Tools) == 0 {
			return nil, nil
		}
		item := inference.Item{ID: wire.ID, Type: wire.Type, Role: wire.Role}
		for _, tool := range wire.Tools {
			item.Tools = append(item.Tools, decodeWireTool(tool))
		}
		return []inference.Item{item}, nil
	default:
		if strings.HasSuffix(wire.Type, "_call_output") {
			return []inference.Item{{ID: wire.ID, Type: wire.Type, CallID: wire.CallID, Output: wire.Output}}, nil
		}
		return nil, fmt.Errorf("unsupported item type %q", wire.Type)
	}
}

func decodeAgentMessage(wire wireInputItem) ([]inference.Item, error) {
	var parts []json.RawMessage
	if err := decodeStrict(wire.Content, &parts); err != nil || len(parts) == 0 {
		return nil, errors.New("agent message content must be a non-empty array")
	}
	item := inference.Item{
		ID: wire.ID, Type: wire.Type, Author: wire.Author, Recipient: wire.Recipient,
		ContinuationProvider: "openai",
	}
	for _, raw := range parts {
		var part wireContentPart
		if err := decodeStrict(raw, &part); err != nil || part.Detail != "" {
			return nil, errors.New("agent message content contains an unknown or malformed field")
		}
		switch part.Type {
		case "input_text", "output_text":
			item.Content = append(item.Content, inference.ContentPart{Type: part.Type, Text: part.Text})
		case "encrypted_content":
			item.Content = append(item.Content, inference.ContentPart{Type: part.Type, EncryptedContent: part.EncryptedContent})
		default:
			return nil, fmt.Errorf("unsupported agent message content type %q", part.Type)
		}
	}
	return []inference.Item{item}, nil
}

func decodeMessage(wire wireInputItem) ([]inference.Item, error) {
	var text string
	if err := decodeStrict(wire.Content, &text); err == nil {
		return []inference.Item{{ID: wire.ID, Type: "message", Role: wire.Role, Text: text}}, nil
	}
	var parts []json.RawMessage
	if err := decodeStrict(wire.Content, &parts); err != nil {
		return nil, errors.New("message content must be text or content parts")
	}
	item := inference.Item{ID: wire.ID, Type: "message", Role: wire.Role}
	for _, raw := range parts {
		var part wireContentPart
		// "detail" belongs to an image; on anything else it is still an unknown field.
		if err := decodeStrict(raw, &part); err != nil || (part.Detail != "" && part.Type != "input_image") {
			return nil, errors.New("message content contains an unknown or malformed field")
		}
		switch part.Type {
		case "input_text", "output_text":
			item.Content = append(item.Content, inference.ContentPart{Type: part.Type, Text: part.Text})
			item.Text += part.Text
		case "input_image":
			imageURL := append(json.RawMessage(nil), part.ImageURL...)
			item.Content = append(item.Content, inference.ContentPart{Type: part.Type, ImageURL: imageURL, ImageDetail: part.Detail})
			if len(item.ImageURL) == 0 {
				item.ImageURL = append(json.RawMessage(nil), imageURL...)
			}
		default:
			return nil, fmt.Errorf("unsupported content type %q", part.Type)
		}
	}
	return []inference.Item{item}, nil
}

func decodeWireTool(tool wireTool) inference.Tool {
	decoded := inference.Tool{
		Type: tool.Type, Name: tool.Name, Description: tool.Description,
		Parameters: append(json.RawMessage(nil), tool.Parameters...), DeferLoading: cloneBool(tool.DeferLoading), ExternalWebAccess: cloneBool(tool.ExternalWebAccess), Strict: tool.Strict,
	}
	if tool.Format != nil {
		decoded.Format = &inference.ToolFormat{Type: tool.Format.Type, Syntax: tool.Format.Syntax, Definition: tool.Format.Definition}
	}
	for _, nested := range tool.Tools {
		decoded.Tools = append(decoded.Tools, decodeWireTool(nested))
	}
	return decoded
}

func decodeControls(r *http.Request) (Controls, error) {
	controls := Controls{}
	for _, value := range []struct {
		header string
		dest   **domain.Tier
	}{
		{"X-Mindctl-Min-Tier", &controls.MinTier},
		{"X-Mindctl-Max-Tier", &controls.MaxTier},
	} {
		text := r.Header.Get(value.header)
		if text == "" {
			continue
		}
		tier, err := domain.ParseTier(text)
		if err != nil {
			return Controls{}, inference.Invalid(strings.ToLower(value.header), "must be T0 through T6")
		}
		*value.dest = &tier
	}
	if controls.MinTier != nil && controls.MaxTier != nil && controls.MinTier.Rank() > controls.MaxTier.Rank() {
		return Controls{}, inference.Invalid("tier", "minimum tier exceeds maximum tier")
	}
	if text := r.Header.Get("X-Mindctl-Allow-Escalation"); text != "" {
		if text != "true" && text != "false" {
			return Controls{}, inference.Invalid("x-mindctl-allow-escalation", "must be true or false")
		}
		allow, _ := strconv.ParseBool(text)
		controls.AllowEscalation = &allow
	}
	return controls, nil
}

func decodeOne(reader io.Reader, into any) error {
	decoder := json.NewDecoder(reader)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(into); err != nil {
		return err
	}
	if err := decoder.Decode(&struct{}{}); err != io.EOF {
		if err == nil {
			return errors.New("multiple JSON values")
		}
		return err
	}
	return nil
}

func decodeStrict(raw json.RawMessage, into any) error {
	return decodeOne(bytes.NewReader(raw), into)
}

func decodeError(err error) error {
	var tooLarge *http.MaxBytesError
	if errors.As(err, &tooLarge) {
		return fmt.Errorf("%w: limit %d", ErrBodyTooLarge, tooLarge.Limit)
	}
	var typeErr *json.UnmarshalTypeError
	if errors.As(err, &typeErr) && typeErr.Field != "" {
		return inference.Invalid(typeErr.Field, "has an invalid JSON type "+typeErr.Value)
	}
	if field, ok := strings.CutPrefix(err.Error(), "json: unknown field "); ok {
		return inference.Invalid(strings.Trim(field, `"`), "is not a supported field")
	}
	return inference.Invalid("body", "must contain one valid JSON object")
}
