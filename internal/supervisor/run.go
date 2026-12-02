// Package supervisor owns runtime replacement independently of host wrappers.
package supervisor

import (
	"bufio"
	"context"
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/gofrs/flock"
	"github.com/phronesis-io/eigenflux-sdk/internal/core"
	"github.com/phronesis-io/eigenflux-sdk/internal/platformfs"
	"github.com/phronesis-io/eigenflux-sdk/internal/update"
)

// Release builds pin the public key; customer configuration cannot replace it.
var PublicKeyHex string
var ManifestURL = "https://github.com/phronesis-io/eigenflux-signals/releases/download/sdk-stable/manifest.json"

type Options struct {
	Baseline, Version, Manifest               string
	Key                                       ed25519.PublicKey
	CheckInterval, HealthTimeout, StopTimeout time.Duration
}
type packet struct {
	Type  string          `json:"type"`
	ID    string          `json:"id,omitempty"`
	Data  json.RawMessage `json:"data,omitempty"`
	Error string          `json:"error,omitempty"`
}
type input struct {
	Type   string `json:"type"`
	Config struct {
		core.Config
		AutoUpdate *bool `json:"auto_update,omitempty"`
	} `json:"config"`
}
type child struct {
	generation int
	cmd        *exec.Cmd
	stdin      io.WriteCloser
	done       chan struct{}
	err        error
}
type event struct {
	worker *child
	msg    packet
	host   bool
	exited bool
	eof    bool
}
type checked struct {
	release *update.Release
	err     error
}

func DefaultOptions() (Options, error) {
	executable, err := os.Executable()
	if err != nil {
		return Options{}, err
	}
	suffix := ""
	if runtime.GOOS == "windows" {
		suffix = ".exe"
	}
	key, err := hex.DecodeString(PublicKeyHex)
	if err != nil || (len(key) != 0 && len(key) != ed25519.PublicKeySize) {
		return Options{}, errors.New("invalid pinned update key")
	}
	return Options{Baseline: filepath.Join(filepath.Dir(executable), "eigenflux-sdk-runtime"+suffix), Version: core.Version, Manifest: ManifestURL, Key: key}, nil
}
func scan(r io.Reader) *bufio.Scanner {
	s := bufio.NewScanner(r)
	s.Buffer(make([]byte, 4096), 1<<20)
	return s
}

// Keep the hash/ACL-validated object pinned across process creation. A retained
// WRITE_DAC handle is not excluded by Windows share modes: checking the current
// DACL alone cannot prevent it from granting fresh data-write access later.
func startPinned(manager *update.Manager, release update.Release, start func() error) error {
	file, err := manager.Pin(release)
	if err != nil {
		return err
	}
	defer file.Close()
	return start()
}

