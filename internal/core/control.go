package core

import (
	"context"
	"errors"
	"time"
)

func (r *Runtime) disable() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.policy.BusinessEnabled = false
	if r.revoke != nil {
		r.revoke()
	}
	r.expires = time.Time{}
}
func (r *Runtime) updatePolicy(ctx context.Context, policy Policy) {
	r.mu.Lock()
	defer r.mu.Unlock()
	wasEnabled := r.policy.BusinessEnabled
	if !policy.BusinessEnabled || policy.ValidForSeconds < 1 {
		if r.revoke != nil {
			r.revoke()
		}
		r.policy = policy
		r.policy.BusinessEnabled = false
		r.expires = time.Time{}
		return
	}
	if !wasEnabled || r.lease == nil {
		r.lease, r.revoke = context.WithCancel(ctx)
	}
	valid := policy.ValidForSeconds
	if valid > 90 {
		valid = 90
	}
	r.policy = policy
	r.expires = time.Now().Add(time.Duration(valid) * time.Second)
}

func (r *Runtime) businessContext(ctx context.Context) (context.Context, context.CancelFunc, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.policy.BusinessEnabled || !time.Now().Before(r.expires) {
		return nil, func() {}, false
	}
	bound, cancel := context.WithDeadline(r.lease, r.expires)
	return bound, cancel, true
}

// Control has an independent goroutine. A blocked provider, source request or
// host delivery cannot postpone the next control check or extend a permit.
func (r *Runtime) controls(ctx context.Context) {
	for ctx.Err() == nil {
		bound, cancel := context.WithTimeout(ctx, 5*time.Second)
		policy, err := r.client.Control(bound)
		cancel()
		delay := 30 * time.Second
		if err == nil {
			r.updatePolicy(ctx, policy)
			if policy.NextControlCheckSeconds > 0 && policy.NextControlCheckSeconds < 30 {
				delay = time.Duration(policy.NextControlCheckSeconds) * time.Second
			}
			if !policy.BusinessEnabled {
				r.status("paused", safeCode(policy.Reason))
			}
		} else {
			var api *APIError
			if errors.As(err, &api) && (api.Status == 401 || api.Status == 403) {
				r.disable()
			}
			// Transient failures preserve only the remainder of the last
			// permit. No stale permit is reloaded after restarting the process.
			r.status("control_unavailable", "control_check_failed")
		}
		if err := wait(ctx, delay); err != nil {
			return
		}
	}
}
