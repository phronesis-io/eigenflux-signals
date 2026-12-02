package supervisor

import (
	"bufio"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sync/atomic"
	"testing"
	"time"

	"github.com/phronesis-io/eigenflux-sdk/internal/update"
)

const workerSource = `package main
import("bufio";"encoding/json";"os";"path/filepath";"time")
var version="0.1.0"
var mode="good"
func main(){
 s:=bufio.NewScanner(os.Stdin);s.Scan()
 var init struct{Config struct{StateDir string ` + "`json:\"state_dir\"`" + `}};json.Unmarshal(s.Bytes(),&init)
 enc:=json.NewEncoder(os.Stdout)
 emit:=func(kind string,data any){enc.Encode(map[string]any{"type":kind,"data":data})}
 emit("ready",map[string]string{"version":version})
 if mode=="fail"{os.Exit(1)}
 if mode!="nohealth"{emit("status",map[string]string{"state":"started"})}
 path:=filepath.Join(init.Config.StateDir,"accepted")
 if _,err:=os.Stat(path);err!=nil && mode=="good"{enc.Encode(map[string]any{"type":"delivery.request","id":"1","data":map[string]any{"batch_id":"batch-1","deadline_at":time.Now().Add(time.Minute).UnixMilli()}})}
 for s.Scan(){var p struct{Type string;ID string};json.Unmarshal(s.Bytes(),&p)
  if p.Type=="response"{os.WriteFile(path,[]byte("accepted"),0600);emit("status",map[string]string{"state":"delivered"})}
  if p.Type=="quiesce"{return};if p.Type=="stop"{return}
 }
}`

