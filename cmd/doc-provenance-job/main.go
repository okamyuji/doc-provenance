package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"
	"time"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	code := productionCLI(ctx, os.Args[1:], os.Getenv, os.Stderr, workspace, readECSImage, runProcess)
	stop()
	os.Exit(code)
}

func executeCLI(ctx context.Context, args []string, lookup func(string) string, stderr io.Writer, ops jobOps, work string) int {
	config, err := readSettings(lookup)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 2
	}
	ref, err := parseJob(args, config.inputPrefix)
	if err != nil {
		fmt.Fprintln(stderr, "job arguments invalid")
		return 2
	}
	ctx, cancel := context.WithTimeoutCause(ctx, 15*time.Minute, context.DeadlineExceeded)
	defer cancel()
	dir, err := os.MkdirTemp(work, "doc-provenance-job-")
	if err != nil {
		fmt.Fprintln(stderr, "job staging unavailable")
		return 1
	}
	defer os.RemoveAll(dir)
	if err := execute(ctx, config, ref, dir, ops); err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	return 0
}
