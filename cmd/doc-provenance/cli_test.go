package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	json "encoding/json/v2"
)

func inspectFixture(t *testing.T) inspector {
	return func(_ context.Context, path, manifest, trust string, at time.Time) (check, check, error) {
		t.Helper()
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if string(data) != "%PDF-1.7\npayload" || at.IsZero() {
			t.Fatalf("unexpected staged data %q or time %v", data, at)
		}
		if manifest != "" {
			data, err := os.ReadFile(manifest)
			if err != nil || string(data) != "sidecar" {
				t.Fatalf("sidecar %q, err %v", data, err)
			}
		}
		if trust != "" {
			data, err := os.ReadFile(trust)
			if err != nil || string(data) != "{}" {
				t.Fatalf("trust %q, err %v", data, err)
			}
		}
		return check{Status: "not_found", Codes: []string{"manifest_not_found"}}, check{Status: "inspected", Signatures: []signature{{Status: "untrusted"}}}, nil
	}
}

func writeInput(t *testing.T, path, data string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
}

func TestVerifyMixedResultsAndSharedHash(t *testing.T) {
	dir := t.TempDir()
	input := filepath.Join(dir, "statement.pdf")
	writeInput(t, input, "%PDF-1.7\npayload")
	writeInput(t, input+".c2pa", "sidecar")
	writeInput(t, filepath.Join(dir, "statement.c2pa"), "wrong fallback")
	trust := filepath.Join(dir, "trust.json")
	writeInput(t, trust, "{}")
	var stdout, stderr bytes.Buffer
	args := []string{"verify", "--format=json", "--trust-config", trust, input, filepath.Join(dir, "missing.pdf"), "-"}
	code := run(t.Context(), args, strings.NewReader("%PDF-1.7\npayload"), &stdout, &stderr, inspectFixture(t))
	var report report
	if err := json.Unmarshal(stdout.Bytes(), &report); err != nil {
		t.Fatal(err, stdout.String(), stderr.String())
	}
	if code != 1 || !report.Complete || report.Schema != 1 || len(report.Results) != 3 || report.TrustDigest == "" {
		t.Fatalf("code %d report %+v", code, report)
	}
	want := sha256.Sum256([]byte("%PDF-1.7\npayload"))
	for _, index := range []int{0, 2} {
		row := report.Results[index]
		if row.Index != index+1 || row.SHA256 != hex.EncodeToString(want[:]) || row.Size != 16 || row.MediaType != "application/pdf" || row.C2PA.Status != "not_found" || len(row.PDF.Signatures) != 1 || row.PDF.Signatures[0].Status != "untrusted" {
			t.Fatalf("row %+v", row)
		}
	}
	if row := report.Results[1]; row.Index != 2 || row.Processing != "error" || row.Code != "input_unavailable" || row.C2PA.Status != "not_checked" {
		t.Fatalf("missing row %+v", row)
	}
	if report.Results[0].SidecarDigest == "" || report.Results[2].SidecarDigest != "" {
		t.Fatalf("unexpected sidecar attribution %+v", report.Results)
	}
}

func TestVerifyTextAndExplicitSidecar(t *testing.T) {
	manifest := filepath.Join(t.TempDir(), "explicit.c2pa")
	writeInput(t, manifest, "sidecar")
	var out bytes.Buffer
	code := run(t.Context(), []string{"verify", "--manifest", manifest, "-"}, strings.NewReader("%PDF-1.7\npayload"), &out, &out, inspectFixture(t))
	if code != 0 || !strings.Contains(out.String(), "C2PA=not_found") || !strings.Contains(out.String(), "signature 1: untrusted") || !strings.Contains(out.String(), "manifest_not_found") {
		t.Fatalf("code %d, output %q", code, out.String())
	}
}

func TestCLIRejectsMalformedArguments(t *testing.T) {
	for _, args := range [][]string{nil, {"bogus"}, {"verify"}, {"verify", "--unknown", "-"}, {"verify", "--format=xml", "-"}, {"verify", "-", "-"}, {"verify", "--manifest=sidecar", "a", "b"}} {
		if code := run(t.Context(), args, strings.NewReader(""), &bytes.Buffer{}, &bytes.Buffer{}, nil); code != 2 {
			t.Errorf("%v: code %d", args, code)
		}
	}
}

