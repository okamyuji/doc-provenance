package main

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	json "encoding/json/v2"
)

func TestCommandsPinVersionAndProtectResult(t *testing.T) {
	var calls [][]string
	dir := t.TempDir()
	in := filepath.Join(dir, "in.pdf")
	output := filepath.Join(dir, "result.json")
	ops := operations(func(_ context.Context, executable string, args ...string) ([]byte, int, error) {
		calls = append(calls, append([]string{executable}, args...))
		if executable == awsPath && args[5] == "get-object" {
			if err := os.WriteFile(args[len(args)-1], []byte("some-body"), 0600); err != nil {
				return nil, 0, err
			}
		}
		return nil, 0, nil
	})
	size, err := ops.fetch(t.Context(), "input-bucket", "input/x", "immutable", in, 9)
	if err != nil || size != 9 {
		t.Fatalf("download = %d, %v", size, err)
	}
	if _, err := ops.fetch(t.Context(), "input-bucket", "input/x", "immutable", in, 8); err == nil {
		t.Fatal("accepted oversized response")
	}
	before := len(calls)
	if _, err := ops.fetch(t.Context(), "input-bucket", "input/x", "immutable", in, 0); err == nil || len(calls) != before {
		t.Fatal("accepted expired budget")
	}
	if _, _, err := ops.verify(t.Context(), "verify"); err != nil {
		t.Fatal(err)
	}
	if err := ops.publish(t.Context(), "result-bucket", "result/u.json", output); err != nil {
		t.Fatal(err)
	}
	want := []string{"--bucket=input-bucket", "--key=input/x", "--version-id=immutable", "--range=bytes=0-9", in}
	if !reflect.DeepEqual(calls[0][7:], want) {
		t.Fatalf("wrong get command: %q", calls[0])
	}
	if !reflect.DeepEqual(calls[len(calls)-2], []string{verifierPath, "verify"}) {
		t.Fatalf("wrong verifier command: %q", calls[len(calls)-2])
	}
	want = []string{"--bucket=result-bucket", "--key=result/u.json", "--body=" + output, "--if-none-match=*", "--content-type=application/json"}
	if !reflect.DeepEqual(calls[len(calls)-1][7:], want) {
		t.Fatalf("wrong put command: %q", calls[len(calls)-1])
	}
	err = awsCall(t.Context(), func(context.Context, string, ...string) ([]byte, int, error) {
		return nil, 1, nil
	}, "put-object")
	if err == nil {
		t.Fatal("S3 non-zero exit was ignored")
	}
}

func TestPerformReportsExitAndRestrictsOutput(t *testing.T) {
	for _, tc := range []struct {
		path, script, output string
		code                 int
		err                  bool
	}{
		{"/bin/sh", "printf hi; exit 1", "hi", 1, false},
		{"/bin/sh", "printf hi", "hi", 0, false},
		{"/missing", "", "", 0, true},
		{"/bin/sh", "/usr/bin/head -c 8388609 /dev/zero", "", -1, true},
	} {
		output, status, err := runProcess(t.Context(), tc.path, []string{"PATH=/usr/bin:/bin"}, "-c", tc.script)
		if string(output) != tc.output || status != tc.code || (err != nil) != tc.err {
			t.Fatalf("%s %s = %d, %v, len %d", tc.path, tc.script, status, err, len(output))
		}
	}
}

func TestCLIRejectsInvalidConfigurationAndArguments(t *testing.T) {
	env := map[string]string{
		"DOCPROV_INPUT_BUCKET": "in", "DOCPROV_OUTPUT_BUCKET": "out",
		"DOCPROV_INPUT_PREFIX": "input/", "DOCPROV_OUTPUT_PREFIX": "result/",
		"DOCPROV_IMAGE_DIGEST": "sha256:" + strings.Repeat("a", 64),
	}
	lookup := func(key string) string { return env[key] }
	args := []string{"--request-key", "input/job", "--request-version", "v", "--run-id", exampleRun}
	ops := jobOps{fetch: func(context.Context, string, string, string, string, int64) (int64, error) {
		return 0, errors.New("lost connection")
	}}
	if status := executeCLI(t.Context(), args, lookup, io.Discard, ops, t.TempDir()); status != 1 {
		t.Fatalf("runtime error code %d", status)
	}
	for _, args := range [][]string{
		{"--external"},
		{"--request-key", "other/job", "--request-version", "v", "--run-id", exampleRun},
		{"--request-key", "input/job", "--request-version", "v", "--run-id", "wrong"},
		append(append([]string{}, args...), "surprise"),
	} {
		if status := executeCLI(t.Context(), args, lookup, io.Discard, ops, t.TempDir()); status != 2 {
			t.Fatalf("bad args %v code %d", args, status)
		}
	}
	for _, key := range []string{"DOCPROV_INPUT_BUCKET", "DOCPROV_OUTPUT_BUCKET", "DOCPROV_INPUT_PREFIX", "DOCPROV_OUTPUT_PREFIX", "DOCPROV_IMAGE_DIGEST"} {
		previous := env[key]
		delete(env, key)
		if status := executeCLI(t.Context(), args, lookup, io.Discard, ops, t.TempDir()); status != 2 {
			t.Fatalf("missing %s code %d", key, status)
		}
		env[key] = previous
	}
}

