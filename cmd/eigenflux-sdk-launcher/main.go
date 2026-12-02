package main

import (
	"context"
	"fmt"
	"github.com/phronesis-io/eigenflux-sdk/internal/supervisor"
	"os"
	"os/signal"
	"syscall"
)

func main() {
	if err := initializeProcessLifetime(); err != nil {
		fmt.Fprintln(os.Stderr, "SDK launcher stopped; process lifetime unavailable")
		os.Exit(1)
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	opts, err := supervisor.DefaultOptions()
	if err == nil {
		err = supervisor.Run(ctx, os.Stdin, os.Stdout, opts)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "SDK launcher stopped; inspect configuration and runtime state")
		os.Exit(1)
	}
}