func worker(t *testing.T, version, mode string) string {
	t.Helper()
	dir := t.TempDir()
	source := filepath.Join(dir, "worker.go")
	binary := filepath.Join(dir, "worker")
	if runtime.GOOS == "windows" {
		binary += ".exe"
	}
	if err := os.WriteFile(source, []byte(workerSource), 0600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("go", "build", "-ldflags", "-X main.version="+version+" -X main.mode="+mode, "-o", binary, source)
	if raw, err := cmd.CombinedOutput(); err != nil {
		t.Fatal(err, string(raw))
	}
	return binary
}

type running struct {
	input  *io.PipeWriter
	events chan packet
	done   chan error
	cancel context.CancelFunc
}

func launch(t *testing.T, dir string, opts Options) *running {
	t.Helper()
	in, writer := io.Pipe()
	reader, out := io.Pipe()
	ctx, cancel := context.WithCancel(context.Background())
	r := &running{input: writer, events: make(chan packet, 128), done: make(chan error, 1), cancel: cancel}
	go func() {
		defer close(r.events)
		s := bufio.NewScanner(reader)
		for s.Scan() {
			var p packet
			if json.Unmarshal(s.Bytes(), &p) == nil {
				r.events <- p
			}
		}
	}()
	go func() {
		err := Run(ctx, in, out, opts)
		out.Close()
		r.done <- err
		close(r.done)
	}()
	raw, _ := json.Marshal(map[string]any{"type": "start", "config": map[string]any{"base_url": "https://api.example.test", "app_credential": "private-fixture", "external_agent_id": "agent", "runtime_name": "reference-agent", "runtime_version": "2", "state_dir": dir}})
	if _, err := writer.Write(append(raw, '\n')); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		cancel()
		writer.Close()
		select {
		case <-r.done:
		case <-time.After(5 * time.Second):
			t.Error("launcher did not stop")
		}
		reader.Close()
	})
	return r
}
func next(t *testing.T, r *running) packet {
	t.Helper()
	select {
	case p, ok := <-r.events:
		if !ok {
			t.Fatal("launcher exited")
		}
		return p
	case <-time.After(15 * time.Second):
		t.Fatal("launcher event timeout")
	}
	return packet{}
}
func respond(t *testing.T, r *running, id string) {
	t.Helper()
	raw, _ := json.Marshal(packet{Type: "response", ID: id, Data: json.RawMessage(`{"status":"accepted"}`)})
	if _, err := r.input.Write(append(raw, '\n')); err != nil {
		t.Fatal(err)
	}
}
func TestSignedUpdateWaitsForConsumerAndPreservesDeliveryOnRestart(t *testing.T) {
	for _, mode := range []string{"good", "fail", "nohealth", "execfail"} {
		t.Run(mode, func(t *testing.T) {
			baseline := worker(t, "0.1.0", "good")
			candidate := worker(t, "0.1.1", mode)
			binary, err := os.ReadFile(candidate)
			if err != nil {
				t.Fatal(err)
			}
			if mode == "execfail" {
				binary = []byte("not an executable")
			}
			pub, key, _ := ed25519.GenerateKey(rand.Reader)
			hash := sha256.Sum256(binary)
			var signed []byte
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get("Authorization") != "" {
					t.Error("release credential leak")
				}
				if r.URL.Path == "/manifest" {
					w.Write(signed)
				} else {
					w.Write(binary)
				}
			}))
			defer server.Close()
			m := update.Manifest{Schema: 1, Version: "0.1.1", MinLauncher: "0.1.0", IPC: 1, StateSchema: 1, IssuedAt: time.Now().Add(-time.Minute).Unix(), ExpiresAt: time.Now().Add(time.Hour).Unix(), Artifacts: map[string]update.Artifact{runtime.GOOS + "-" + runtime.GOARCH: {URL: server.URL + "/runtime", SHA256: hex.EncodeToString(hash[:]), Size: int64(len(binary))}}}
			signed, _ = update.Sign(m, key)
			dir := t.TempDir()
			opts := Options{Baseline: baseline, Version: "0.1.0", Manifest: server.URL + "/manifest", Key: pub, CheckInterval: 50 * time.Millisecond, HealthTimeout: 3 * time.Second, StopTimeout: time.Second}
			r := launch(t, dir, opts)
			id := ""
			available := false
			requests := 0
			for !available || id == "" {
				p := next(t, r)
				if p.Type == "delivery.request" {
					requests++
					id = p.ID
				}
				var status struct{ State string }
				_ = json.Unmarshal(p.Data, &status)
				if status.State == "update_available" {
					available = true
				}
			}
			// A staged signed release cannot replace a worker while a callback is live.
			time.Sleep(150 * time.Millisecond)
			raw, err := os.ReadFile(filepath.Join(dir, "updates", "active.json"))
			if err != nil {
				t.Fatal(err)
			}
			var state update.State
			_ = json.Unmarshal(raw, &state)
			if state.Active != nil || state.Trial != nil {
				t.Fatal("update interrupted consumer", state)
			}
			respond(t, r, id)
			result := "update_applied"
			if mode != "good" {
				result = "update_rolled_back"
			}
			for {
				p := next(t, r)
				if p.Type == "delivery.request" {
					requests++
					t.Fatal("accepted batch delivered twice")
				}
				var status struct{ State string }
				_ = json.Unmarshal(p.Data, &status)
				if status.State == result {
					break
				}
			}
			if mode != "good" {
				for {
					p := next(t, r)
					if p.Type == "delivery.request" {
						t.Fatal("rollback repeated consumer effect")
					}
					if p.Type == "ready" {
						var ready struct{ Version string }
						_ = json.Unmarshal(p.Data, &ready)
						if ready.Version != "0.1.0" {
							t.Fatal("fallback not started", ready)
						}
						break
					}
				}
			}
			if requests != 1 {
				t.Fatal(requests)
			}
			// Read the atomic pointer and verify exactly one consumer effect survived.
			raw, _ = os.ReadFile(filepath.Join(dir, "updates", "active.json"))
			_ = json.Unmarshal(raw, &state)
			if mode == "good" && (state.Active == nil || state.Active.Version != "0.1.1") {
				t.Fatal(state)
			}
			if mode != "good" && (state.Active != nil || state.Rejected != "0.1.1") {
				t.Fatal(state)
			}
			if raw, err := os.ReadFile(filepath.Join(dir, "accepted")); err != nil || string(raw) != "accepted" {
				t.Fatal(string(raw), err)
			}
			if mode == "good" {
				r.cancel()
				r.input.Close()
				if err := <-r.done; err != nil {
					t.Fatal(err)
				}
				restarted := launch(t, dir, opts)
				for {
					p := next(t, restarted)
					if p.Type == "delivery.request" {
						t.Fatal("restart replayed accepted batch")
					}
					if p.Type == "ready" {
						var ready struct{ Version string }
						_ = json.Unmarshal(p.Data, &ready)
						if ready.Version != "0.1.1" {
							t.Fatal("active version not resumed", ready)
						}
						break
					}
				}
			}

		})
	}
}

