package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	json "encoding/json/v2"
)

const (
	maxInput = 64 << 20
	maxBatch = 512 << 20
	maxItems = 32
)

type signature struct {
	Status          string `json:"status"`
	SpecStatus      string `json:"spec_status,omitempty"`
	CurrentRevision string `json:"current_revision,omitempty"`
	Code            string `json:"code,omitempty"`
}

type check struct {
	EngineVersion string      `json:"engine_version,omitempty"`
	Status        string      `json:"status"`
	Manifest      string      `json:"manifest,omitempty"`
	Binding       string      `json:"asset_binding,omitempty"`
	Trust         string      `json:"trust,omitempty"`
	Codes         []string    `json:"codes"`
	Signatures    []signature `json:"signatures"`
}

type result struct {
	Index         int    `json:"index"`
	SHA256        string `json:"sha256,omitempty"`
	Size          int64  `json:"size_bytes,omitzero"`
	MediaType     string `json:"media_type,omitempty"`
	SidecarDigest string `json:"sidecar_sha256,omitempty"`
	Processing    string `json:"processing"`
	Code          string `json:"code,omitempty"`
	C2PA          check  `json:"c2pa"`
	PDF           check  `json:"pdf_signature"`
}

type report struct {
	Schema      int       `json:"schema_version"`
	ToolVersion string    `json:"tool_version"`
	TrustDigest string    `json:"trust_policy_sha256,omitempty"`
	At          time.Time `json:"verification_time"`
	Complete    bool      `json:"complete"`
	Results     []result  `json:"results"`
}

type options struct {
	format   string
	trust    string
	manifest string
	paths    []string
}

type inspector func(context.Context, string, string, string, time.Time) (check, check, error)

func parseArgs(args []string, stderr io.Writer) (options, error) {
	var opts options
	if len(args) == 0 || args[0] != "verify" {
		//lint:ignore ST1005 The ellipsis denotes a repeatable argument in the usage text.
		return opts, errors.New("usage: doc-provenance verify [options] PATH...")
	}
	flags := flag.NewFlagSet("verify", flag.ContinueOnError)
	flags.SetOutput(stderr)
	flags.StringVar(&opts.format, "format", "text", "text or json")
	flags.StringVar(&opts.trust, "trust-config", "", "local trust configuration path")
	flags.StringVar(&opts.manifest, "manifest", "", "local C2PA sidecar for a single input")
	if err := flags.Parse(args[1:]); err != nil {
		return opts, err
	}
	opts.paths = flags.Args()
	return opts, validateArgs(opts)
}

func validateArgs(opts options) error {
	if opts.format != "text" && opts.format != "json" {
		return errors.New("format requires text or json")
	}
	if count := len(opts.paths); count == 0 || count > maxItems {
		return fmt.Errorf("provide between 1 and %d inputs", maxItems)
	}
	if opts.manifest != "" && len(opts.paths) != 1 {
		return errors.New("manifest requires exactly one input")
	}
	if first := slices.Index(opts.paths, "-"); first >= 0 && slices.Contains(opts.paths[first+1:], "-") {
		return errors.New("standard input may be used once")
	}
	return nil
}

func run(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer, inspect inspector) int {
	opts, err := parseArgs(args, stderr)
	if errors.Is(err, flag.ErrHelp) {
		return 0
	}
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 2
	}
	ctx, cancel := context.WithTimeoutCause(ctx, 15*time.Minute, context.DeadlineExceeded)
	defer cancel()

	folder, err := os.MkdirTemp("", "docprovenance-")
	if err != nil {
		fmt.Fprintln(stderr, "work directory unavailable")
		return 1
	}
	defer os.RemoveAll(folder)
	trust, err := stageOptional(ctx, opts.trust, filepath.Join(folder, "trust.json"), 4<<20)
	if err != nil {
		fmt.Fprintln(stderr, "trust configuration unavailable or exceeds limits")
		return 2
	}
	rep := inspectAll(ctx, opts, stdin, folder, trust, maxBatch, inspect)
	if err := writeReport(stdout, opts.format, rep); err != nil {
		fmt.Fprintln(stderr, "report output failed")
		return 1
	}
	return reportExit(ctx, rep)
}

