package main

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	json "encoding/json/v2"
)

func TestMetadataAcceptsExactLimitAndHasDeadline(t *testing.T) {
	body := `{"Image":"repo@sha256:good"}`
	transport := metadataHTTP(func(req *http.Request) (*http.Response, error) {
		deadline, ok := req.Context().Deadline()
		if remaining := time.Until(deadline); !ok || remaining < 2*time.Second || remaining > 3*time.Second {
			t.Fatalf("wrong metadata deadline: %v, set=%v", remaining, ok)
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body + strings.Repeat(" ", (64<<10)-len(body))))}, nil
	})
	if got, err := fetchImage(t.Context(), metadataURL, transport); got != "repo@sha256:good" || err != nil {
		t.Fatalf("limit-sized metadata: %q, %v", got, err)
	}
}

func TestStageDocumentAccountsForSidecar(t *testing.T) {
	ops := jobOps{fetch: func(_ context.Context, _, key, _, path string, limit int64) (int64, error) {
		wantLimit, size := int64(10), int64(8)
		if key == "input/sidecar" {
			wantLimit, size = 2, 2
			if !strings.HasSuffix(path, "document.pdf.c2pa") {
				t.Fatalf("bad sidecar path %s", path)
			}
		}
		if limit != wantLimit {
			t.Fatalf("%s received budget %d, want %d", key, limit, wantLimit)
		}
		return size, nil
	}}
	item := input{Key: "input/pdf", SidecarKey: "input/sidecar"}
	_, size, err := stageDocument(t.Context(), ops, "example", item, filepath.Join(t.TempDir(), "item"), 10)
	if err != nil || size != 10 {
		t.Fatalf("size=%d error=%v", size, err)
	}
}

func TestRequestCountAndReadbackEnvelopeBoundaries(t *testing.T) {
	path := filepath.Join(t.TempDir(), "test.json")
	write := func(data []byte) {
		t.Helper()
		if err := os.WriteFile(path, data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	var request jobRequest
	request.Schema, request.RunID = 1, exampleRun
	for i := range 33 {
		request.Inputs = append(request.Inputs, input{ID: fmt.Sprintf("id%d", i), Key: "input/a", Version: "v1"})
	}
	for _, n := range []int{33, 32, 0} {
		request.Inputs = request.Inputs[:n]
		data, err := json.Marshal(request)
		if err != nil {
			t.Fatal(err)
		}
		write(data)
		if _, err := readRequest(path, "input/", exampleRun); (err == nil) != (n == 32) {
			t.Fatalf("request inputs %d: %v", n, err)
		}
	}

	expected := savedIdentity{Request: "request", Image: "image", Trust: "trust"}
	var indices []map[string]int
	for i := range 33 {
		indices = append(indices, map[string]int{"index": i + 1})
	}
	for _, n := range []int{33, 32} {
		indices = indices[:n]
		body, err := json.Marshal(map[string]any{
			"schema_version": 1, "complete": true, "run_id": exampleRun, "results": indices,
			"request_identity": expected.Request, "image_digest": expected.Image, "trust_policy_sha256": expected.Trust,
		})
		if err != nil {
			t.Fatal(err)
		}
		if n == 32 {
			body = append(body, strings.Repeat(" ", maxResultSize-len(body))...)
		}
		write(body)
		if got := readExisting(path, expected); got != (n == 32) {
			t.Fatalf("readback with %d rows accepted=%t", n, got)
		}
		if n == 32 {
			write(append(body, ' '))
			if readExisting(path, expected) {
				t.Fatal("oversized readback was accepted")
			}
		}
	}
}

func TestCaptureAcceptsExactLimit(t *testing.T) {
	var out capture
	payload := make([]byte, 8<<20)
	if n, err := out.Write(payload); n != len(payload) || err != nil || out.overflow {
		t.Fatalf("exact limit was rejected: %d, %v", n, err)
	}
	if n, err := out.Write([]byte{1}); n != 0 || err == nil || !out.overflow {
		t.Fatalf("over-limit was accepted: %d, %v", n, err)
	}
}

func TestTrustFileLookupAndMissingFile(t *testing.T) {
	dir := t.TempDir()
	conf := filepath.Join(dir, "sample.json")
	if err := os.WriteFile(conf, []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	path, digest, err := readTrustFrom(dir, "sample")
	if err != nil || path != conf || digest != "44136fa355b3678a1146ad16f7e8649e94fb4fc21fe77e8310c060f61caaff8a" {
		t.Fatalf("trust identity %s %s %v", path, digest, err)
	}
	if path, digest, err = readTrustFrom(dir, "missing"); err == nil || path != "" || digest != "" {
		t.Fatalf("missing trust was accepted: %s %s %v", path, digest, err)
	}
}

func TestFinalReportLimit(t *testing.T) {
	dir := t.TempDir()
	published := 0
	ops := jobOps{publish: func(_ context.Context, bucket, key, path string) error {
		published++
		info, err := os.Stat(path)
		if err != nil || info.Size() != maxResultSize || bucket != "out" || key != "result/"+exampleRun+".json" {
			t.Fatalf("result size or destination invalid: %v %s %s %s", err, bucket, key, path)
		}
		return nil
	}}
	report := object{"result": stamp(strings.Repeat("a", maxResultSize-len(`{"result":""}`)))}
	config := settings{outputBucket: "out", outputPrefix: "result/"}
	if err := publishReport(t.Context(), ops, config, exampleRun, dir, report); err != nil || published != 1 {
		t.Fatalf("exact limit rejected: %v, %d calls", err, published)
	}
	report["result"] = stamp(strings.Repeat("a", maxResultSize+1-len(`{"result":""}`)))
	if err := publishReport(t.Context(), ops, config, exampleRun, dir, report); err == nil || published != 1 {
		t.Fatalf("oversized result published: %v, %d calls", err, published)
	}
}
