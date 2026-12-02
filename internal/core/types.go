package core

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
	"time"
)

var Version = "0.1.0-dev"

type Config struct {
	BaseURL                 string `json:"base_url"`
	AppCredential           string `json:"app_credential"`
	ExternalAgentID         string `json:"external_agent_id"`
	RuntimeName             string `json:"runtime_name"`
	RuntimeVersion          string `json:"runtime_version"`
	StateDir                string `json:"state_dir"`
	FeedPollIntervalSeconds int    `json:"feed_poll_interval_seconds,omitempty"`
	ContextProvider         bool   `json:"context_provider,omitempty"`
}

func (c *Config) Validate() error {
	u, err := url.Parse(c.BaseURL)
	if err != nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return fmt.Errorf("invalid base_url")
	}
	if u.Scheme != "https" && (u.Scheme != "http" || (u.Hostname() != "127.0.0.1" && u.Hostname() != "localhost" && u.Hostname() != "::1")) {
		return fmt.Errorf("HTTPS required outside loopback")
	}
	if c.AppCredential == "" || len(c.AppCredential) > 256 || c.ExternalAgentID == "" || c.RuntimeName == "" || c.RuntimeVersion == "" || c.StateDir == "" {
		return fmt.Errorf("application credential, Agent identity, runtime metadata and state_dir required")
	}
	if c.FeedPollIntervalSeconds == 0 {
		c.FeedPollIntervalSeconds = 3600
	}
	if c.FeedPollIntervalSeconds < 10 || c.FeedPollIntervalSeconds > 86400 {
		return fmt.Errorf("feed_poll_interval_seconds must be 10..86400")
	}
	c.BaseURL = strings.TrimRight(c.BaseURL, "/")
	return nil
}

type Policy struct {
	BusinessEnabled         bool   `json:"business_enabled"`
	Reason                  string `json:"reason"`
	PolicyRevision          string `json:"policy_revision"`
	EffectiveInterval       int    `json:"effective_feed_poll_interval_seconds"`
	NextPollAt              int64  `json:"next_poll_at"`
	NextControlCheckSeconds int    `json:"next_control_check_seconds"`
	ValidForSeconds         int    `json:"valid_for_seconds"`
}
type Registration struct {
	Agent struct {
		AgentID string `json:"agent_id"`
		AppID   string `json:"app_id"`
	} `json:"agent"`
	Installation struct {
		InstallationID string `json:"installation_id"`
	} `json:"installation"`
	Policy Policy `json:"policy"`
}
type ContextInput struct {
	Summary *string                    `json:"summary,omitempty"`
	Fields  map[string]json.RawMessage `json:"fields,omitempty"`
}
type ContextStatus struct {
	SourceRevision         int64  `json:"source_revision"`
	Status                 string `json:"status"`
	AppliedMatchingVersion int64  `json:"applied_matching_version"`
}
type Batch struct {
	Sequence        int64  `json:"sequence"`
	BatchID         string `json:"batch_id"`
	Status          string `json:"status"`
	MatchingVersion int64  `json:"matching_version"`
	ItemCount       int    `json:"item_count"`
	NextPollAt      int64  `json:"next_poll_at"`
	FailureCode     string `json:"failure_code"`
}
type Feed struct {
	SchemaVersion   string            `json:"schema_version"`
	ImpressionID    string            `json:"impression_id"`
	MatchingVersion int64             `json:"matching_version"`
	Items           []json.RawMessage `json:"items"`
}
type FeedResponse struct {
	Batch Batch `json:"batch"`
	Feed  Feed  `json:"feed"`
}
type Delivery struct {
	BatchID    string `json:"batch_id"`
	Sequence   int64  `json:"sequence"`
	AgentID    string `json:"agent_id"`
	Feed       Feed   `json:"feed"`
	DeadlineAt int64  `json:"deadline_at"`
}
type Outcome struct {
	Status            string `json:"status"` // accepted, busy, unknown; resolver may return not_accepted.
	Receipt           string `json:"receipt,omitempty"`
	RetryAfterSeconds int    `json:"retry_after_seconds,omitempty"`
}
type Host interface {
	ProvideContext(context.Context) (ContextInput, error)
	PushToAgent(context.Context, Delivery) (Outcome, error)
	ResolveDelivery(context.Context, Delivery) (Outcome, error)
	Status(string, string)
}
type APIError struct {
	Status     int
	Code       string
	RetryAfter time.Duration
}

func (e *APIError) Error() string { return fmt.Sprintf("%s (%d)", e.Code, e.Status) }
