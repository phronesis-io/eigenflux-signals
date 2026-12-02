package update

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"testing"
	"time"
)

func fixture(t *testing.T) (ed25519.PublicKey, ed25519.PrivateKey, Manifest) {
	t.Helper()
	pub, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	hash := sha256.Sum256([]byte("binary"))
	return pub, key, Manifest{Schema: 1, Version: "0.1.1", MinLauncher: "0.1.0", IPC: 1, StateSchema: 1, IssuedAt: time.Now().Add(-time.Minute).Unix(), ExpiresAt: time.Now().Add(time.Hour).Unix(), Artifacts: map[string]Artifact{"linux-amd64": {URL: "https://release.example.test/runtime", SHA256: hex.EncodeToString(hash[:]), Size: 6}}}
}
func TestSignedManifestRejectsUnsafeOrIncompatibleRelease(t *testing.T) {
	for _, name := range []string{"valid", "signature", "expired", "future", "ipc", "state", "launcher", "platform", "url", "size", "digest", "version", "trailing"} {
		t.Run(name, func(t *testing.T) {
			pub, key, m := fixture(t)
			switch name {
			case "expired":
				m.ExpiresAt = time.Now().Add(-time.Second).Unix()
			case "future":
				m.IssuedAt = time.Now().Add(time.Hour).Unix()
			case "ipc":
				m.IPC = 2
			case "state":
				m.StateSchema = 2
			case "launcher":
				m.MinLauncher = "0.2.0"
			case "platform":
				delete(m.Artifacts, "linux-amd64")
			case "url":
				a := m.Artifacts["linux-amd64"]
				a.URL = "http://untrusted.example.test/runtime"
				m.Artifacts["linux-amd64"] = a
			case "size":
				a := m.Artifacts["linux-amd64"]
				a.Size = MaxBinary + 1
				m.Artifacts["linux-amd64"] = a
			case "digest":
				a := m.Artifacts["linux-amd64"]
				a.SHA256 = "bad"
				m.Artifacts["linux-amd64"] = a
			case "version":
				m.Version = "../../other"
			}
			raw, err := Sign(m, key)
			if err != nil {
				t.Fatal(err)
			}
			if name == "signature" {
				_, other, _ := ed25519.GenerateKey(rand.Reader)
				raw, _ = Sign(m, other)
			}
			if name == "trailing" {
				raw = append(raw, []byte(`{}`)...)
			}
			_, _, err = Verify(raw, pub, time.Now(), "0.1.0", "linux-amd64")
			if (name == "valid") != (err == nil) {
				t.Fatal(name, err)
			}
		})
	}
}
func TestDownloadCommitCrashRecoveryAndRollback(t *testing.T) {
	pub, key, m := fixture(t)
	binary := []byte("binary")
	artifactCalls := 0
	var signed []byte
	corrupt := false
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" {
			t.Error("credential leaked to release server")
		}
		if r.URL.Path == "/manifest" {
			w.Write(signed)
			return
		}
		artifactCalls++
		if corrupt {
			w.Write([]byte("broken"))
		} else {
			w.Write(binary)
		}
	}))
	defer server.Close()
	a := m.Artifacts["linux-amd64"]
	a.URL = server.URL + "/runtime"
	m.Artifacts["linux-amd64"] = a
	signed, _ = Sign(m, key)
	manager := &Manager{Dir: t.TempDir(), BundledVersion: "0.1.0", LauncherVersion: "0.1.0", ManifestURL: server.URL + "/manifest", Key: pub, Target: "linux-amd64"}
	if err := manager.Open(); err != nil {
		t.Fatal(err)
	}
	corrupt = true
	if _, err := manager.Check(context.Background()); err == nil {
		t.Fatal("corrupt binary accepted")
	}
	corrupt = false
	r, err := manager.Check(context.Background())
	if err != nil || r == nil || !manager.Valid(*r) {
		t.Fatal(r, err)
	}
	if runtime.GOOS != "windows" {
		if err := os.Chmod(manager.Path(*r), 0600); err != nil {
			t.Fatal(err)
		}
	}
	cachedCalls := artifactCalls
	if cached, err := manager.Check(context.Background()); err != nil || cached == nil || artifactCalls != cachedCalls {
		t.Fatal("verified immutable cache was overwritten", cached, err)
	}
	if runtime.GOOS != "windows" {
		info, err := os.Stat(manager.Path(*r))
		if err != nil || info.Mode().Perm() != 0700 {
			t.Fatal("cached execute permissions were not restored", info, err)
		}
	}
	if runtime.GOOS == "windows" && filepath.Ext(manager.Path(*r)) != ".exe" {
		t.Fatal("cached executable lacks Windows suffix")
	}
	expired := *r
	expired.ExpiresAt = time.Now().Add(-time.Second).Unix()
	if err := manager.Begin(expired); err == nil {
		t.Fatal("expired staged candidate accepted")
	}
	if err := manager.Begin(*r); err != nil {
		t.Fatal(err)
	}
	lower := *r
	lower.Version = "0.1.0"
	if err := manager.Begin(lower); err == nil || manager.State.Highest != "0.1.1" {
		t.Fatal("version floor regressed", err, manager.State)
	}
	restarted := *manager
	if err := restarted.Open(); err != nil {
		t.Fatal(err)
	}
	if restarted.State.Trial != nil || restarted.State.Rejected != "0.1.1" {
		t.Fatal("uncommitted trial survived crash", restarted.State)
	}
	if path, _ := restarted.Current("bundled"); path != "bundled" {
		t.Fatal("trial activated after crash")
	}
	before := artifactCalls
	if r, err := restarted.Check(context.Background()); err != nil || r != nil || before != artifactCalls {
		t.Fatal("replayed rejected release", r, err)
	}
	// A fresh manager can activate, verify on restart, and reject tampered cache.
	manager.State.Highest = "0.1.0"
	manager.State.Rejected = ""
	r, err = manager.Check(context.Background())
	if err != nil || r == nil {
		t.Fatal(r, err)
	}
	manager.State = State{Schema: 1, Highest: "0.1.0", KeyID: manager.State.KeyID}
	if err := manager.Begin(*r); err != nil {
		t.Fatal(err)
	}
	if err := manager.Commit(); err != nil {
		t.Fatal(err)
	}
	if path, version := manager.Current("bundled"); path == "bundled" || version != "0.1.1" {
		t.Fatal(path, version)
	}
	if err := os.WriteFile(manager.Path(*r), []byte("tampered"), 0700); err != nil {
		t.Fatal(err)
	}
	if path, _ := manager.Current("bundled"); path != "bundled" {
		t.Fatal("tampered active binary used")
	}
	if err := manager.Reject(); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(filepath.Join(manager.Dir, "active.json"))
	if err != nil || (runtime.GOOS != "windows" && info.Mode().Perm()&0077 != 0) {
		t.Fatal(info, err)
	}
	raw, _ := os.ReadFile(filepath.Join(manager.Dir, "active.json"))
	var state State
	if json.Unmarshal(raw, &state) != nil || state.Trial != nil || state.Active != nil {
		t.Fatal(state)
	}
}
func TestSemanticVersionsAreComparedNumerically(t *testing.T) {
	if n, err := Compare("0.10.0", "0.9.9"); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	for _, s := range []string{"v1.0.0", "1.0", "1.0.0-beta", "01.0.0", "1.0.-1", "1.0.99999999999999"} {
		if _, err := Version(s); err == nil {
			t.Fatal(s)
		}
	}
}

