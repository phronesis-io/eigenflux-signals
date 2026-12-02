package core

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type hostFake struct {
	push    func(context.Context, Delivery) (Outcome, error)
	resolve func(context.Context, Delivery) (Outcome, error)
	status  func(string, string)
	context func(context.Context) (ContextInput, error)
}

func (h *hostFake) ProvideContext(ctx context.Context) (ContextInput, error) {
	if h.context != nil {
		return h.context(ctx)
	}
	summary := "private context"
	return ContextInput{Summary: &summary}, nil
}
func (h *hostFake) PushToAgent(ctx context.Context, d Delivery) (Outcome, error) {
	if h.push != nil {
		return h.push(ctx, d)
	}
	return Outcome{Status: "accepted"}, nil
}
func (h *hostFake) ResolveDelivery(ctx context.Context, d Delivery) (Outcome, error) {
	if h.resolve != nil {
		return h.resolve(ctx, d)
	}
	return Outcome{Status: "unknown"}, nil
}
func (h *hostFake) Status(state, reason string) {
	if h.status != nil {
		h.status(state, reason)
	}
}

func readyFeed(sequence int64) FeedResponse {
	return FeedResponse{Batch: Batch{Sequence: sequence, BatchID: fmt.Sprintf("batch-%d", sequence), Status: "ready", MatchingVersion: 1, ItemCount: 1, NextPollAt: time.Now().Add(time.Hour).UnixMilli()}, Feed: Feed{SchemaVersion: "integration.feed.v1", MatchingVersion: 1, Items: []json.RawMessage{json.RawMessage(`{"item_id":"9007199254740993"}`)}}}
}

