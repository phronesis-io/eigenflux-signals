package main

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

const lifetimeHelperEnv = "EIGENFLUX_LIFETIME_TEST_HELPER"

func TestLauncherProcessLifetime(t *testing.T) {
	if mode := os.Getenv(lifetimeHelperEnv); mode != "" {
		runLifetimeHelper(mode)
		return
	}
	for _, mode := range []string{"normal", "forced", "nested-normal", "nested-forced"} {
		t.Run(mode, func(t *testing.T) {
			// Only the helper process enters a job; never the go test host process.
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			cmd := lifetimeHelperCommand(ctx, mode)
			var stderr bytes.Buffer
			cmd.Stderr = &stderr
			stdout, err := cmd.StdoutPipe()
			if err != nil {
				t.Fatal(err)
			}
			stdin, err := cmd.StdinPipe()
			if err != nil {
				t.Fatal(err)
			}
			defer stdin.Close()
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			waited := false
			defer func() {
				if !waited {
					cmd.Process.Kill()
					cmd.Wait()
				}
			}()
			scanner := bufio.NewScanner(stdout)
			if !scanner.Scan() {
				err := cmd.Wait()
				waited = true
				t.Fatalf("helper did not start worker: %v; %s", err, stderr.String())
			}
			pid, err := strconv.ParseUint(scanner.Text(), 10, 32)
			if err != nil {
				t.Fatal(err)
			}
			worker, err := windows.OpenProcess(windows.SYNCHRONIZE|windows.PROCESS_TERMINATE, false, uint32(pid))
			if err != nil {
				t.Fatal(err)
			}
			defer windows.CloseHandle(worker)
			defer windows.TerminateProcess(worker, 1)
			if result, err := windows.WaitForSingleObject(worker, 0); err != nil || result != uint32(windows.WAIT_TIMEOUT) {
				t.Fatalf("worker exited before launcher: wait=%d, err=%v", result, err)
			}
			forced := strings.HasSuffix(mode, "forced")
			if forced {
				if err := cmd.Process.Kill(); err != nil {
					t.Fatal(err)
				}
			} else if _, err := stdin.Write([]byte{1}); err != nil {
				t.Fatal(err)
			}
			err = cmd.Wait()
			waited = true
			if !forced {
				var exit *exec.ExitError
				if !errors.As(err, &exit) || exit.ExitCode() != 23 {
					t.Fatalf("launcher exit code changed: %v; %s", err, stderr.String())
				}
			}
			if result, err := windows.WaitForSingleObject(worker, 5000); err != nil || result != windows.WAIT_OBJECT_0 {
				t.Fatalf("worker survived launcher exit: wait=%d, err=%v", result, err)
			}
		})
	}
}

func lifetimeHelperCommand(ctx context.Context, mode string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestLauncherProcessLifetime$")
	cmd.Env = append(os.Environ(), lifetimeHelperEnv+"="+mode)
	return cmd
}

func runLifetimeHelper(mode string) {
	if mode == "worker" {
		for {
			time.Sleep(time.Hour)
		}
	}
	if strings.HasPrefix(mode, "nested-") {
		outer, err := windows.CreateJobObject(nil, nil)
		if err != nil {
			os.Exit(90)
		}
		if err := windows.AssignProcessToJobObject(outer, windows.CurrentProcess()); err != nil {
			os.Exit(91)
		}
		// Retain the outer job handle for this isolated helper's entire lifetime.
	}
	if err := initializeProcessLifetime(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(92)
	}
	worker := lifetimeHelperCommand(context.Background(), "worker")
	if err := worker.Start(); err != nil {
		os.Exit(93)
	}
	fmt.Fprintln(os.Stdout, worker.Process.Pid)
	var exit [1]byte
	if _, err := os.Stdin.Read(exit[:]); err != nil {
		os.Exit(94)
	}
	os.Exit(23)
}
