package main

import (
	"context"
	"os"
	"os/signal"
	"syscall"

	"doc-provenance/internal/fetch"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	code := run(ctx, os.Args[1:], os.Stdin, os.Stdout, os.Stderr, (engines{
		c2pa: os.Getenv("DOCPROV_C2PA_ENGINE"),
		pdf:  os.Getenv("DOCPROV_PDF_ENGINE"),
		fetch: func(ctx context.Context, message workerMessage) ([]byte, error) {
			return fetch.Get(ctx, fetch.Request{
				URL: message.URL, Method: message.Method, Purpose: message.Purpose,
				ContentType: message.ContentType, Body: message.Body,
			})
		},
	}).inspect)
	stop()
	os.Exit(code)
}