func TestUnsupportedAndEngineFailureAreReported(t *testing.T) {
	var out bytes.Buffer
	args := []string{"verify", "--format=json", "-"}
	if code := run(t.Context(), args, strings.NewReader("not pdf"), &out, &bytes.Buffer{}, nil); code != 1 || !strings.Contains(out.String(), "unsupported_format") {
		t.Fatalf("unsupported code %d, output %q", code, out.String())
	}
	out.Reset()
	fail := func(context.Context, string, string, string, time.Time) (check, check, error) {
		return check{Status: "indeterminate"}, check{Status: "not_checked"}, fmt.Errorf("private diagnostic")
	}
	if code := run(t.Context(), args, strings.NewReader("%PDF-1.7\npayload"), &out, &bytes.Buffer{}, fail); code != 1 || !strings.Contains(out.String(), "engine_error") || strings.Contains(out.String(), "private diagnostic") {
		t.Fatalf("engine code %d, output %q", code, out.String())
	}
}

func TestCanceledRunIsIncomplete(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	var out bytes.Buffer
	code := run(ctx, []string{"verify", "--format=json", "-"}, strings.NewReader(""), &out, &bytes.Buffer{}, nil)
	if code != 130 || !strings.Contains(out.String(), "\"complete\":false") {
		t.Fatalf("code %d, output %q", code, out.String())
	}
}

func TestInheritedPipe(t *testing.T) {
	if os.Getenv("DOCPROV_TEST_INHERITED_PIPE") == "1" {
		os.Exit(run(t.Context(), []string{"verify", "--format=json", "-"}, os.Stdin, os.Stdout, os.Stderr, inspectFixture(t)))
	}
	cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestInheritedPipe$")
	cmd.Env = append(os.Environ(), "DOCPROV_TEST_INHERITED_PIPE=1")
	cmd.Stdin = strings.NewReader("%PDF-1.7\npayload")
	out, err := cmd.CombinedOutput()
	if err != nil || !bytes.Contains(out, []byte(`"status":"not_found"`)) {
		t.Fatalf("inherited stdin: %v, %s", err, out)
	}
}

type failingOutput struct{}

func (failingOutput) Write([]byte) (int, error) { return 0, fmt.Errorf("closed output") }

func TestSetupAndOutputFailures(t *testing.T) {
	var diagnostics bytes.Buffer
	path := filepath.Join(t.TempDir(), "missing.json")
	args := []string{"verify", "--trust-config", path, "-"}
	if code := run(t.Context(), args, strings.NewReader(""), &bytes.Buffer{}, &diagnostics, nil); code != 2 ||
		!strings.Contains(diagnostics.String(), "trust configuration unavailable") || strings.Contains(diagnostics.String(), path) {
		t.Fatalf("code %d, diagnostics %q", code, diagnostics.String())
	}
	if code := run(t.Context(), []string{"verify", "--help"}, strings.NewReader(""), &bytes.Buffer{}, &diagnostics, nil); code != 0 {
		t.Fatalf("help code %d", code)
	}
	if code := run(t.Context(), []string{"verify", "-"}, strings.NewReader("%PDF-1.7\npayload"), failingOutput{}, &diagnostics, inspectFixture(t)); code != 1 || !strings.Contains(diagnostics.String(), "report output failed") {
		t.Fatalf("code %d, diagnostics %q", code, diagnostics.String())
	}
}

func TestStagingLimitsAndNoSymlinks(t *testing.T) {
	dir := t.TempDir()
	input := filepath.Join(dir, "input")
	link := filepath.Join(dir, "link")
	dest := filepath.Join(dir, "copy")
	writeInput(t, input, "%PDF-1.7\npayload")
	if err := os.Symlink(input, link); err != nil {
		t.Fatal(err)
	}
	if _, err := stagePath(t.Context(), link, dest, 64); err == nil {
		t.Fatal("symlink unexpectedly accepted")
	}
	if _, err := stagePath(t.Context(), input, dest, 15); err == nil {
		t.Fatal("oversize unexpectedly accepted")
	}
	if _, err := os.Stat(dest); !os.IsNotExist(err) {
		t.Fatalf("oversize copy remains: %v", err)
	}
	staged, err := stagePath(t.Context(), input, dest, 16)
	if err != nil || staged.size != 16 || !staged.pdf {
		t.Fatalf("staged %+v, err %v", staged, err)
	}
	if _, err := stagePath(t.Context(), input, dest, 16); err == nil {
		t.Fatal("existing destination was overwritten")
	}
}

func TestSidecarFailureDoesNotSkipPDF(t *testing.T) {
	dir := t.TempDir()
	input := filepath.Join(dir, "statement.pdf")
	writeInput(t, input, "%PDF-1.7\npayload")
	if err := os.Mkdir(input+".c2pa", 0700); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if code := run(t.Context(), []string{"verify", "--format=json", input}, strings.NewReader(""), &out, &bytes.Buffer{}, inspectFixture(t)); code != 1 {
		t.Fatalf("code %d, output %q", code, out.String())
	}
	var report report
	if err := json.Unmarshal(out.Bytes(), &report); err != nil {
		t.Fatal(err)
	}
	row := report.Results[0]
	if row.Code != "sidecar_unavailable" || row.C2PA.Status != "indeterminate" || row.PDF.Status != "inspected" {
		t.Fatalf("row %+v", row)
	}
}

