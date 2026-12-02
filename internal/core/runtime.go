package core

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"time"
)

type Runtime struct {
	quiesce  atomic.Bool
	config   Config
	host     Host
	client   *Client
	disk     *Disk
	state    State
	mu       sync.Mutex
	policy   Policy
	expires  time.Time
	lease    context.Context
	revoke   context.CancelFunc
	prepared bool
	nextWork time.Time
}

func New(config Config, host Host) (*Runtime, error) {
	if err := config.Validate(); err != nil {
		return nil, err
	}
	if host == nil {
		return nil, fmt.Errorf("host callbacks required")
	}
	client, err := NewClient(config)
	if err != nil {
		return nil, err
	}
	return &Runtime{config: config, host: host, client: client}, nil
}

// RequestQuiesce stops at a durable business boundary while controls remain live.
func (r *Runtime) RequestQuiesce() { r.quiesce.Store(true) }

func (r *Runtime) save() error { return r.disk.Save(r.state) }
func wait(ctx context.Context, duration time.Duration) error {
	timer := time.NewTimer(duration)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func (r *Runtime) Run(ctx context.Context) error {
	disk, err := OpenDisk(r.config.StateDir)
	if err != nil {
		return err
	}
	r.disk = disk
	defer disk.Close()
	r.state, err = disk.Load()
	if err != nil {
		return err
	}
	if r.state.BaseURL != "" && (r.state.BaseURL != r.config.BaseURL || r.state.ExternalAgentID != r.config.ExternalAgentID) {
		return fmt.Errorf("state_dir belongs to a different server or Agent")
	}
	r.state.BaseURL = r.config.BaseURL
	r.state.ExternalAgentID = r.config.ExternalAgentID
	if err := r.save(); err != nil {
		return err
	}
	var registered Registration
	for {
		if r.quiesce.Load() {
			return nil
		}
		bound, cancel := context.WithTimeout(ctx, 10*time.Second)
		registered, err = r.client.Register(bound, r.state.InstallationID)
		cancel()
		if err == nil {
			break
		}
		if ctx.Err() != nil {
			return nil
		}
		var api *APIError
		if errors.As(err, &api) && api.Status == 401 {
			return fmt.Errorf("application credential rejected")
		}
		r.status("waiting_for_registration", "registration_unavailable")
		if err := wait(ctx, 30*time.Second); err != nil {
			return nil
		}
	}
	if r.state.AgentID != "" && (r.state.AgentID != registered.Agent.AgentID || r.state.AppID != registered.Agent.AppID) {
		return fmt.Errorf("registered identity differs from durable binding")
	}
	r.state.AgentID = registered.Agent.AgentID
	r.state.AppID = registered.Agent.AppID
	r.state.InstallationID = registered.Installation.InstallationID
	if registered.Policy.NextPollAt > r.state.NextPollAt {
		r.state.NextPollAt = registered.Policy.NextPollAt
	}
	if err := r.save(); err != nil {
		return err
	}
	workCtx, stop := context.WithCancel(ctx)
	var workers sync.WaitGroup
	r.updatePolicy(workCtx, registered.Policy)
	r.status("started", "")
	workers.Add(1)
	go func() { defer workers.Done(); r.controls(workCtx) }()
	defer func() {
		stop()
		workers.Wait()
		r.mu.Lock()
		if r.revoke != nil {
			r.revoke()
		}
		r.mu.Unlock()
	}()
	// Recovery must finish before any new context or Feed work. A network
	// failure never causes a fresh sequence to replace an uncertain request.
	synchronized := false
	for ctx.Err() == nil && !r.quiesce.Load() {
		lease, cancel, allowed := r.businessContext(workCtx)
		if !allowed {
			if err := wait(ctx, time.Second); err != nil {
				break
			}
			continue
		}
		if !time.Now().Before(r.nextWork) {
			if !synchronized {
				err = r.synchronize(lease)
				if err == nil {
					synchronized = true
				}
			} else {
				err = r.step(lease)
			}
			if err != nil {
				var diskErr *PersistenceError
				if errors.As(err, &diskErr) {
					cancel()
					return diskErr
				}
				var api *APIError
				if errors.As(err, &api) {
					if api.Status == 401 || api.Status == 403 {
						r.disable()
						r.status("paused", safeCode(api.Code))
					} else {
						r.status("retrying", safeCode(api.Code))
					}
					r.nextWork = time.Now().Add(api.RetryAfter)
				} else {
					r.nextWork = time.Now().Add(5 * time.Second)
					r.status("retrying", "business_unavailable")
				}
			}
		}
		cancel()
		if err := wait(ctx, time.Second); err != nil {
			break
		}
	}
	r.status("stopped", "")
	return nil
}

type PersistenceError struct{}

func (*PersistenceError) Error() string { return "durable state write failed; runtime stopped" }
func (r *Runtime) persist() error {
	if err := r.save(); err != nil {
		return &PersistenceError{}
	}
	return nil
}

func (r *Runtime) synchronize(ctx context.Context) error {
	status, err := r.client.GetContext(ctx)
	var api *APIError
	if err != nil && !(errors.As(err, &api) && api.Status == 404) {
		return err
	}
	if err == nil && status.SourceRevision > r.state.Context.Revision {
		// A direct API driver may have advanced this Agent while offline.
		// Do not reuse a stale source revision for a new provider snapshot.
		r.state.Context.Revision = status.SourceRevision
		r.state.Context.Hash = ""
		r.state.Context.Pending = nil
	}
	response, err := r.client.Latest(ctx)
	if err != nil {
		return err
	}
	return r.recordFeed(response)
}

func (r *Runtime) step(ctx context.Context) error {
	if r.state.Delivery != nil && r.state.Delivery.Phase != "accepted" {
		return r.deliver(ctx)
	}
	if r.state.InFlightSequence > 0 {
		response, err := r.client.Latest(ctx)
		if err != nil {
			return err
		}
		if response.Batch.Sequence >= r.state.InFlightSequence {
			return r.recordFeed(response)
		}
		// Lost request before admission: repeating this same sequence is safe
		// because the server owns the source-call admission transaction.
		return r.pull(ctx, r.state.InFlightSequence)
	}
	if time.Now().UnixMilli() < r.state.NextPollAt {
		return nil
	}
	ready, err := r.ensureContext(ctx)
	if err != nil || !ready {
		return err
	}
	sequence := r.state.LastSequence + 1
	if sequence < 1 {
		return fmt.Errorf("Feed sequence exhausted")
	}
	r.state.InFlightSequence = sequence
	if err := r.persist(); err != nil {
		return err
	}
	return r.pull(ctx, sequence)
}

func (r *Runtime) ensureContext(ctx context.Context) (bool, error) {
	if r.config.ContextProvider && time.Now().UnixMilli() < r.state.Context.RetryAt {
		r.nextWork = time.UnixMilli(r.state.Context.RetryAt)
		return false, nil
	}
	if r.config.ContextProvider && !r.prepared {
		input, err := r.host.ProvideContext(ctx)
		if err != nil {
			return false, fmt.Errorf("context provider unavailable")
		}
		input, raw, err := normalizedContext(input)
		if err != nil {
			return false, err
		}
		sum := sha256.Sum256(raw)
		hash := hex.EncodeToString(sum[:])
		if hash != r.state.Context.Hash {
			r.state.Context.Revision++
			r.state.Context.Hash = hash
			r.state.Context.Pending = &input
			if err := r.persist(); err != nil {
				return false, err
			}
		}
		r.prepared = true
	}
	if r.state.Context.Pending != nil {
		_, err := r.client.PutContext(ctx, r.state.Context.Revision, *r.state.Context.Pending)
		if err != nil {
			var api *APIError
			if errors.As(err, &api) && (api.Status == 400 || api.Status == 409) {
				r.prepared = false
			}
			return false, err
		}
		// Retain the input until the server reports matching readiness, so a
		// lost response or restart can repeat exactly the same context write.
	}
	status, err := r.client.GetContext(ctx)
	if err != nil {
		return false, err
	}
	if status.Status == "failed" {
		r.prepared = false
		r.status("context_failed", "context_processing_failed")
		r.nextWork = time.Now().Add(30 * time.Second)
		if r.config.ContextProvider {
			// A confirmed terminal failure ends this write intent. Persist the retry
			// gate across restarts; the next provider snapshot gets a new revision.
			// Transport failures keep the existing revision and pending input intact.
			if status.SourceRevision > r.state.Context.Revision {
				r.state.Context.Revision = status.SourceRevision
			}
			r.state.Context.Hash = ""
			r.state.Context.Pending = nil
			r.state.Context.RetryAt = r.nextWork.UnixMilli()
			if err := r.persist(); err != nil {
				return false, err
			}
		}
		return false, nil
	}
	if status.Status != "ready" || status.AppliedMatchingVersion < 1 {
		r.nextWork = time.Now().Add(2 * time.Second)
		return false, nil
	}
	if r.state.Context.Pending != nil && status.SourceRevision != r.state.Context.Revision {
		return false, fmt.Errorf("context revision changed outside this runtime")
	}
	r.state.Context.Pending = nil
	r.state.Context.RetryAt = 0
	if status.SourceRevision > r.state.Context.Revision {
		r.state.Context.Revision = status.SourceRevision
	}
	if err := r.persist(); err != nil {
		return false, err
	}
	return true, nil
}

func (r *Runtime) pull(ctx context.Context, sequence int64) error {
	response, err := r.client.Pull(ctx, sequence)
	if err != nil {
		var api *APIError
		if errors.As(err, &api) && api.Status == 429 {
			r.state.InFlightSequence = 0
			r.state.NextPollAt = time.Now().Add(api.RetryAfter).UnixMilli()
			r.prepared = false
			if err := r.persist(); err != nil {
				return err
			}
		}
		return err
	}
	return r.recordFeed(response)
}

func (r *Runtime) recordFeed(response FeedResponse) error {
	batch := response.Batch
	if batch.Status == "none" {
		if r.state.LastSequence != 0 {
			return fmt.Errorf("server Feed sequence regressed")
		}
		return r.persist()
	}
	if batch.Sequence < r.state.LastSequence || batch.Sequence < 1 || batch.BatchID == "" {
		return fmt.Errorf("invalid or regressed server batch")
	}
	if batch.Status == "generating" {
		r.state.InFlightSequence = batch.Sequence
		r.state.NextPollAt = batch.NextPollAt
		r.nextWork = time.Now().Add(2 * time.Second)
		return r.persist()
	}
	if batch.Status != "ready" && batch.Status != "unknown" {
		return fmt.Errorf("invalid server batch state")
	}
	if batch.Status == "ready" {
		if response.Feed.SchemaVersion != "integration.feed.v1" || batch.MatchingVersion < 1 || response.Feed.MatchingVersion != batch.MatchingVersion || batch.ItemCount != len(response.Feed.Items) || len(response.Feed.Items) > 20 {
			return fmt.Errorf("invalid durable Feed payload")
		}
		for _, item := range response.Feed.Items {
			var fields map[string]json.RawMessage
			if json.Unmarshal(item, &fields) != nil || fields == nil {
				return fmt.Errorf("invalid Feed item")
			}
		}
		if r.state.Delivery == nil || r.state.Delivery.Response.Batch.BatchID != batch.BatchID {
			if r.state.Delivery == nil || r.state.Delivery.Phase == "accepted" {
				phase := "pending"
				if len(response.Feed.Items) == 0 {
					phase = "accepted"
				}
				r.state.Delivery = &SavedDelivery{Response: response, Phase: phase}
			}
		}
	} else {
		r.status("generation_unknown", "feed_generation_unknown")
	}
	r.state.LastSequence = batch.Sequence
	if r.state.InFlightSequence <= batch.Sequence {
		r.state.InFlightSequence = 0
	}
	r.state.NextPollAt = batch.NextPollAt
	r.prepared = false
	return r.persist()
}

func (r *Runtime) deliver(ctx context.Context) error {
	saved := r.state.Delivery
	if saved == nil || saved.Phase == "accepted" || time.Now().UnixMilli() < saved.NextAttemptAt {
		return nil
	}
	deadline, _ := ctx.Deadline()
	delivery := Delivery{BatchID: saved.Response.Batch.BatchID, Sequence: saved.Response.Batch.Sequence, AgentID: r.state.AgentID, Feed: saved.Response.Feed, DeadlineAt: deadline.UnixMilli()}
	var outcome Outcome
	var err error
	if saved.Phase == "unknown" {
		outcome, err = r.host.ResolveDelivery(ctx, delivery)
		if err != nil || outcome.Status == "unknown" || outcome.Status == "" {
			r.status("delivery_unknown", "awaiting_consumer_resolution")
			saved.NextAttemptAt = time.Now().Add(30 * time.Second).UnixMilli()
			return r.persist()
		}
		if outcome.Status == "not_accepted" {
			saved.Phase = "pending"
			saved.NextAttemptAt = 0
			return r.persist()
		}
		if outcome.Status != "accepted" {
			return fmt.Errorf("invalid delivery resolution")
		}
	} else {
		if len(delivery.Feed.Items) == 0 {
			return fmt.Errorf("empty batch must not be delivered")
		}
		saved.Phase = "delivering"
		if err := r.persist(); err != nil {
			return err
		}
		outcome, err = r.host.PushToAgent(ctx, delivery)
	}
	if len(outcome.Receipt) > 1024 {
		outcome.Status = "unknown"
	}
	switch {
	case err == nil && outcome.Status == "accepted":
		saved.Phase = "accepted"
		saved.Receipt = outcome.Receipt
		saved.NextAttemptAt = 0
		r.status("delivered", "")
	case err == nil && outcome.Status == "busy":
		saved.Phase = "pending"
		retry := outcome.RetryAfterSeconds
		if retry < 1 {
			retry = 5
		}
		if retry > 3600 {
			retry = 3600
		}
		saved.NextAttemptAt = time.Now().Add(time.Duration(retry) * time.Second).UnixMilli()
		r.status("consumer_busy", "")
	default:
		saved.Phase = "unknown"
		saved.NextAttemptAt = time.Now().Add(30 * time.Second).UnixMilli()
		r.status("delivery_unknown", "consumer_outcome_unknown")
	}
	return r.persist()
}

// Status snapshots contain no payload or credentials and ride the existing
// independent control request. They are observations, never permissions.
func (r *Runtime) status(state, reason string) {
	if r.client != nil {
		r.client.reportStatus(state, reason)
	}
	if r.host != nil {
		r.host.Status(state, reason)
	}
}
