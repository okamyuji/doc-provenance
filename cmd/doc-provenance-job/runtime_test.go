package main

import (
	"context"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const metadataURL = "http://169.254.170.2/v4/mock-container-id"
const credentialPath = "/v2/credentials/12345678-1234-1234-1234-123456789012"

func TestRuntimeRejectsUnverifiedIdentity(t *testing.T) {
	env := map[string]string{
		"DOCPROV_IMAGE_DIGEST": "sha256:" + strings.Repeat("a", 64), "AWS_REGION": "ap-northeast-1",
		"AWS_CONTAINER_CREDENTIALS_RELATIVE_URI": credentialPath, "ECS_CONTAINER_METADATA_URI_V4": metadataURL,
	}
	noLaunch := func(context.Context, string, []string, ...string) ([]byte, int, error) {
		t.Fatal("started command before establishing ECS identity")
		return nil, 0, nil
	}
	for _, tc := range []struct{ name, replacement string }{
		{"ECS_CONTAINER_METADATA_URI_V4", ""},
		{"ECS_CONTAINER_METADATA_URI_V4", "http://169.254.170.2.evil.example/v4/x"},
		{"ECS_CONTAINER_METADATA_URI_V4", "http://169.254.170.2/v4/x/task"},
		{"ECS_CONTAINER_METADATA_URI_V4", "http://169.254.170.2/v4/x?query"},
		{"AWS_CONTAINER_CREDENTIALS_RELATIVE_URI", "/v2/credentials/../../other"},
		{"AWS_REGION", "not/region"},
	} {
		old := env[tc.name]
		env[tc.name] = tc.replacement
		exit := productionCLI(t.Context(), nil, func(key string) string { return env[key] }, io.Discard, t.TempDir(),
			func(context.Context, string) (string, error) {
				t.Fatalf("read metadata with invalid source %s", tc.name)
				return "", nil
			}, noLaunch)
		if exit != 1 {
			t.Fatalf("invalid runtime %s: exit %d", tc.name, exit)
		}
		env[tc.name] = old
	}
	image := env["DOCPROV_IMAGE_DIGEST"]
	for _, tc := range []struct {
		actual string
		err    error
	}{
		{"", nil}, {"repository:tag", nil}, {"repository@sha256:" + strings.Repeat("b", 64), nil},
		{"@" + image, nil}, {"repository@" + image, errors.New("metadata read failed")},
	} {
		exit := productionCLI(t.Context(), nil, func(key string) string { return env[key] }, io.Discard, t.TempDir(),
			func(_ context.Context, endpoint string) (string, error) {
				if endpoint != metadataURL {
					t.Fatalf("wrong endpoint: %s", endpoint)
				}
				return tc.actual, tc.err
			}, noLaunch)
		if exit != 1 {
			t.Fatalf("unverified image %q (%v): exit %d", tc.actual, tc.err, exit)
		}
	}
}

func TestRuntimeLaunchesOnlyFixedEnvironments(t *testing.T) {
	digest := "sha256:" + strings.Repeat("a", 64)
	stage := t.TempDir()
	env := map[string]string{
		"DOCPROV_INPUT_BUCKET": "in", "DOCPROV_OUTPUT_BUCKET": "out", "DOCPROV_INPUT_PREFIX": "input/", "DOCPROV_OUTPUT_PREFIX": "result/",
		"DOCPROV_IMAGE_DIGEST": digest, "AWS_REGION": "ap-northeast-1",
		"AWS_CONTAINER_CREDENTIALS_RELATIVE_URI": credentialPath, "ECS_CONTAINER_METADATA_URI_V4": metadataURL,
		"AWS_ENDPOINT_URL": "https://wrong.example", "HTTP_PROXY": "https://wrong.example", "HOME": "/wrong/home",
		"AWS_ACCESS_KEY_ID": "ambient", "AWS_CONFIG_FILE": "/some/config",
		"DOCPROV_C2PA_ENGINE": "/wrong/c2pa", "DOCPROV_PDF_ENGINE": "/wrong/pdf", "TMPDIR": "/wrong/tmp",
	}
	launches := 0
	launch := func(_ context.Context, path string, cmdEnv []string, args ...string) ([]byte, int, error) {
		launches++
		for _, pair := range cmdEnv {
			if strings.Contains(pair, "wrong") || strings.Contains(pair, "ambient") || strings.Contains(pair, "/some/config") {
				t.Fatalf("inherited unexpected runtime value: %s", pair)
			}
		}
		switch path {
		case awsPath:
			if !slices.Contains(cmdEnv, "AWS_CONTAINER_CREDENTIALS_RELATIVE_URI="+credentialPath) ||
				!slices.Contains(cmdEnv, "AWS_REGION=ap-northeast-1") || !slices.Contains(cmdEnv, "AWS_CONFIG_FILE=/dev/null") ||
				!slices.Contains(cmdEnv, "HOME="+stage) {
				t.Fatalf("incomplete AWS environment: %v", cmdEnv)
			}
			if args[5] == "get-object" {
				out := args[len(args)-1]
				if !strings.HasPrefix(out, stage+string(os.PathSeparator)) {
					t.Fatalf("used non-owned workspace: %s", out)
				}
				if args[7] == "--key=input/request" {
					return nil, 0, os.WriteFile(out, []byte(`{"schema_version":1,"run_id":"`+exampleRun+`","inputs":[{"id":"first","key":"input/x","version_id":"v"}]}`), 0600)
				}
				return nil, 0, os.WriteFile(out, []byte("fixture"), 0600)
			}
			return nil, 0, nil
		case verifierPath:
			want := []string{
				"DOCPROV_C2PA_ENGINE=/opt/doc-provenance/c2pa/doc-provenance-c2pa",
				"DOCPROV_PDF_ENGINE=/usr/local/bin/doc-provenance-pdf",
				"TMPDIR=" + stage,
			}
			for _, item := range want {
				if !slices.Contains(cmdEnv, item) {
					t.Fatalf("verifier environment missing %s: %v", item, cmdEnv)
				}
			}
			if slices.Contains(cmdEnv, "AWS_CONTAINER_CREDENTIALS_RELATIVE_URI="+credentialPath) {
				t.Fatal("verifier inherited ECS credentials")
			}
			return []byte(`{"schema_version":1,"complete":true,"results":[{"index":1,"processing":"completed"}]}`), 0, nil
		}
		t.Fatalf("unexpected executable %s", path)
		return nil, 0, errors.New("unexpected")
	}
	args := []string{"--request-key", "input/request", "--request-version", "rv", "--run-id", exampleRun}
	if got := productionCLI(t.Context(), args, func(key string) string { return env[key] }, io.Discard, stage,
		func(context.Context, string) (string, error) { return "repository@" + digest, nil }, launch); got != 0 || launches != 4 {
		t.Fatalf("job exit %d, launches %d, workspace %s", got, launches, filepath.Base(stage))
	}
}

type metadataHTTP func(*http.Request) (*http.Response, error)

func (f metadataHTTP) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

func TestMetadataHTTPRejectsRedirectAndOversize(t *testing.T) {
	for _, tc := range []struct {
		name string
		code int
		body string
		want string
	}{
		{"image alone", 200, `{"Image":"repo@sha256:ok","ImageID":"sha256:different"}`, "repo@sha256:ok"},
		{"redirect", 302, "", ""},
		{"permission", 403, "", ""},
		{"malformed", 200, `{"Image":"valid"} {}`, ""},
		{"oversize", 200, `{"Image":"repo@sha256:some"}` + strings.Repeat(" ", 65537), ""},
		{"not an image", 200, `{"ImageID":"sha256:different"}`, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			transport := metadataHTTP(func(req *http.Request) (*http.Response, error) {
				calls++
				if req.Method != http.MethodGet || req.URL.String() != metadataURL {
					t.Fatalf("unintended metadata request: %v", req)
				}
				return &http.Response{
					StatusCode: tc.code,
					Header:     http.Header{"Location": {"http://wrong.example/"}},
					Body:       io.NopCloser(strings.NewReader(tc.body)),
				}, nil
			})
			image, err := fetchImage(t.Context(), metadataURL, transport)
			if calls != 1 || image != tc.want || (err == nil) != (tc.want != "") {
				t.Fatalf("calls %d, image %q, err %v", calls, image, err)
			}
		})
	}
}
