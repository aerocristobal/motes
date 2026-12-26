// SPDX-License-Identifier: MIT
package dream

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"motes/internal/core"
)

// openAIDefaultBaseURL is the production endpoint, used when
// options.base_url is unset. Any OpenAI-compatible server (llama-swap, vLLM,
// Ollama, LM Studio) can be targeted by setting that option. Tests inject an
// httptest.Server URL through the unexported baseURL field on OpenAIInvoker.
const openAIDefaultBaseURL = "https://api.openai.com/v1"

// jsonOnlySystemPrompt is the system instruction shared with ClaudeInvoker.
// Defined once in this package so all backends emit identical instructions —
// the dream pipeline's parser depends on JSON-only output.
const jsonOnlySystemPrompt = "You are a JSON-only API. Respond with a single valid JSON object. No prose, no markdown."

// OpenAIInvoker calls the OpenAI Chat Completions API.
type OpenAIInvoker struct {
	apiKey      string
	model       string
	baseURL     string
	timeout     time.Duration
	httpClient  *http.Client
	retryPolicy *RetryPolicy
	limiter     *RateLimiter

	// structured is options.structured_output: "schema" (default),
	// "json_object" or "off".
	structured      string
	maxTokens       int
	temperature     *float64
	disableThinking bool
	warnTruncated   sync.Once
}

var _ StructuredInvoker = (*OpenAIInvoker)(nil)

// NewOpenAIInvoker constructs an OpenAI-backed invoker for one stage. Returns
// an error if entry.Model is empty, or if entry.Auth is unusable. Auth may be
// omitted when options.base_url points at a server that needs no key.
func NewOpenAIInvoker(entry core.ProviderEntry, rateLimitRPM int) (*OpenAIInvoker, error) {
	baseURL := strings.TrimRight(entry.Options["base_url"], "/")
	var apiKey string
	if entry.Auth != "" || baseURL == "" {
		var err error
		if apiKey, err = resolveAuth(entry.Auth); err != nil {
			return nil, fmt.Errorf("openai auth: %w", err)
		}
		if apiKey == "" {
			return nil, fmt.Errorf("openai auth: resolved value is empty (env var %q is set but empty?)", entry.Auth)
		}
	}
	if entry.Model == "" {
		return nil, fmt.Errorf("openai backend requires provider.model to be set (e.g. gpt-4o)")
	}
	if baseURL == "" {
		baseURL = openAIDefaultBaseURL
	}
	timeout := 5 * time.Minute
	if raw := entry.Options["timeout_seconds"]; raw != "" {
		secs, err := strconv.Atoi(raw)
		if err != nil || secs <= 0 {
			return nil, fmt.Errorf("openai options.timeout_seconds must be a positive integer; got %q", raw)
		}
		timeout = time.Duration(secs) * time.Second
	}
	structured := entry.Options["structured_output"]
	switch structured {
	case "":
		structured = "schema"
	case "schema", "json_object", "off":
	default:
		return nil, fmt.Errorf("openai options.structured_output must be schema, json_object or off; got %q", structured)
	}
	var maxTokens int
	if raw := entry.Options["max_tokens"]; raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n <= 0 {
			return nil, fmt.Errorf("openai options.max_tokens must be a positive integer; got %q", raw)
		}
		maxTokens = n
	}
	var temperature *float64
	if raw := entry.Options["temperature"]; raw != "" {
		t, err := strconv.ParseFloat(raw, 64)
		if err != nil || t < 0 {
			return nil, fmt.Errorf("openai options.temperature must be a number >= 0; got %q", raw)
		}
		temperature = &t
	}
	return &OpenAIInvoker{
		structured:      structured,
		maxTokens:       maxTokens,
		temperature:     temperature,
		disableThinking: entry.Options["disable_thinking"] == "true",
		apiKey:          apiKey,
		model:           entry.Model,
		baseURL:         baseURL,
		timeout:         timeout,
		httpClient: &http.Client{
			Timeout: timeout,
		},
		retryPolicy: DefaultRetryPolicy(),
		limiter:     NewRateLimiter(rateLimitRPM),
	}, nil
}

// Model returns the configured model name.
func (oi *OpenAIInvoker) Model() string { return oi.model }

// Invoke sends the prompt to the Chat Completions endpoint. The tier
// parameter is accepted for interface compatibility and ignored — each
// invoker holds a single model.
func (oi *OpenAIInvoker) Invoke(prompt string, tier string) (InvokeResult, error) {
	if err := oi.limiter.Wait(context.Background()); err != nil {
		return InvokeResult{}, fmt.Errorf("rate limiter: %w", err)
	}
	return Do(oi.retryPolicy, func() (InvokeResult, error) {
		return oi.invoke(oi.request(jsonOnlySystemPrompt, prompt))
	})
}

// InvokeStructured constrains the answer to req.Schema. When the server rejects
// the constraint, or the constrained answer runs out of tokens (some grammar
// decoders stall on a schema), it asks once more without it.
func (oi *OpenAIInvoker) InvokeStructured(req StructuredRequest) (InvokeResult, error) {
	if err := oi.limiter.Wait(context.Background()); err != nil {
		return InvokeResult{}, fmt.Errorf("rate limiter: %w", err)
	}
	plain := req.Prompt + "\n\nAnswer with one JSON object matching this schema:\n" + string(req.Schema)
	body := oi.request(req.System, plain)
	switch oi.structured {
	case "schema":
		body.ResponseFormat = &openAIResponseFormat{
			Type:       "json_schema",
			JSONSchema: &openAIJSONSchema{Name: "answer", Strict: true, Schema: req.Schema},
		}
	case "json_object":
		body.ResponseFormat = &openAIResponseFormat{Type: "json_object"}
	}
	if req.MaxTokens > 0 && oi.maxTokens == 0 {
		body.MaxTokens = req.MaxTokens
	}
	res, err := Do(oi.retryPolicy, func() (InvokeResult, error) { return oi.invoke(body) })
	if body.ResponseFormat == nil || !rejectedOrTruncated(res, err) {
		return res, err
	}
	body.ResponseFormat = nil
	res, err = Do(oi.retryPolicy, func() (InvokeResult, error) { return oi.invoke(body) })
	res.Fallback = true
	return res, err
}

