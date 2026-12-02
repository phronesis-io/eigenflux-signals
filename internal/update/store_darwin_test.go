package update

import (
	"crypto/sha256"
	"encoding/hex"
	"golang.org/x/sys/unix"
	"os"
	"os/exec"
	"testing"
)

func TestExecutableImmutableCacheRemainsActive(t *testing.T) {
	m := &Manager{Dir: t.TempDir(), BundledVersion: "0.1.0"}
	if err := m.Open(); err != nil {
		t.Fatal(err)
	}
	data := []byte("#!/bin/sh\nprintf verified")
	digest := sha256.Sum256(data)
	release := Release{Version: "0.1.1", SHA256: hex.EncodeToString(digest[:])}
	path := m.Path(release)
	if err := os.WriteFile(path, data, 0700); err != nil {
		t.Fatal(err)
	}
	if err := unix.Chflags(path, unix.UF_IMMUTABLE); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := unix.Chflags(path, 0); err != nil {
			t.Error(err)
		}
	}()
	m.State.Active = &release
	selected, version := m.Current("bundled")
	if selected != path || version != release.Version {
		t.Fatalf("immutable executable downgraded: %s %s", selected, version)
	}
	out, err := exec.Command(selected).Output()
	if err != nil || string(out) != "verified" {
		t.Fatalf("cached executable failed: %s %v", out, err)
	}
}