func TestAllFetchFailuresStillProduceCompleteReport(t *testing.T) {
	var called bool
	ops := jobOps{
		fetch: func(context.Context, string, string, string, string, int64) (int64, error) {
			return 0, errors.New("offline")
		},
		verify: func(context.Context, ...string) ([]byte, int, error) {
			called = true
			return nil, 0, nil
		},
	}
	request := jobRequest{Inputs: []input{{ID: "first", Version: "v1"}}}
	report, err := runInputs(t.Context(), ops, settings{}, request, t.TempDir(), "", "-")
	if err != nil || called || string(report["complete"]) != "true" {
		t.Fatalf("complete=%s verify called %t, error %v", report["complete"], called, err)
	}
	var rows []struct {
		Index int    `json:"index"`
		Code  string `json:"code"`
	}
	if err := json.Unmarshal(report["results"], &rows); err != nil || len(rows) != 1 || rows[0].Index != 1 || rows[0].Code != "input_fetch_failed" {
		t.Fatalf("fetch errors not reported: %s %v", report["results"], err)
	}
}

func TestReplayIdentityAndTrustCheck(t *testing.T) {
	expected := savedIdentity{Request: "r", Image: "i", Trust: "t"}
	if !expected.matches(expected) {
		t.Fatal("identical report could not be reused")
	}
	for _, other := range []savedIdentity{{"x", "i", "t"}, {"r", "x", "t"}, {"r", "i", "x"}} {
		if other.matches(expected) {
			t.Fatalf("mismatched report was reused: %+v", other)
		}
	}
	checked := object{"trust_policy_sha256": stamp("t")}
	if !reportTrustMatches(checked, "/trust", "t") || reportTrustMatches(checked, "/trust", "x") || reportTrustMatches(checked, "", "t") {
		t.Fatal("invalid trust-policy comparison")
	}
}

func TestCheckResultBeforeReusingExistingOutput(t *testing.T) {
	request, trust := strings.Repeat("a", 64), strings.Repeat("b", 64)
	image := "sha256:" + strings.Repeat("c", 64)
	path := filepath.Join(t.TempDir(), "result.json")
	write := func(value string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(value), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write(`{"schema_version":1,"complete":true,"run_id":"` + exampleRun + `","results":[{"index":1}],"request_identity":"` + request +
		`","image_digest":"` + image + `","trust_policy_sha256":"` + trust + `"}`)
	check := func(args ...string) int {
		return productionCLI(t.Context(), args, func(string) string { return "" }, io.Discard, "", nil, nil)
	}
	args := []string{"check-result", path, request, image, trust}
	if status := check(args...); status != 0 {
		t.Fatalf("same result exit = %d", status)
	}
	wrong := strings.Repeat("d", 64)
	for i, value := range []string{wrong, "sha256:" + wrong, wrong} {
		different := append([]string{}, args...)
		different[i+2] = value
		if status := check(different...); status != 1 {
			t.Fatalf("mismatched identity component %d exit = %d", i, status)
		}
	}
	for _, envelope := range []string{
		`{"schema_version":1,"complete":false,"run_id":"` + exampleRun + `","results":[{"index":1}]`,
		`{"schema_version":1,"complete":true,"results":[{"index":1}]`,
		`{"schema_version":1,"complete":true,"run_id":"wrong","results":[{"index":1}]`,
		`{"schema_version":1,"complete":true,"run_id":"` + exampleRun + `","results":[]`,
		`{"schema_version":1,"complete":true,"run_id":"` + exampleRun + `","results":[{"index":2}]`,
	} {
		write(envelope + `,"request_identity":"` + request + `","image_digest":"` + image +
			`","trust_policy_sha256":"` + trust + `"}`)
		if status := check(args...); status != 1 {
			t.Fatalf("incomplete output %s exit = %d", envelope, status)
		}
	}
	if status := check("check-result"); status != 2 {
		t.Fatalf("incomplete arguments exit = %d", status)
	}
}
