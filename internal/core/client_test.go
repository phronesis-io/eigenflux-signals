package core

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestRegistrationAcceptsOpaqueStringPolicyRevision(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		if body["integration_source"] != "sdk" || body["runtime_version"] != "2" {
			t.Error("registration metadata missing", body)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"code":0,"data":{"agent":{"agent_id":"9007199254740993","app_id":"partner"},"installation":{"installation_id":"installation"},"policy":{"policy_revision":"1:2:3","business_enabled":true,"valid_for_seconds":90,"next_control_check_seconds":30}}}`))
	}))
	defer server.Close()
	client, err := NewClient(Config{BaseURL: server.URL, AppCredential: "fixture", ExternalAgentID: "agent", RuntimeName: "reference-agent", RuntimeVersion: "2", StateDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	registered, err := client.Register(context.Background(), "")
	if err != nil || registered.Policy.PolicyRevision != "1:2:3" || registered.Agent.AgentID != "9007199254740993" {
		t.Fatal(registered, err)
	}
}

func TestControlReportsOnlyBoundedDiagnosticMetadata(t *testing.T) {
	requests := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		var body map[string]string
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Fatal(err)
		}
		if len(body) != 4 || body["sdk_state"] != "delivery_unknown" || body["sdk_failure_code"] != "consumer_outcome_unknown" || body["installation_id"] != "install" {
			t.Fatal(body)
		}
		_, _ = w.Write([]byte(`{"code":0,"data":{"policy_revision":"1:2:3","business_enabled":false}}`))
	}))
	defer server.Close()
	client, err := NewClient(Config{BaseURL: server.URL, AppCredential: "fixture", ExternalAgentID: "agent", RuntimeName: "reference-agent", RuntimeVersion: "2", StateDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	client.installation = "install"
	runtime := &Runtime{client: client}
	runtime.status("delivery_unknown", "consumer_outcome_unknown")
	policy, err := client.Control(context.Background())
	if err != nil || requests != 1 || policy.BusinessEnabled {
		t.Fatal(policy, err, requests)
	}
}
