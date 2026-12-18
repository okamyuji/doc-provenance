package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	json "encoding/json/v2"
)

const exampleRun = "12345678-1234-4234-8234-123456789012"

func TestRunPreservesOrderAndPublishesConditionally(t *testing.T) {
	dir := t.TempDir()
	config := settings{
		inputBucket: "test-input", outputBucket: "test-output", inputPrefix: "input/", outputPrefix: "result/",
		image: "sha256:" + strings.Repeat("a", 64),
	}
	request := []byte(`{"schema_version":1,"run_id":"` + exampleRun + `","inputs":[{"id":"first","key":"input/arbitrary/one.pdf","version_id":"v1","sidecar_key":"input/one.c2pa","sidecar_version_id":"sv1"},{"id":"second","key":"input/two.pdf","version_id":"v2"},{"id":"third","key":"input/three.pdf","version_id":"v3"}]}`)
	var fetched []string
	fetch := func(_ context.Context, bucket, key, version, path string, _ int64) (int64, error) {
		if bucket != "test-input" {
			t.Fatalf("wrong bucket %s", bucket)
		}
		fetched = append(fetched, key+"="+version)
		if key == "input/two.pdf" {
			return 0, errors.New("offline")
		}
		data := []byte("%PDF-1.7 test")
		if key == "input/request.json" {
			data = request
		}
		return int64(len(data)), os.WriteFile(path, data, 0600)
	}
	verify := func(_ context.Context, args ...string) ([]byte, int, error) {
		if len(args) != 5 || !reflect.DeepEqual(args[:3], []string{"verify", "--format=json", "--"}) {
			t.Fatalf("verifier args: %q", args)
		}
		first := filepath.Join(dir, "input-1", "document.pdf")
		third := filepath.Join(dir, "input-3", "document.pdf")
		if args[3] != first || args[4] != third {
			t.Fatalf("unexpected staged paths: %q", args[3:])
		}
		if _, err := os.Stat(first + ".c2pa"); err != nil {
			t.Fatalf("sidecar not staged: %v", err)
		}
		return []byte(`{"schema_version":1,"complete":true,"tool_version":"v","results":[{"index":1,"processing":"completed"},{"index":2,"processing":"error","code":"engine_error"}]}`), 1, nil
	}
	var published bool
	publish := func(_ context.Context, bucket, key, path string) error {
		published = true
		if bucket != "test-output" || key != "result/"+exampleRun+".json" {
			t.Fatalf("wrong result target %s %s", bucket, key)
		}
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(data), "input/arbitrary") || strings.Contains(string(data), dir) {
			t.Fatalf("leaked input path: %s", data)
		}
		var report struct {
			Complete bool   `json:"complete"`
			RunID    string `json:"run_id"`
			Image    string `json:"image_digest"`
			Request  string `json:"request_identity"`
			Trust    string `json:"trust_policy_sha256"`
			Results  []struct {
				Index          int    `json:"index"`
				ID             string `json:"id"`
				Code           string `json:"code"`
				SidecarVersion string `json:"sidecar_version_id"`
			} `json:"results"`
		}
		if err := json.Unmarshal(data, &report); err != nil {
			t.Fatal(err)
		}
		if !report.Complete || report.RunID != exampleRun || report.Image != config.image || len(report.Request) != 64 || len(report.Trust) != 64 {
			t.Fatalf("missing report metadata: %+v", report)
		}
		if len(report.Results) != 3 {
			t.Fatalf("wrong number of results: %+v", report)
		}
		for seq, want := range []string{"first", "second", "third"} {
			if row := report.Results[seq]; row.Index != seq+1 || row.ID != want {
				t.Fatalf("bad order: %+v", report.Results)
			}
		}
		if report.Results[0].SidecarVersion != "sv1" || report.Results[1].SidecarVersion != "" {
			t.Fatalf("wrong sidecar references: %+v", report.Results)
		}
		if report.Results[1].Code != "input_fetch_failed" || report.Results[2].Code != "engine_error" {
			t.Fatalf("lost error: %+v", report.Results)
		}
		return nil
	}
	if err := execute(t.Context(), config, jobRef{"input/request.json", "r1", exampleRun}, dir, jobOps{fetch, verify, publish}); err != nil {
		t.Fatal(err)
	}
	if !published || !reflect.DeepEqual(fetched, []string{"input/request.json=r1", "input/arbitrary/one.pdf=v1", "input/one.c2pa=sv1", "input/two.pdf=v2", "input/three.pdf=v3"}) {
		t.Fatalf("published %t, fetched %q", published, fetched)
	}
}

