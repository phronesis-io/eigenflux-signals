package core

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/gofrs/flock"
	"github.com/phronesis-io/eigenflux-sdk/internal/platformfs"
)

type SavedContext struct {
	Revision int64         `json:"revision"`
	RetryAt  int64         `json:"retry_at,omitempty"`
	Hash     string        `json:"hash"`
	Pending  *ContextInput `json:"pending,omitempty"`
}
type SavedDelivery struct {
	Response      FeedResponse `json:"response"`
	Phase         string       `json:"phase"` // pending, delivering, unknown, accepted
	Receipt       string       `json:"receipt,omitempty"`
	NextAttemptAt int64        `json:"next_attempt_at,omitempty"`
}
type State struct {
	Schema           int            `json:"schema"`
	BaseURL          string         `json:"base_url"`
	ExternalAgentID  string         `json:"external_agent_id"`
	AppID            string         `json:"app_id,omitempty"`
	AgentID          string         `json:"agent_id,omitempty"`
	InstallationID   string         `json:"installation_id,omitempty"`
	Context          SavedContext   `json:"context"`
	LastSequence     int64          `json:"last_sequence"`
	InFlightSequence int64          `json:"in_flight_sequence,omitempty"`
	NextPollAt       int64          `json:"next_poll_at"`
	Delivery         *SavedDelivery `json:"delivery,omitempty"`
}
type Disk struct {
	path string
	lock *flock.Flock
}

func OpenDisk(dir string) (*Disk, error) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	if err := platformfs.PrivateDir(abs); err != nil {
		return nil, err
	}
	lock := flock.New(filepath.Join(abs, "runtime.lock"), flock.SetPermissions(0600))
	locked, err := lock.TryLock()
	if err != nil {
		_ = lock.Close()
		return nil, err
	}
	if !locked {
		_ = lock.Close()
		return nil, fmt.Errorf("state_dir is already in use")
	}
	return &Disk{path: filepath.Join(abs, "state.json"), lock: lock}, nil
}
func (d *Disk) Close() error { return d.lock.Close() }
func (d *Disk) Load() (State, error) {
	var state State
	file, err := platformfs.OpenPrivate(d.path)
	if errors.Is(err, os.ErrNotExist) {
		return State{Schema: 1}, nil
	}
	if err != nil {
		return state, err
	}
	raw, err := io.ReadAll(io.LimitReader(file, 1<<20+1))
	// Recovery may Save below; Windows must release the old snapshot first.
	closeErr := file.Close()
	if err != nil || len(raw) > 1<<20 {
		return state, fmt.Errorf("invalid durable state size")
	}
	if closeErr != nil {
		return state, closeErr
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&state); err != nil {
		return State{}, fmt.Errorf("invalid durable state")
	}
	var trailing any
	if err := decoder.Decode(&trailing); err != io.EOF {
		return State{}, fmt.Errorf("invalid durable state trailer")
	}
	if state.Schema != 1 || state.LastSequence < 0 || state.InFlightSequence < 0 {
		return State{}, fmt.Errorf("unsupported durable state")
	}
	if state.Delivery != nil {
		switch state.Delivery.Phase {
		case "pending", "delivering", "unknown", "accepted":
		default:
			return State{}, fmt.Errorf("invalid delivery state")
		}
		if state.Delivery.Phase == "delivering" {
			state.Delivery.Phase = "unknown"
			if err := d.Save(state); err != nil {
				return State{}, err
			}
		}
	}
	return state, nil
}

// Save makes intent durable before a side effect. The previous valid snapshot
// survives partial writes; neither credentials nor authorization permits persist.
func (d *Disk) Save(state State) error {
	raw, err := json.Marshal(state)
	if err != nil {
		return err
	}
	if len(raw) > 1<<20 {
		return fmt.Errorf("durable state too large")
	}
	file, err := os.CreateTemp(filepath.Dir(d.path), ".state-*")
	if err != nil {
		return err
	}
	temp := file.Name()
	defer os.Remove(temp)
	if err := file.Chmod(0600); err != nil {
		_ = file.Close()
		return err
	}
	if _, err := file.Write(raw); err != nil {
		_ = file.Close()
		return err
	}
	if err := file.Sync(); err != nil {
		_ = file.Close()
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	if err := platformfs.Replace(temp, d.path); err != nil {
		return err
	}
	return platformfs.SyncDir(filepath.Dir(d.path))
}
