// This IPC-only fixture deliberately ignores stop and EOF after initialization.
package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"github.com/gofrs/flock"
)

var version = "0.1.3"

func fatal(message string) {
	fmt.Fprintln(os.Stderr, message)
	os.Exit(2)
}

func main() {
	if len(os.Args) == 3 && os.Args[1] == "--probe-lock" {
		lock := flock.New(filepath.Join(os.Args[2], "runtime.lock"), flock.SetPermissions(0600))
		locked, err := lock.TryLock()
		if err != nil {
			fatal("fixture lock probe failed")
		}
		if err := lock.Close(); err != nil {
			fatal("fixture lock probe close failed")
		}
		if !locked {
			os.Exit(1)
		}
		return
	}
	if len(os.Args) != 1 {
		fatal("invalid fixture arguments")
	}
	var start struct {
		Type   string `json:"type"`
		Config struct {
			StateDir string `json:"state_dir"`
		} `json:"config"`
	}
	scanner := bufio.NewScanner(os.Stdin)
	scanner.Buffer(make([]byte, 4096), 1<<20)
	if !scanner.Scan() || json.Unmarshal(scanner.Bytes(), &start) != nil || start.Type != "start" || start.Config.StateDir == "" {
		fatal("fixture initialization failed")
	}
	lock := flock.New(filepath.Join(start.Config.StateDir, "runtime.lock"), flock.SetPermissions(0600))
	locked, err := lock.TryLock()
	if err != nil || !locked {
		fatal("fixture runtime lock unavailable")
	}
	defer lock.Close()
	for name, pid := range map[string]int{"worker.pid": os.Getpid(), "launcher.pid": os.Getppid()} {
		if err := os.WriteFile(filepath.Join(start.Config.StateDir, name), []byte(strconv.Itoa(pid)+"\n"), 0600); err != nil {
			fatal("fixture process record failed")
		}
	}
	encoder := json.NewEncoder(os.Stdout)
	for _, packet := range []any{
		map[string]any{"type": "ready", "data": map[string]string{"version": version}},
		map[string]any{"type": "status", "data": map[string]string{"state": "started", "reason": ""}},
	} {
		if err := encoder.Encode(packet); err != nil {
			fatal("fixture IPC output failed")
		}
	}
	for {
		time.Sleep(time.Hour)
	}
}