func TestDiskCrashRecoveryAndExclusiveOwnership(t *testing.T) {
	dir := t.TempDir()
	disk, err := OpenDisk(dir)
	if err != nil {
		t.Fatal(err)
	}
	if second, err := OpenDisk(dir); err == nil {
		second.Close()
		t.Fatal("parallel runtime acquired state")
	}
	state := State{Schema: 1, BaseURL: "https://example.test", ExternalAgentID: "agent", LastSequence: 1, Delivery: &SavedDelivery{Response: readyFeed(1), Phase: "delivering"}}
	if err := disk.Save(state); err != nil {
		t.Fatal(err)
	}
	disk.Close()
	restarted, err := OpenDisk(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer restarted.Close()
	loaded, err := restarted.Load()
	if err != nil || loaded.Delivery.Phase != "unknown" || loaded.Delivery.Response.Batch.BatchID != "batch-1" {
		t.Fatal(loaded, err)
	}
	info, err := os.Stat(filepath.Join(dir, "state.json"))
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm()&0077 != 0 {
		t.Fatal("private Feed state is world readable", info.Mode())
	}
	if err := os.WriteFile(filepath.Join(dir, "state.json"), []byte(`{"schema":1`), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := restarted.Load(); err == nil {
		t.Fatal("corrupt state was discarded")
	}
}

func TestUnknownDeliveryNeedsAuthoritativeResolution(t *testing.T) {
	disk, err := OpenDisk(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer disk.Close()
	pushes := 0
	resolution := "unknown"
	r := &Runtime{disk: disk, host: &hostFake{push: func(context.Context, Delivery) (Outcome, error) {
		pushes++
		return Outcome{Status: "accepted", Receipt: "receipt"}, nil
	}, resolve: func(context.Context, Delivery) (Outcome, error) { return Outcome{Status: resolution}, nil }}, state: State{Schema: 1, AgentID: "1", LastSequence: 1, Delivery: &SavedDelivery{Response: readyFeed(1), Phase: "unknown"}}}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	if err := r.deliver(ctx); err != nil || pushes != 0 {
		t.Fatal(err, pushes)
	}
	r.state.Delivery.NextAttemptAt = 0
	resolution = "not_accepted"
	if err := r.deliver(ctx); err != nil || pushes != 0 || r.state.Delivery.Phase != "pending" {
		t.Fatal(err, pushes)
	}
	if err := r.deliver(ctx); err != nil || pushes != 1 || r.state.Delivery.Phase != "accepted" {
		t.Fatal(err, pushes)
	}
	if err := r.deliver(ctx); err != nil || pushes != 1 {
		t.Fatal("accepted batch redelivered", err, pushes)
	}
}

func TestBusyAndEmptyBatchesDoNotDuplicateOrWake(t *testing.T) {
	disk, err := OpenDisk(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer disk.Close()
	calls := 0
	r := &Runtime{disk: disk, state: State{Schema: 1}, host: &hostFake{push: func(context.Context, Delivery) (Outcome, error) {
		calls++
		if calls == 1 {
			return Outcome{Status: "busy"}, nil
		}
		return Outcome{Status: "accepted"}, nil
	}}}
	empty := readyFeed(1)
	empty.Batch.ItemCount = 0
	empty.Feed.Items = []json.RawMessage{}
	if err := r.recordFeed(empty); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	if err := r.deliver(ctx); err != nil || calls != 0 {
		t.Fatal("empty batch woke host", err, calls)
	}
	if err := r.recordFeed(readyFeed(2)); err != nil {
		t.Fatal(err)
	}
	if err := r.deliver(ctx); err != nil || calls != 1 || r.state.Delivery.Phase != "pending" {
		t.Fatal(err, calls)
	}
	if err := r.deliver(ctx); err != nil || calls != 1 {
		t.Fatal("busy callback retried without delay", err, calls)
	}
	r.state.Delivery.NextAttemptAt = 0
	if err := r.deliver(ctx); err != nil || calls != 2 || r.state.Delivery.Phase != "accepted" {
		t.Fatal(err, calls)
	}
}

func TestPermitExpiresWithoutControlSuccess(t *testing.T) {
	r := &Runtime{}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	r.updatePolicy(ctx, Policy{BusinessEnabled: true, ValidForSeconds: 1})
	lease, done, allowed := r.businessContext(ctx)
	defer done()
	if !allowed {
		t.Fatal("fresh permit rejected")
	}
	select {
	case <-lease.Done():
	case <-time.After(2 * time.Second):
		t.Fatal("permit extended without server")
	}
	if _, done, allowed := r.businessContext(ctx); allowed {
		done()
		t.Fatal("expired permit reused")
	}
	r.updatePolicy(ctx, Policy{BusinessEnabled: true, ValidForSeconds: 900})
	_, done, allowed = r.businessContext(ctx)
	done()
	if !allowed || time.Until(r.expires) > 90*time.Second {
		t.Fatal("server permit was not bounded")
	}
}

func TestControlCancelsBlockedPushAndRestartDoesNotResend(t *testing.T) {
	var disabled atomic.Bool
	var calls atomic.Int64
	var sourceCalls atomic.Int64
	var mutex sync.Mutex
	response := FeedResponse{Batch: Batch{Status: "none"}}
	policy := func() Policy {
		return Policy{BusinessEnabled: !disabled.Load(), Reason: "TEST_DISABLED", ValidForSeconds: 90, NextControlCheckSeconds: 1, EffectiveInterval: 3600}
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		var data any
		switch req.URL.Path {
		case "/api/v2/integrations/sdk/installations":
			data = map[string]any{"agent": map[string]any{"agent_id": "1", "app_id": "partner"}, "installation": map[string]any{"installation_id": "install"}, "policy": policy()}
		case "/api/v2/integrations/sdk/control:check":
			data = policy()
		case "/api/v2/integrations/agents/me/context":
			data = ContextStatus{SourceRevision: 1, Status: "ready", AppliedMatchingVersion: 1}
		case "/api/v2/integrations/agents/me/feed":
			mutex.Lock()
			if req.Method == "POST" {
				sourceCalls.Add(1)
				response = readyFeed(1)
			}
			data = response
			mutex.Unlock()
		default:
			t.Errorf("unexpected path %s", req.URL.Path)
			w.WriteHeader(404)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": data})
	}))
	defer server.Close()
	config := Config{BaseURL: server.URL, AppCredential: "private-test-credential", ExternalAgentID: "agent", RuntimeName: "reference-agent", RuntimeVersion: "2", StateDir: t.TempDir()}
	pushing := make(chan struct{}, 1)
	unknown := make(chan struct{}, 1)
	host := &hostFake{push: func(ctx context.Context, d Delivery) (Outcome, error) {
		calls.Add(1)
		pushing <- struct{}{}
		<-ctx.Done()
		return Outcome{}, ctx.Err()
	}, status: func(state, reason string) {
		if state == "delivery_unknown" {
			unknown <- struct{}{}
		}
	}}
	r, err := New(config, host)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	finished := make(chan error, 1)
	go func() { finished <- r.Run(ctx) }()
	select {
	case <-pushing:
	case <-time.After(8 * time.Second):
		cancel()
		t.Fatal("delivery never started")
	}
	disabled.Store(true)
	select {
	case <-unknown:
	case <-time.After(3 * time.Second):
		cancel()
		t.Fatal("control waited for blocked callback")
	}
	cancel()
	if err := <-finished; err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 1 || sourceCalls.Load() != 1 {
		t.Fatal(calls.Load(), sourceCalls.Load())
	}
	// Advance the durable resolver retry gate without waiting 30 wall seconds.
	disk, err := OpenDisk(config.StateDir)
	if err != nil {
		t.Fatal(err)
	}
	state, err := disk.Load()
	if err != nil {
		t.Fatal(err)
	}
	if state.Delivery.Phase != "unknown" {
		t.Fatal(state.Delivery.Phase)
	}
	state.Delivery.NextAttemptAt = 0
	if err := disk.Save(state); err != nil {
		t.Fatal(err)
	}
	disk.Close()
	disabled.Store(false)
	resolved := make(chan struct{}, 1)
	host.resolve = func(context.Context, Delivery) (Outcome, error) {
		resolved <- struct{}{}
		return Outcome{Status: "unknown"}, nil
	}
	restart, err := New(config, host)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel = context.WithCancel(context.Background())
	go func() { finished <- restart.Run(ctx) }()
	select {
	case <-resolved:
	case <-time.After(5 * time.Second):
		cancel()
		t.Fatal("unknown delivery was not recovered")
	}
	cancel()
	if err := <-finished; err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 1 || sourceCalls.Load() != 1 {
		t.Fatal("restart blindly repeated side effect", calls.Load(), sourceCalls.Load())
	}
	raw, err := os.ReadFile(filepath.Join(config.StateDir, "state.json"))
	if err != nil || strings.Contains(string(raw), config.AppCredential) {
		t.Fatal("credential persisted", err)
	}
}

func TestFailedContextRetriesNewRevisionDurably(t *testing.T) {
	var revisions []int64
	failed := true
	loseResponse := false
	status := ContextStatus{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.Method == "PUT" {
			var input struct {
				Revision int64 `json:"source_revision"`
			}
			if err := json.NewDecoder(req.Body).Decode(&input); err != nil {
				t.Error(err)
				return
			}
			revisions = append(revisions, input.Revision)
			// Model server semantics: equal revisions preserve the terminal result.
			if input.Revision > status.SourceRevision {
				status = ContextStatus{SourceRevision: input.Revision, Status: "ready", AppliedMatchingVersion: input.Revision}
				if failed {
					status.Status = "failed"
					status.AppliedMatchingVersion = 0
				}
			}
			if loseResponse {
				loseResponse = false
				w.WriteHeader(503)
				return
			}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": status})
	}))
	defer server.Close()
	config := Config{BaseURL: server.URL, AppCredential: "test", ExternalAgentID: "agent", RuntimeName: "reference-agent", RuntimeVersion: "2", StateDir: t.TempDir(), ContextProvider: true}
	r, err := New(config, &hostFake{})
	if err != nil {
		t.Fatal(err)
	}
	disk, err := OpenDisk(config.StateDir)
	if err != nil {
		t.Fatal(err)
	}
	defer disk.Close()
	r.disk = disk
	r.state = State{Schema: 1}
	ctx := context.Background()
	if ready, err := r.ensureContext(ctx); err != nil || ready {
		t.Fatal(ready, err)
	}
	if r.state.Context.RetryAt <= time.Now().UnixMilli() || r.state.Context.Pending != nil {
		t.Fatal("failure did not persist retry intent", r.state.Context)
	}
	// Recreate the runtime from disk: restart must not bypass backoff.
	loaded, err := disk.Load()
	if err != nil {
		t.Fatal(err)
	}
	restart, err := New(config, &hostFake{})
	if err != nil {
		t.Fatal(err)
	}
	restart.disk = disk
	restart.state = loaded
	if ready, err := restart.ensureContext(ctx); err != nil || ready || len(revisions) != 1 {
		t.Fatal("restart bypassed backoff", ready, err, revisions)
	}
	restart.state.Context.RetryAt = time.Now().Add(-time.Second).UnixMilli()
	failed = false
	loseResponse = true
	// Admission succeeds but its response is lost; retry must retain revision 2.
	if _, err := restart.ensureContext(ctx); err == nil {
		t.Fatal("expected lost response")
	}
	loaded, err = disk.Load()
	if err != nil {
		t.Fatal(err)
	}
	if loaded.Context.Revision != 2 || loaded.Context.Pending == nil {
		t.Fatal("retry intent not durable", loaded.Context)
	}
	restart2, err := New(config, &hostFake{})
	if err != nil {
		t.Fatal(err)
	}
	restart2.disk = disk
	restart2.state = loaded
	ready, err := restart2.ensureContext(ctx)
	if err != nil || !ready || fmt.Sprint(revisions) != "[1 2 2]" {
		t.Fatal("failed context did not recover idempotently", ready, err, revisions)
	}
	if restart2.state.Context.RetryAt != 0 || restart2.state.Context.Pending != nil {
		t.Fatal("ready context retained retry state")
	}
}

func TestQuiescePersistsConsumerOutcomeBeforeExit(t *testing.T) {
	var controls atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		var data any
		switch req.URL.Path {
		case "/api/v2/integrations/sdk/installations":
			data = map[string]any{"agent": map[string]any{"agent_id": "1", "app_id": "partner"}, "installation": map[string]any{"installation_id": "install"}, "policy": Policy{BusinessEnabled: true, ValidForSeconds: 90, NextControlCheckSeconds: 1}}
		case "/api/v2/integrations/sdk/control:check":
			controls.Add(1)
			data = Policy{BusinessEnabled: true, ValidForSeconds: 90, NextControlCheckSeconds: 1}
		case "/api/v2/integrations/agents/me/context":
			data = ContextStatus{SourceRevision: 1, Status: "ready", AppliedMatchingVersion: 1}
		case "/api/v2/integrations/agents/me/feed":
			if req.Method == "POST" {
				data = readyFeed(1)
			} else {
				data = FeedResponse{Batch: Batch{Status: "none"}}
			}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": data})
	}))
	defer server.Close()
	config := Config{BaseURL: server.URL, AppCredential: "test", ExternalAgentID: "agent", RuntimeName: "reference-agent", RuntimeVersion: "2", StateDir: t.TempDir()}
	var r *Runtime
	host := &hostFake{push: func(ctx context.Context, d Delivery) (Outcome, error) {
		r.RequestQuiesce()
		select {
		case <-ctx.Done():
			t.Error("quiesce cancelled an active consumer")
		case <-time.After(1100 * time.Millisecond):
		}
		return Outcome{Status: "accepted", Receipt: "durable"}, nil
	}}
	var err error
	r, err = New(config, host)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	if err := r.Run(ctx); err != nil {
		t.Fatal(err)
	}
	disk, err := OpenDisk(config.StateDir)
	if err != nil {
		t.Fatal(err)
	}
	defer disk.Close()
	state, err := disk.Load()
	if err != nil || state.Delivery == nil || state.Delivery.Phase != "accepted" || controls.Load() < 2 {
		t.Fatal("quiesce lost durable outcome or controls", state, err, controls.Load())
	}
}