func TestDecodeReportRejectsPartialOrMisordered(t *testing.T) {
	for _, data := range []string{
		`{"schema_version":1,"complete":false,"results":[{"index":1}]}`,
		`{"schema_version":1,"complete":true,"results":[]}`,
		`{"schema_version":2,"complete":true,"results":[{"index":1}]}`,
		`{"schema_version":1,"complete":true,"results":[{"index":2}]}`,
		`{"schema_version":1,"complete":true,"results":[{"index":1}]} {}`,
	} {
		if _, _, err := decodeReport([]byte(data), 1); err == nil {
			t.Fatalf("accepted %s", data)
		}
	}
}

func TestReadRequestRejectsUnsafeOrUnversionedEntries(t *testing.T) {
	for _, data := range []string{
		`{"schema_version":1,"run_id":"wrong","inputs":[{"id":"i","key":"input/x","version_id":"v"}]}`,
		`{"schema_version":1,"run_id":"` + exampleRun + `","trust_config":"../x","inputs":[{"id":"i","key":"input/x","version_id":"v"}]}`,
		`{"schema_version":1,"run_id":"` + exampleRun + `","inputs":[{"id":"i","key":"out/x","version_id":"v"}]}`,
		`{"schema_version":1,"run_id":"` + exampleRun + `","inputs":[{"id":"i","key":"input/x","version_id":"null"}]}`,
		`{"schema_version":1,"run_id":"` + exampleRun + `","inputs":[{"id":"i","key":"input/x","version_id":"v","sidecar_key":"input/x.c2pa"}]}`,
		`{"schema_version":1,"run_id":"` + exampleRun + `","inputs":[{"id":"i","key":"input/x","version_id":"v"},{"id":"i","key":"input/y","version_id":"v"}]}`,
	} {
		path := filepath.Join(t.TempDir(), "request.json")
		if err := os.WriteFile(path, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := readRequest(path, "input/", exampleRun); err == nil {
			t.Fatalf("accepted %s", data)
		}
	}
}

func TestCollectCarriesTheRemainingBudgetAcrossInputs(t *testing.T) {
	sizes := map[string]int64{"a": 500 << 20, "b": 1 << 20, "c": 1}
	var limits []int64
	ops := jobOps{fetch: func(_ context.Context, _, key, _, _ string, limit int64) (int64, error) {
		limits = append(limits, limit)
		return sizes[key], nil
	}}
	_, _, _ = collect(t.Context(), ops, "example", []input{{Key: "a"}, {Key: "b"}, {Key: "c"}}, t.TempDir())
	if want := []int64{64 << 20, 12 << 20, 11 << 20}; !reflect.DeepEqual(limits, want) {
		t.Fatalf("fetch budgets %v, want %v", limits, want)
	}
}

func TestVerifyRowsRejectsFailedExitAndMismatchedTrust(t *testing.T) {
	report := []byte(`{"schema_version":1,"complete":true,"trust_policy_sha256":"other","results":[{"index":1}]}`)
	for _, tc := range []struct {
		code int
		want string
	}{{2, "verifier_execution_failed"}, {0, "verifier_report_invalid"}} {
		ops := jobOps{verify: func(context.Context, ...string) ([]byte, int, error) { return report, tc.code, nil }}
		_, err := verifyRows(t.Context(), ops, "trust.json", "expected", []string{"p"}, []int{0}, make([]object, 1))
		if err == nil || err.Error() != tc.want {
			t.Fatalf("exit %d: error %v, want %s", tc.code, err, tc.want)
		}
	}
}