func inspectAll(ctx context.Context, opts options, stdin io.Reader, folder string, trust staged, batchLimit int64, inspect inspector) report {
	rep := report{
		Schema: 1, ToolVersion: "0.1.0", TrustDigest: trust.digest,
		At: time.Now().UTC(), Results: make([]result, 0, len(opts.paths)),
	}
	var total int64
	for index, path := range opts.paths {
		if ctx.Err() != nil {
			break
		}
		row, stagedBytes := inspectInput(ctx, opts, stdin, folder, path, index+1, batchLimit-total, trust.path, rep.At, inspect)
		total += stagedBytes
		rep.Results = append(rep.Results, row)
	}
	rep.Complete = len(rep.Results) == len(opts.paths)
	return rep
}

func inspectInput(parent context.Context, opts options, stdin io.Reader, folder, path string, index int, remaining int64, trust string, at time.Time, inspect inspector) (result, int64) {
	row := result{Index: index, Processing: "error", C2PA: check{Status: "not_checked"}, PDF: check{Status: "not_checked"}}
	ctx, cancel := context.WithTimeoutCause(parent, time.Minute, context.DeadlineExceeded)
	defer cancel()
	document := filepath.Join(folder, fmt.Sprintf("input-%d.pdf", index))
	file, err := stageInput(ctx, path, stdin, document, min(maxInput, remaining))
	if err != nil {
		row.Code = "input_unavailable"
		return row, 0
	}
	defer os.Remove(file.path)
	row.SHA256, row.Size = file.digest, file.size
	if !file.pdf {
		row.Code = "unsupported_format"
		return row, file.size
	}
	row.MediaType = "application/pdf"
	manifest, sidecarErr := stageManifest(ctx, path, opts.manifest, document+".c2pa", min(8<<20, remaining-file.size))
	if manifest.path != "" {
		defer os.Remove(manifest.path)
	}
	row.SidecarDigest = manifest.digest
	row.C2PA, row.PDF, err = inspect(ctx, document, manifest.path, trust, at)
	completeRow(&row, err, sidecarErr)
	return row, file.size + manifest.size
}

func completeRow(row *result, engineErr, sidecarErr error) {
	if sidecarErr != nil && row.C2PA.Status == "not_found" {
		row.C2PA.Status = "indeterminate"
		row.C2PA.Codes = append(row.C2PA.Codes, "sidecar_unavailable")
		row.Code = "sidecar_unavailable"
		return
	}
	if engineErr != nil {
		row.Code = "engine_error"
		return
	}
	row.Processing = "completed"
}

func reportExit(ctx context.Context, rep report) int {
	if errors.Is(ctx.Err(), context.Canceled) {
		return 130
	}
	if !rep.Complete || slices.ContainsFunc(rep.Results, func(row result) bool { return row.Processing == "error" }) {
		return 1
	}
	return 0
}

func writeReport(out io.Writer, format string, rep report) error {
	if format == "json" {
		return json.MarshalWrite(out, rep)
	}
	for _, row := range rep.Results {
		if _, err := fmt.Fprintf(out, "[%d] %s C2PA=%s PDF=%s %s\n", row.Index, row.Processing, describeCheck(row.C2PA), describeCheck(row.PDF), row.Code); err != nil {
			return err
		}
		for index, sig := range row.PDF.Signatures {
			if _, err := fmt.Fprintf(out, "  signature %d: %s %s %s\n", index+1, sig.Status, sig.CurrentRevision, sig.Code); err != nil {
				return err
			}
		}
	}
	return nil
}

func describeCheck(result check) string {
	if len(result.Codes) == 0 {
		return result.Status
	}
	return result.Status + " (" + strings.Join(result.Codes, ", ") + ")"
}