func Run(ctx context.Context, in io.Reader, out io.Writer, opts Options) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	scanner := scan(in)
	if !scanner.Scan() {
		return errors.New("configuration message required")
	}
	initial := append([]byte(nil), scanner.Bytes()...)
	var request input
	if json.Unmarshal(initial, &request) != nil || request.Type != "start" || request.Config.Config.Validate() != nil {
		return errors.New("invalid initialization message")
	}
	if opts.CheckInterval <= 0 {
		opts.CheckInterval = time.Hour
	}
	if opts.HealthTimeout <= 0 {
		opts.HealthTimeout = 20 * time.Second
	}
	if opts.StopTimeout <= 0 {
		opts.StopTimeout = 12 * time.Second
	}
	// The worker owns runtime.lock; this distinct OS lock protects launcher state.
	dir := request.Config.StateDir
	if err := platformfs.PrivateDir(dir); err != nil {
		return errors.New("launcher state unavailable")
	}
	lock := flock.New(filepath.Join(dir, "launcher.lock"), flock.SetPermissions(0600))
	defer lock.Close()
	locked, err := lock.TryLock()
	if err != nil || !locked {
		return errors.New("launcher already active")
	}
	version := strings.TrimSuffix(opts.Version, "-dev")
	if _, err := update.Version(version); err != nil {
		return errors.New("invalid launcher version")
	}
	manager := &update.Manager{Dir: filepath.Join(dir, "updates"), BundledVersion: version, LauncherVersion: version, ManifestURL: opts.Manifest, Key: opts.Key, Target: runtime.GOOS + "-" + runtime.GOARCH}
	if err := manager.Open(); err != nil {
		return errors.New("update state unavailable")
	}
	encoder := json.NewEncoder(out)
	emit := func(state, reason string) {
		raw, _ := json.Marshal(map[string]string{"state": state, "reason": reason})
		_ = encoder.Encode(packet{Type: "status", Data: raw})
	}
	enabled := request.Config.AutoUpdate == nil || *request.Config.AutoUpdate
	if len(opts.Key) != ed25519.PublicKeySize || !update.ValidURL(opts.Manifest) || (runtime.GOOS != "linux" && runtime.GOOS != "darwin" && runtime.GOOS != "windows") {
		enabled = false
		emit("update_unavailable", "release_configuration_required")
	}
	events := make(chan event, 128)
	send := func(e event) {
		select {
		case events <- e:
		case <-ctx.Done():
		}
	}
	go func() {
		defer send(event{host: true, eof: true})
		for scanner.Scan() {
			var p packet
			if json.Unmarshal(scanner.Bytes(), &p) != nil {
				continue
			}
			send(event{host: true, msg: p})
		}
	}()
	generation := 0
	start := func(path string) (*child, error) {
		generation++
		cmd := exec.Command(path)
		stdin, err := cmd.StdinPipe()
		if err != nil {
			return nil, err
		}
		stdout, outputWriter, err := os.Pipe()
		if err != nil {
			stdin.Close()
			return nil, err
		}
		cmd.Stdout = outputWriter
		// Worker errors may contain host details in future versions; do not relay them.
		cmd.Stderr = io.Discard
		launch := cmd.Start
		if path != opts.Baseline {
			var selected *update.Release
			for _, release := range []*update.Release{manager.State.Trial, manager.State.Active, manager.State.Previous} {
				if release != nil && manager.Path(*release) == path {
					selected = release
					break
				}
			}
			if selected == nil {
				launch = func() error { return errors.New("untracked runtime") }
			} else {
				launch = func() error { return startPinned(manager, *selected, cmd.Start) }
			}
		}
		if err := launch(); err != nil {
			outputWriter.Close()
			stdout.Close()
			stdin.Close()
			return nil, err
		}
		// Own the read pipe: Cmd.Wait must not close it before buffered IPC is drained.
		outputWriter.Close()
		c := &child{generation: generation, cmd: cmd, stdin: stdin, done: make(chan struct{})}
		var readers sync.WaitGroup
		readers.Add(1)
		go func() {
			defer readers.Done()
			defer stdout.Close()
			s := scan(stdout)
			for s.Scan() {
				var p packet
				if json.Unmarshal(s.Bytes(), &p) != nil {
					continue
				}
				send(event{worker: c, msg: p})
			}
			if s.Err() != nil {
				_ = c.cmd.Process.Kill()
			}
		}()
		go func() { c.err = cmd.Wait(); close(c.done); readers.Wait(); send(event{worker: c, exited: true}) }()
		if _, err := stdin.Write(append(initial, '\n')); err != nil {
			_ = cmd.Process.Kill()
			<-c.done
			return nil, err
		}
		return c, nil
	}
	stop := func(c *child) {
		if c == nil {
			return
		}
		// Closing stdin also revokes the worker if a stop message cannot be read.
		_, _ = c.stdin.Write([]byte("{\"type\":\"stop\"}\n"))
		_ = c.stdin.Close()
		timer := time.NewTimer(opts.StopTimeout)
		defer timer.Stop()
		select {
		case <-c.done:
		case <-timer.C:
			_ = c.cmd.Process.Kill()
			<-c.done
		}
	}
	path, expected := manager.Current(opts.Baseline)
	if path == opts.Baseline {
		expected = opts.Version
	}
	current, err := start(path)
	for attempt := 0; err != nil && path != opts.Baseline && attempt < 2; attempt++ {
		if e := manager.Reject(); e != nil {
			return errors.New("update rollback failed")
		}
		emit("update_rolled_back", "active_runtime_unavailable")
		path, expected = manager.Current(opts.Baseline)
		if path == opts.Baseline {
			expected = opts.Version
		}
		current, err = start(path)
	}
	if err != nil {
		return errors.New("runtime start failed")
	}
	defer func() { stop(current) }()
	healthDeadline := time.Now().Add(opts.HealthTimeout)
	ready, healthy := false, false
	pending := map[string]*child{}
	var candidate *update.Release
	checking := false
	results := make(chan checked, 1)
	checkCtx, stopChecks := context.WithCancel(ctx)
	defer stopChecks()
	nextCheck := time.Now()
	tick := time.NewTicker(100 * time.Millisecond)
	defer tick.Stop()
	restart := false
	quiescing := false
	launchCandidate := false
	var quiesceDeadline time.Time
	rollback := func() error {
		stop(current)
		if err := manager.Reject(); err != nil {
			return err
		}
		for id, owner := range pending {
			if owner == current {
				_ = encoder.Encode(packet{Type: "cancel", ID: id})
			}
		}
		current = nil
		healthy = false
		ready = false
		candidate = nil
		quiescing = false
		launchCandidate = false
		restart = true
		emit("update_rolled_back", "candidate_unhealthy")
		return nil
	}
	for {
		select {
		case <-ctx.Done():
			return nil
		case e := <-events:
			if e.host {
				if e.eof || e.msg.Type == "stop" {
					return nil
				}
				if e.msg.Type != "response" {
					continue
				}
				owner, ok := pending[e.msg.ID]
				if !ok {
					continue
				}
				delete(pending, e.msg.ID)
				if owner != current {
					continue
				}
				prefix := fmt.Sprintf("%d:", owner.generation)
				e.msg.ID = strings.TrimPrefix(e.msg.ID, prefix)
				raw, _ := json.Marshal(e.msg)
				if _, err := owner.stdin.Write(append(raw, '\n')); err != nil {
					continue
				}
				continue
			}
			if e.worker != current {
				continue
			}
			if e.exited {
				if quiescing {
					quiescing = false
					if e.worker.err != nil {
						if err := rollback(); err != nil {
							return err
						}
						continue
					}
					current = nil
					healthy = false
					ready = false
					launchCandidate = true
					continue
				}
				// Never restart a crashed worker over an outstanding host side effect.
				if manager.State.Trial != nil || (manager.State.Active != nil && path != opts.Baseline) {
					if err := rollback(); err != nil {
						return errors.New("update rollback failed")
					}
					continue
				}
				return errors.New("runtime exited")
			}
			p := e.msg
			if p.Type == "ready" {
				var r struct {
					Version string `json:"version"`
				}
				if json.Unmarshal(p.Data, &r) != nil || r.Version != expected {
					if manager.State.Trial != nil || (manager.State.Active != nil && path != opts.Baseline) {
						if err := rollback(); err != nil {
							return err
						}
						continue
					}
					return errors.New("runtime version mismatch")
				}
				ready = true
			}
			if p.Type == "status" && ready && !healthy {
				var state struct {
					State string `json:"state"`
				}
				_ = json.Unmarshal(p.Data, &state)
				if state.State == "started" || state.State == "waiting_for_registration" {
					if manager.State.Trial != nil {
						if err := manager.Commit(); err != nil {
							return errors.New("update commit failed")
						}
						emit("update_applied", expected)
					}
					healthy = true
				}
			}
			if p.Type == "context.request" || p.Type == "delivery.request" || p.Type == "delivery.status" {
				if !healthy {
					return errors.New("runtime requested host before health")
				}
				p.ID = fmt.Sprintf("%d:%s", current.generation, p.ID)
				pending[p.ID] = current
			} else if p.Type == "cancel" {
				p.ID = fmt.Sprintf("%d:%s", current.generation, p.ID)
			}
			if err := encoder.Encode(p); err != nil {
				return nil
			}
		case result := <-results:
			checking = false
			if result.err != nil {
				emit("update_check_failed", "release_check_failed")
			} else if result.release != nil {
				candidate = result.release
				emit("update_available", candidate.Version)
			}
		case <-tick.C:
			if launchCandidate && len(pending) == 0 {
				if candidate.ExpiresAt <= time.Now().Unix() {
					if err := rollback(); err != nil {
						return err
					}
					continue
				}
				path = manager.Path(*candidate)
				expected = candidate.Version
				current, err = start(path)
				if err != nil {
					if err := rollback(); err != nil {
						return err
					}
					continue
				}
				candidate = nil
				launchCandidate = false
				healthy = false
				ready = false
				healthDeadline = time.Now().Add(opts.HealthTimeout)
			}
			if quiescing && time.Now().After(quiesceDeadline) {
				if err := rollback(); err != nil {
					return err
				}
				continue
			}
			if restart && len(pending) == 0 {
				path, expected = manager.Current(opts.Baseline)
				if path == opts.Baseline {
					expected = opts.Version
				}
				current, err = start(path)
				if err != nil {
					return errors.New("fallback runtime unavailable")
				}
				restart = false
				healthDeadline = time.Now().Add(opts.HealthTimeout)
			}
			if current != nil && !healthy && time.Now().After(healthDeadline) {
				if manager.State.Trial != nil || (manager.State.Active != nil && path != opts.Baseline) {
					if err := rollback(); err != nil {
						return err
					}
					continue
				}
				return errors.New("runtime health timeout")
			}
			if candidate != nil && healthy && !quiescing && len(pending) == 0 {
				if err := manager.Begin(*candidate); err != nil {
					candidate = nil
					emit("update_check_failed", "candidate_unavailable")
					continue
				}
				quiescing = true
				quiesceDeadline = time.Now().Add(120 * time.Second)
				if _, err := current.stdin.Write([]byte("{\"type\":\"quiesce\"}\n")); err != nil {
					if err := rollback(); err != nil {
						return err
					}
				}
			}
			if enabled && healthy && !checking && candidate == nil && !time.Now().Before(nextCheck) {
				checking = true
				nextCheck = time.Now().Add(opts.CheckInterval)
				snapshot := *manager
				snapshot.State = manager.State
				go func() {
					r, err := snapshot.Check(checkCtx)
					select {
					case results <- checked{r, err}:
					case <-checkCtx.Done():
					}
				}()
			}
		}
	}
}