func TestBatchLimitsIncludeSidecars(t *testing.T) {
	inputDir, stageDir := t.TempDir(), t.TempDir()
	first, second := filepath.Join(inputDir, "first.pdf"), filepath.Join(inputDir, "second.pdf")
	writeInput(t, first, "%PDF-1.7\npayload")
	writeInput(t, first+".c2pa", "sidecar")
	writeInput(t, second, "%PDF-1.7\npayload")
	opts := options{paths: []string{first, second}, format: "json"}
	r := inspectAll(t.Context(), opts, strings.NewReader(""), stageDir, staged{}, 38, inspectFixture(t))
	if r.Results[0].Processing != "completed" || r.Results[1].Code != "input_unavailable" {
		t.Fatalf("limit should be 39 bytes, got %+v", r.Results)
	}
	r = inspectAll(t.Context(), opts, strings.NewReader(""), stageDir, staged{}, 39, inspectFixture(t))
	if r.Results[0].Processing != "completed" || r.Results[1].Processing != "completed" {
		t.Fatalf("exact limit should pass, got %+v", r.Results)
	}
	rc, err := os.ReadDir(stageDir)
	if err != nil || len(rc) != 0 {
		t.Fatalf("temporary snapshot is not removed: %v %v", rc, err)
	}
	r = inspectAll(t.Context(), opts, strings.NewReader(""), stageDir, staged{}, 22, inspectFixture(t))
	if r.Results[0].Code != "sidecar_unavailable" || r.Results[1].Code != "input_unavailable" {
		t.Fatalf("sidecar should exceed limit, got %+v", r.Results)
	}
}

func TestMaximumInputCount(t *testing.T) {
	if err := validateArgs(options{format: "text", paths: make([]string, 32)}); err != nil {
		t.Fatal(err)
	}
	if err := validateArgs(options{format: "text", paths: make([]string, 33)}); err == nil {
		t.Fatal("accepted more than 32 files")
	}
}

type signatureOutput struct {
	first bool
}

func (out *signatureOutput) Write(b []byte) (int, error) {
	if out.first {
		return 0, io.ErrClosedPipe
	}
	out.first = true
	return len(b), nil
}

func TestReportPropagatesSignatureOutputError(t *testing.T) {
	r := report{Results: []result{{PDF: check{Signatures: []signature{{Status: "untrusted"}}}}}}
	if err := writeReport(&signatureOutput{}, "text", r); err != io.ErrClosedPipe {
		t.Fatalf("expected failure writing signature output, got %v", err)
	}
}

func TestFingerprintExactMaximumAndOverflow(t *testing.T) {
	path := filepath.Join(t.TempDir(), "snapshot")
	writeInput(t, path, "")
	if err := os.Truncate(path, maxInput); err != nil {
		t.Fatal(err)
	}
	if _, err := fingerprintFile(t.Context(), path); err != nil {
		t.Fatalf("exact maximum: %v", err)
	}
	if err := os.Truncate(path, maxInput+1); err != nil {
		t.Fatal(err)
	}
	if _, err := fingerprintFile(t.Context(), path); err == nil {
		t.Fatal("oversized snapshot accepted")
	}
}

func TestBatchLimitAccumulatesAcrossEveryInput(t *testing.T) {
	inputDir, stageDir := t.TempDir(), t.TempDir()
	var paths []string
	for _, name := range []string{"first.pdf", "second.pdf", "third.pdf"} {
		path := filepath.Join(inputDir, name)
		writeInput(t, path, "%PDF-1.7\npayload")
		paths = append(paths, path)
	}
	opts := options{paths: paths, format: "json"}
	r := inspectAll(t.Context(), opts, strings.NewReader(""), stageDir, staged{}, 48, inspectFixture(t))
	if r.Results[2].Processing != "completed" {
		t.Fatalf("three 16-byte inputs fit in 48 bytes, got %+v", r.Results)
	}
	r = inspectAll(t.Context(), opts, strings.NewReader(""), stageDir, staged{}, 47, inspectFixture(t))
	if r.Results[1].Processing != "completed" || r.Results[2].Code != "input_unavailable" {
		t.Fatalf("the third input exceeds 47 bytes, got %+v", r.Results)
	}
}

func TestOpenCheckedRefusesANonRegularFile(t *testing.T) {
	fifo := filepath.Join(t.TempDir(), "fifo")
	if err := syscall.Mkfifo(fifo, 0600); err != nil {
		t.Fatal(err)
	}
	if input, err := openChecked(fifo); err == nil {
		input.Close()
		t.Fatal("opened a FIFO as a regular input")
	}
}
