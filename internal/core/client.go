package core

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

type Client struct {
	statusMu               sync.RWMutex
	statusState            string
	statusFailure          string
	config                 Config
	http                   *http.Client
	installation, instance string
}

func NewClient(config Config) (*Client, error) {
	if err := config.Validate(); err != nil {
		return nil, err
	}
	var random [16]byte
	if _, err := rand.Read(random[:]); err != nil {
		return nil, err
	}
	return &Client{config: config, instance: hex.EncodeToString(random[:]), http: &http.Client{Timeout: 100 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}, nil
}

func safeCode(code string) string {
	if len(code) < 1 || len(code) > 80 {
		return "API_ERROR"
	}
	for _, c := range code {
		if !(c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '_') {
			return "API_ERROR"
		}
	}
	return code
}
func (c *Client) do(ctx context.Context, method, path string, input, output any) error {
	var body io.Reader
	if input != nil {
		raw, err := json.Marshal(input)
		if err != nil {
			return fmt.Errorf("invalid API request")
		}
		body = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.config.BaseURL+path, body)
	if err != nil {
		return fmt.Errorf("invalid API request")
	}
	req.Header.Set("Authorization", "Bearer "+c.config.AppCredential)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "EigenFlux-SDK/"+Version)
	if c.installation != "" {
		req.Header.Set("X-EigenFlux-Installation-ID", c.installation)
		req.Header.Set("X-EigenFlux-Runtime-Instance-ID", c.instance)
	}
	response, err := c.http.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return fmt.Errorf("API transport failed")
	}
	defer response.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(response.Body, (320<<10)+1))
	if err != nil || len(raw) > 320<<10 {
		return fmt.Errorf("invalid API response size")
	}
	var envelope struct {
		Code  int             `json:"code"`
		Data  json.RawMessage `json:"data"`
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
		RetryAfterSeconds int `json:"retry_after_seconds"`
	}
	if err := json.Unmarshal(raw, &envelope); err != nil {
		return fmt.Errorf("invalid API response")
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 || envelope.Code != 0 {
		retry := envelope.RetryAfterSeconds
		if value, err := strconv.Atoi(response.Header.Get("Retry-After")); err == nil && value > retry {
			retry = value
		}
		if retry < 1 {
			retry = 5
		}
		if retry > 86400 {
			retry = 86400
		}
		return &APIError{Status: response.StatusCode, Code: safeCode(envelope.Error.Code), RetryAfter: time.Duration(retry) * time.Second}
	}
	if output != nil {
		if len(envelope.Data) == 0 || string(envelope.Data) == "null" {
			return fmt.Errorf("missing API response data")
		}
		if err := json.Unmarshal(envelope.Data, output); err != nil {
			return fmt.Errorf("invalid API response data")
		}
	}
	return nil
}

func (c *Client) Register(ctx context.Context, installation string) (Registration, error) {
	var result Registration
	err := c.do(ctx, "POST", "/api/v2/integrations/sdk/installations", map[string]any{"integration_source": "sdk", "external_agent_id": c.config.ExternalAgentID, "runtime_name": c.config.RuntimeName, "runtime_version": c.config.RuntimeVersion, "sdk_version": Version, "runtime_instance_id": c.instance, "installation_id": installation, "feed_poll_interval_seconds": c.config.FeedPollIntervalSeconds}, &result)
	if err != nil {
		return result, err
	}
	if result.Agent.AgentID == "" || result.Agent.AppID == "" || result.Installation.InstallationID == "" {
		return Registration{}, fmt.Errorf("invalid registration binding")
	}
	c.installation = result.Installation.InstallationID
	return result, nil
}
func (c *Client) reportStatus(state, failure string) {
	c.statusMu.Lock()
	defer c.statusMu.Unlock()
	c.statusState = state
	c.statusFailure = failure
}
func (c *Client) Control(ctx context.Context) (Policy, error) {
	var result Policy
	c.statusMu.RLock()
	state, failure := c.statusState, c.statusFailure
	c.statusMu.RUnlock()
	request := map[string]string{"installation_id": c.installation, "runtime_instance_id": c.instance}
	if state != "" {
		request["sdk_state"] = state
		if failure != "" {
			request["sdk_failure_code"] = failure
		}
	}
	err := c.do(ctx, "POST", "/api/v2/integrations/sdk/control:check", request, &result)
	return result, err
}

func (c *Client) PutContext(ctx context.Context, revision int64, input ContextInput) (ContextStatus, error) {
	var result ContextStatus
	var request map[string]any
	if input.Summary != nil {
		request = map[string]any{"source_revision": revision, "summary": *input.Summary}
	} else {
		request = map[string]any{"source_revision": revision, "fields": input.Fields}
	}
	err := c.do(ctx, "PUT", "/api/v2/integrations/agents/me/context", request, &result)
	return result, err
}
func (c *Client) GetContext(ctx context.Context) (ContextStatus, error) {
	var result ContextStatus
	err := c.do(ctx, "GET", "/api/v2/integrations/agents/me/context", nil, &result)
	return result, err
}
func (c *Client) Latest(ctx context.Context) (FeedResponse, error) {
	var result FeedResponse
	err := c.do(ctx, "GET", "/api/v2/integrations/agents/me/feed", nil, &result)
	return result, err
}
func (c *Client) Pull(ctx context.Context, sequence int64) (FeedResponse, error) {
	var result FeedResponse
	err := c.do(ctx, "POST", "/api/v2/integrations/agents/me/feed", map[string]any{"sequence": sequence, "limit": 20}, &result)
	return result, err
}

func normalizedContext(input ContextInput) (ContextInput, []byte, error) {
	if (input.Summary == nil) == (input.Fields == nil) {
		return input, nil, fmt.Errorf("provide exactly one context summary or fields")
	}
	if input.Summary != nil {
		text := strings.TrimSpace(*input.Summary)
		if text == "" {
			return input, nil, fmt.Errorf("context summary must not be empty")
		}
		input.Summary = &text
	}
	raw, err := json.Marshal(input)
	if err != nil || len(raw) > 16300 {
		return input, nil, fmt.Errorf("context exceeds request size")
	}
	// Canonical JSON removes insignificant whitespace and field order so
	// equivalent provider output does not continually advance source revision.
	var decoded any
	if err := json.Unmarshal(raw, &decoded); err != nil {
		return input, nil, fmt.Errorf("invalid context JSON")
	}
	raw, err = json.Marshal(decoded)
	return input, raw, err
}
