package update

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"golang.org/x/sys/windows"
)

func windowsCandidate(t *testing.T) (*Manager, *Release, *int) {
	t.Helper()
	pub, key, manifest := fixture(t)
	data := []byte("verified Windows fixture")
	hash := sha256.Sum256(data)
	target := "windows-" + runtime.GOARCH
	calls := new(int)
	var signed []byte
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/manifest" {
			w.Write(signed)
			return
		}
		*calls++
		w.Write(data)
	}))
	t.Cleanup(server.Close)
	manifest.Artifacts = map[string]Artifact{target: {URL: server.URL + "/core.exe", SHA256: hex.EncodeToString(hash[:]), Size: int64(len(data))}}
	var err error
	signed, err = Sign(manifest, key)
	if err != nil {
		t.Fatal(err)
	}
	m := &Manager{Dir: t.TempDir(), BundledVersion: "0.1.0", LauncherVersion: "0.1.0", ManifestURL: server.URL + "/manifest", Key: pub, Target: target}
	if err = m.Open(); err != nil {
		t.Fatal(err)
	}
	candidate, err := m.Check(context.Background())
	if err != nil || candidate == nil {
		t.Fatal(candidate, err)
	}
	return m, candidate, calls
}

func TestWindowsSharingFailureRetriesTheSameSignedRelease(t *testing.T) {
	m, candidate, _ := windowsCandidate(t)
	path := filepath.Join(m.Dir, "active.json")
	name, _ := windows.UTF16PtrFromString(path)
	handle, err := windows.CreateFile(name, windows.GENERIC_READ, windows.FILE_SHARE_READ, nil, windows.OPEN_EXISTING, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if handle != windows.InvalidHandle {
			windows.CloseHandle(handle)
		}
	}()
	before, _ := json.Marshal(m.State)
	if err = m.Begin(*candidate); err == nil {
		t.Fatal("locked pointer unexpectedly replaced")
	}
	after, _ := json.Marshal(m.State)
	if string(before) != string(after) {
		t.Fatal("memory advanced despite failed persistence")
	}
	disk, err := os.ReadFile(path)
	if err != nil || string(before) != string(disk) {
		t.Fatal("disk snapshot changed", err)
	}
	windows.CloseHandle(handle)
	handle = windows.InvalidHandle
	retry, err := m.Check(context.Background())
	if err != nil || retry == nil {
		t.Fatal("same signed version was suppressed", retry, err)
	}
	if err = m.Begin(*retry); err != nil {
		t.Fatal(err)
	}
	if m.State.Trial == nil || m.State.Highest != "0.1.1" {
		t.Fatal(m.State)
	}
}

func TestWindowsBroadCacheACLIsNeverActivatedAndIsRedownloaded(t *testing.T) {
	m, candidate, calls := windowsCandidate(t)
	sd, err := windows.SecurityDescriptorFromString("D:P(A;;FA;;;WD)")
	if err != nil {
		t.Fatal(err)
	}
	acl, _, err := sd.DACL()
	if err != nil {
		t.Fatal(err)
	}
	if err = windows.SetNamedSecurityInfo(m.Path(*candidate), windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, nil, nil, acl, nil); err != nil {
		t.Fatal(err)
	}
	if m.Valid(*candidate) {
		t.Fatal("writable-by-other-users cache passed validation")
	}
	m.State.Active = candidate
	if path, _ := m.Current("bundled"); path != "bundled" {
		t.Fatal("untrusted cache selected")
	}
	m.State.Active = nil
	before := *calls
	retry, err := m.Check(context.Background())
	if err != nil || retry == nil || *calls != before+1 {
		t.Fatal("untrusted cache was reused", retry, err)
	}
	if !m.Valid(*retry) {
		t.Fatal("fresh restricted cache was not usable")
	}
	if err = m.Begin(*retry); err != nil {
		t.Fatal(err)
	}
	if err = m.Commit(); err != nil {
		t.Fatal(err)
	}
	if path, version := m.Current("bundled"); path == "bundled" || version != "0.1.1" {
		t.Fatal("restricted cache not selected", path, version)
	}
}
