// Package litellm is a small client for the LiteLLM gateway's
// OpenAI-compatible chat/completions endpoint, used by grey-seal's
// TaskService. It sends one non-streaming request per call with the output
// schema as structured output (response_format json_schema), which LiteLLM
// passes to Ollama as its format schema. LiteLLM does no retries for these
// calls; the task service and its callers own retries.
package litellm

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/holmes89/grey-seal/lib/greyseal/task"
)

var _ task.Completer = (*Client)(nil)

// Client calls one LiteLLM gateway.
type Client struct {
	endpoint string
	apiKey   string
	http     *http.Client
}

// NewClient returns a client for the gateway at baseURL (for example
// http://litellm:4000, with or without a trailing /v1). apiKey is sent as a
// bearer token when set. Per-call timeouts come from the caller's context.
func NewClient(baseURL, apiKey string, httpClient *http.Client) *Client {
	base := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	base = strings.TrimSuffix(base, "/v1")
	if httpClient == nil {
		httpClient = &http.Client{}
	}
	return &Client{endpoint: base + "/v1/chat/completions", apiKey: apiKey, http: httpClient}
}

type chatRequest struct {
	Model          string            `json:"model"`
	Messages       []chatMessage     `json:"messages"`
	ResponseFormat responseFormat    `json:"response_format"`
	MaxTokens      int               `json:"max_tokens,omitempty"`
	Temperature    *float64          `json:"temperature,omitempty"`
	Stream         bool              `json:"stream"`
	Metadata       map[string]string `json:"metadata,omitempty"`
}

type chatMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type responseFormat struct {
	Type       string     `json:"type"`
	JSONSchema jsonSchema `json:"json_schema"`
}

type jsonSchema struct {
	Name   string          `json:"name"`
	Schema json.RawMessage `json:"schema"`
}

type chatResponse struct {
	Model   string `json:"model"`
	Choices []struct {
		Message struct {
			Content string `json:"content"`
		} `json:"message"`
		FinishReason string `json:"finish_reason"`
	} `json:"choices"`
	Usage struct {
		PromptTokens     int `json:"prompt_tokens"`
		CompletionTokens int `json:"completion_tokens"`
	} `json:"usage"`
}

type errorResponse struct {
	Error struct {
		Message string `json:"message"`
	} `json:"error"`
}

// Complete sends one chat completion and returns the first choice.
func (c *Client) Complete(ctx context.Context, req task.Completion) (*task.CompletionResult, error) {
	if len(req.Schema) == 0 || !json.Valid(req.Schema) {
		return nil, errors.New("litellm: a valid JSON schema is required")
	}
	body := chatRequest{
		Model:          req.Model,
		ResponseFormat: responseFormat{Type: "json_schema", JSONSchema: jsonSchema{Name: req.SchemaName, Schema: req.Schema}},
		MaxTokens:      req.MaxTokens,
		Temperature:    req.Temperature,
		Metadata:       req.Metadata,
	}
	for _, m := range req.Messages {
		body.Messages = append(body.Messages, chatMessage{Role: m.Role, Content: m.Content})
	}
	payload, err := json.Marshal(body)
	if err != nil {
		return nil, fmt.Errorf("litellm: encode request: %w", err)
	}

	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, c.endpoint, bytes.NewReader(payload))
	if err != nil {
		return nil, fmt.Errorf("litellm: build request: %w", err)
	}
	httpReq.Header.Set("Content-Type", "application/json")
	if c.apiKey != "" {
		httpReq.Header.Set("Authorization", "Bearer "+c.apiKey)
	}

	resp, err := c.http.Do(httpReq)
	if err != nil {
		return nil, fmt.Errorf("litellm: %s: %w", req.Model, err)
	}
	defer resp.Body.Close() //nolint:errcheck
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return nil, fmt.Errorf("litellm: read response: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		msg := strings.TrimSpace(string(raw))
		var e errorResponse
		if json.Unmarshal(raw, &e) == nil && e.Error.Message != "" {
			msg = e.Error.Message
		}
		if len(msg) > 500 {
			msg = msg[:500] + "..."
		}
		return nil, fmt.Errorf("litellm: %s: HTTP %d: %s", req.Model, resp.StatusCode, msg)
	}

	var out chatResponse
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, fmt.Errorf("litellm: decode response: %w", err)
	}
	if len(out.Choices) == 0 {
		return nil, fmt.Errorf("litellm: %s: response has no choices", req.Model)
	}
	content := out.Choices[0].Message.Content
	if strings.TrimSpace(content) == "" {
		return nil, fmt.Errorf("litellm: %s: empty reply (finish_reason %q)", req.Model, out.Choices[0].FinishReason)
	}
	return &task.CompletionResult{
		Content:          content,
		Model:            out.Model,
		PromptTokens:     out.Usage.PromptTokens,
		CompletionTokens: out.Usage.CompletionTokens,
	}, nil
}