func TestRollbackRestoresPreviouslyUpdatedRuntime(t *testing.T) {
	baseline := worker(t, "0.1.0", "good")
	good := worker(t, "0.1.1", "good")
	bad := worker(t, "0.1.2", "fail")
	goodBytes, err := os.ReadFile(good)
	if err != nil {
		t.Fatal(err)
	}
	badBytes, err := os.ReadFile(bad)
	if err != nil {
		t.Fatal(err)
	}
	pub, key, _ := ed25519.GenerateKey(rand.Reader)
	var manifest atomic.Value
	binaries := map[string][]byte{"/good": goodBytes, "/bad": badBytes}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" {
			t.Error("credential leaked")
		}
		if r.URL.Path == "/manifest" {
			w.Write(manifest.Load().([]byte))
			return
		}
		w.Write(binaries[r.URL.Path])
	}))
	defer server.Close()
	sign := func(version, path string, data []byte) {
		hash := sha256.Sum256(data)
		raw, err := update.Sign(update.Manifest{Schema: 1, Version: version, MinLauncher: "0.1.0", IPC: 1, StateSchema: 1, IssuedAt: time.Now().Add(-time.Minute).Unix(), ExpiresAt: time.Now().Add(time.Hour).Unix(), Artifacts: map[string]update.Artifact{runtime.GOOS + "-" + runtime.GOARCH: {URL: server.URL + path, SHA256: hex.EncodeToString(hash[:]), Size: int64(len(data))}}}, key)
		if err != nil {
			t.Fatal(err)
		}
		manifest.Store(raw)
	}
	sign("0.1.1", "/good", goodBytes)
	dir := filepath.Join(t.TempDir(), "Agent SDK 用户")
	opts := Options{Baseline: baseline, Version: "0.1.0", Manifest: server.URL + "/manifest", Key: pub, CheckInterval: 50 * time.Millisecond, HealthTimeout: 3 * time.Second, StopTimeout: time.Second}
	r := launch(t, dir, opts)
	requests := 0
	waitStatus := func(wanted string) {
		for {
			p := next(t, r)
			if p.Type == "delivery.request" {
				requests++
				if requests != 1 {
					t.Fatal("duplicate consumer effect")
				}
				respond(t, r, p.ID)
			}
			var status struct{ State string }
			json.Unmarshal(p.Data, &status)
			if status.State == wanted {
				return
			}
		}
	}
	waitStatus("update_applied")
	sign("0.1.2", "/bad", badBytes)
	waitStatus("update_rolled_back")
	for {
		p := next(t, r)
		if p.Type == "delivery.request" {
			t.Fatal("rollback duplicated consumer")
		}
		if p.Type == "ready" {
			var ready struct{ Version string }
			json.Unmarshal(p.Data, &ready)
			if ready.Version != "0.1.1" {
				t.Fatal(ready)
			}
			break
		}
	}
	r.cancel()
	r.input.Close()
	if err := <-r.done; err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(dir, "updates", "active.json"))
	if err != nil {
		t.Fatal(err)
	}
	var state update.State
	json.Unmarshal(raw, &state)
	if state.Active == nil || state.Active.Version != "0.1.1" || state.Rejected != "0.1.2" || state.Trial != nil {
		t.Fatal(state)
	}
	restarted := launch(t, dir, opts)
	for {
		p := next(t, restarted)
		if p.Type == "delivery.request" {
			t.Fatal("restart duplicated consumer")
		}
		if p.Type == "ready" {
			var ready struct{ Version string }
			json.Unmarshal(p.Data, &ready)
			if ready.Version != "0.1.1" {
				t.Fatal(ready)
			}
			break
		}
	}
	if requests != 1 {
		t.Fatal(requests)
	}
}