func rejectedOrTruncated(res InvokeResult, err error) bool {
	var he *HTTPStatusError
	if errors.As(err, &he) {
		return he.Status == http.StatusBadRequest || he.Status == http.StatusUnprocessableEntity
	}
	return err == nil && res.FinishReason == "length"
}

func (oi *OpenAIInvoker) request(system, prompt string) openAIChatRequest {
	body := openAIChatRequest{
		Model: oi.model,
		Messages: []openAIChatMessage{
			{Role: "system", Content: system},
			{Role: "user", Content: prompt},
		},
		MaxTokens:   oi.maxTokens,
		Temperature: oi.temperature,
	}
	if oi.disableThinking {
		body.ChatTemplateKwargs = map[string]any{"enable_thinking": false}
	}
	return body
}

type openAIChatMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type openAIChatRequest struct {
	Model              string                `json:"model"`
	Messages           []openAIChatMessage   `json:"messages"`
	ResponseFormat     *openAIResponseFormat `json:"response_format,omitempty"`
	MaxTokens          int                   `json:"max_tokens,omitempty"`
	Temperature        *float64              `json:"temperature,omitempty"`
	ChatTemplateKwargs map[string]any        `json:"chat_template_kwargs,omitempty"`
}

type openAIResponseFormat struct {
	Type       string            `json:"type"`
	JSONSchema *openAIJSONSchema `json:"json_schema,omitempty"`
}

type openAIJSONSchema struct {
	Name   string          `json:"name"`
	Strict bool            `json:"strict"`
	Schema json.RawMessage `json:"schema"`
}

type openAIChatChoice struct {
	Message      openAIChatMessage `json:"message"`
	FinishReason string            `json:"finish_reason"`
}

type openAIChatUsage struct {
	PromptTokens     int `json:"prompt_tokens"`
	CompletionTokens int `json:"completion_tokens"`
}

type openAIChatResponse struct {
	Model   string             `json:"model"`
	Choices []openAIChatChoice `json:"choices"`
	Usage   openAIChatUsage    `json:"usage"`
}

type openAIErrorBody struct {
	Error struct {
		Message string `json:"message"`
		Type    string `json:"type"`
		Code    string `json:"code"`
	} `json:"error"`
}

func (oi *OpenAIInvoker) invoke(request openAIChatRequest) (InvokeResult, error) {
	ctx, cancel := context.WithTimeout(context.Background(), oi.timeout)
	defer cancel()

	body, err := json.Marshal(request)
	if err != nil {
		return InvokeResult{}, fmt.Errorf("marshal request: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, oi.baseURL+"/chat/completions", bytes.NewReader(body))
	if err != nil {
		return InvokeResult{}, fmt.Errorf("build request: %w", err)
	}
	if oi.apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+oi.apiKey)
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := oi.httpClient.Do(req)
	if err != nil {
		if ctx.Err() == context.DeadlineExceeded {
			return InvokeResult{}, fmt.Errorf("openai request timed out after %v", oi.timeout)
		}
		return InvokeResult{}, fmt.Errorf("openai request failed: %w", err)
	}
	defer resp.Body.Close()

	respBody, readErr := io.ReadAll(resp.Body)
	if readErr != nil {
		return InvokeResult{}, fmt.Errorf("read response: %w", readErr)
	}

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		var apiErr openAIErrorBody
		_ = json.Unmarshal(respBody, &apiErr)
		detail := apiErr.Error.Message
		if detail == "" {
			detail = string(respBody)
		}
		return InvokeResult{}, &HTTPStatusError{Provider: "openai", Status: resp.StatusCode, Detail: detail}
	}

	var parsed openAIChatResponse
	if err := json.Unmarshal(respBody, &parsed); err != nil {
		return InvokeResult{}, fmt.Errorf("decode response: %w", err)
	}
	if len(parsed.Choices) == 0 {
		return InvokeResult{}, fmt.Errorf("openai returned no choices")
	}

	model := parsed.Model
	if model == "" {
		model = oi.model
	}
	// A server that silently cuts the prompt to fit its context (Ollama does)
	// reports far fewer prompt tokens than were sent.
	var sent int
	for _, m := range request.Messages {
		sent += EstimateTokens(m.Content)
	}
	if got := parsed.Usage.PromptTokens; got > 0 && sent > 1000 && got < sent/2 {
		oi.warnTruncated.Do(func() {
			fmt.Fprintf(os.Stderr, "  warning: %s read %d prompt tokens of about %d sent; raise the server's context size\n", oi.model, got, sent)
		})
	}
	return InvokeResult{
		FinishReason: parsed.Choices[0].FinishReason,
		Response:     parsed.Choices[0].Message.Content,
		InputTokens:  parsed.Usage.PromptTokens,
		OutputTokens: parsed.Usage.CompletionTokens,
		Model:        model,
	}, nil
}