func TestTransitionsCommitMemoryOnlyAfterSuccessfulSave(t *testing.T) {
	for _, operation := range []string{"begin", "commit", "reject"} {
		t.Run(operation, func(t *testing.T) {
			m := &Manager{Dir: t.TempDir(), BundledVersion: "0.1.0"}
			if err := m.Open(); err != nil {
				t.Fatal(err)
			}
			raw := []byte("verified cache")
			hash := sha256.Sum256(raw)
			release := Release{Version: "0.1.1", SHA256: hex.EncodeToString(hash[:]), ExpiresAt: time.Now().Add(time.Hour).Unix()}
			if err := os.WriteFile(m.Path(release), raw, 0700); err != nil {
				t.Fatal(err)
			}
			if operation != "begin" {
				if err := m.Begin(release); err != nil {
					t.Fatal(err)
				}
			}
			if operation == "reject" {
				if err := m.Commit(); err != nil {
					t.Fatal(err)
				}
			}
			before := m.State
			pointer := filepath.Join(m.Dir, "active.json")
			backup := filepath.Join(m.Dir, "saved.json")
			original, err := os.ReadFile(pointer)
			if err != nil {
				t.Fatal(err)
			}
			if err = os.Rename(pointer, backup); err != nil {
				t.Fatal(err)
			}
			if err = os.Mkdir(pointer, 0700); err != nil {
				t.Fatal(err)
			}
			transition := func() error {
				switch operation {
				case "begin":
					return m.Begin(release)
				case "commit":
					return m.Commit()
				default:
					return m.Reject()
				}
			}
			if err = transition(); err == nil {
				t.Fatal("save unexpectedly succeeded")
			}
			if !reflect.DeepEqual(before, m.State) {
				t.Fatal("failed save mutated memory", before, m.State)
			}
			saved, err := os.ReadFile(backup)
			if err != nil || string(saved) != string(original) {
				t.Fatal("previous snapshot changed", err)
			}
			if err = os.Remove(pointer); err != nil {
				t.Fatal(err)
			}
			if err = os.Rename(backup, pointer); err != nil {
				t.Fatal(err)
			}
			if err = transition(); err != nil {
				t.Fatal("same transition could not retry", err)
			}
			persisted, err := os.ReadFile(pointer)
			if err != nil {
				t.Fatal(err)
			}
			var disk State
			if err = json.Unmarshal(persisted, &disk); err != nil || !reflect.DeepEqual(disk, m.State) {
				t.Fatal("memory/disk diverged", disk, m.State, err)
			}
		})
	}
}
