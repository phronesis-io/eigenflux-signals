package platformfs

import (
	"os"
	"path/filepath"
	"testing"
)

func TestReplacePreservesCompleteSnapshot(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "Agent SDK 用户")
	if err := PrivateDir(dir); err != nil {
		t.Fatal(err)
	}
	dst := filepath.Join(dir, "state.json")
	for _, value := range []string{"first", "second", "third"} {
		f, err := os.CreateTemp(dir, ".snapshot-*")
		if err != nil {
			t.Fatal(err)
		}
		name := f.Name()
		if _, err = f.WriteString(value); err != nil {
			t.Fatal(err)
		}
		if err = f.Sync(); err != nil {
			t.Fatal(err)
		}
		if err = f.Close(); err != nil {
			t.Fatal(err)
		}
		if err = Replace(name, dst); err != nil {
			t.Fatal(err)
		}
		if err = SyncDir(dir); err != nil {
			t.Fatal(err)
		}
		raw, err := os.ReadFile(dst)
		if err != nil || string(raw) != value {
			t.Fatal(string(raw), err)
		}
	}
}
