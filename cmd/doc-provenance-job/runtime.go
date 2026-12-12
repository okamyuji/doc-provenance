package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"
	"time"

	json "encoding/json/v2"
)

const workspace = "/work"

var (
	regionName     = regexp.MustCompile(`^[a-z]{2}(-[a-z]+)+-[1-9][0-9]?$`)
	credentialsURI = regexp.MustCompile(`^/v2/credentials/[A-Za-z0-9_-]{1,128}$`)
	metadataURI    = regexp.MustCompile(`^http://169\.254\.170\.2/v4/[A-Za-z0-9_-]{1,128}$`)
)

type commandRunner func(context.Context, string, []string, ...string) ([]byte, int, error)
type metadataReader func(context.Context, string) (string, error)

type ecsRuntime struct {
	region, credentials, metadata, image, workspace string
}

func productionCLI(ctx context.Context, args []string, lookup func(string) string, stderr io.Writer, work string, metadata metadataReader, launch commandRunner) int {
	if len(args) > 0 && args[0] == "check-result" {
		return checkExisting(args[1:], stderr)
	}
	runtime := ecsRuntime{
		region: lookup("AWS_REGION"), credentials: lookup("AWS_CONTAINER_CREDENTIALS_RELATIVE_URI"),
		metadata: lookup("ECS_CONTAINER_METADATA_URI_V4"), image: lookup("DOCPROV_IMAGE_DIGEST"), workspace: work,
	}
	if !runtime.confirm(ctx, metadata) {
		fmt.Fprintln(stderr, "ECS runtime or image identity unavailable")
		return 1
	}
	ops := operations(func(ctx context.Context, path string, args ...string) ([]byte, int, error) {
		return launch(ctx, path, runtime.childEnvironment(path), args...)
	})
	return executeCLI(ctx, args, lookup, stderr, ops, work)
}

func (r ecsRuntime) confirm(ctx context.Context, metadata metadataReader) bool {
	if !regionName.MatchString(r.region) || !credentialsURI.MatchString(r.credentials) ||
		!metadataURI.MatchString(r.metadata) || !digest.MatchString(r.image) {
		return false
	}
	actual, err := metadata(ctx, r.metadata)
	repository, digest, found := strings.CutLast(actual, "@")
	return err == nil && found && repository != "" && digest == r.image
}

func (r ecsRuntime) childEnvironment(path string) []string {
	base := []string{"PATH=/usr/bin:/bin", "LANG=C", "TMPDIR=" + r.workspace}
	if path == awsPath {
		return append(base,
			"HOME="+r.workspace,
			"AWS_REGION="+r.region, "AWS_DEFAULT_REGION="+r.region,
			"AWS_CONTAINER_CREDENTIALS_RELATIVE_URI="+r.credentials,
			"AWS_CONFIG_FILE=/dev/null", "AWS_SHARED_CREDENTIALS_FILE=/dev/null", "AWS_EC2_METADATA_DISABLED=true",
		)
	}
	return append(base,
		"DOCPROV_C2PA_ENGINE=/opt/doc-provenance/c2pa/doc-provenance-c2pa",
		"DOCPROV_PDF_ENGINE=/usr/local/bin/doc-provenance-pdf",
	)
}

func readECSImage(ctx context.Context, endpoint string) (string, error) {
	return fetchImage(ctx, endpoint, &http.Transport{
		DisableKeepAlives: true, MaxResponseHeaderBytes: 32 << 10,
	})
}

func fetchImage(ctx context.Context, endpoint string, transport http.RoundTripper) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return "", err
	}
	client := http.Client{
		Transport: transport, Timeout: 3 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	res, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return "", errors.New("ECS metadata status invalid")
	}
	const maxMetadata = 64 << 10
	data, err := io.ReadAll(io.LimitReader(res.Body, maxMetadata+1))
	if err != nil || len(data) > maxMetadata {
		return "", errors.New("ECS metadata response invalid")
	}
	var result struct {
		Image string `json:"Image"`
	}
	if err := json.Unmarshal(data, &result); err != nil || result.Image == "" {
		return "", errors.New("ECS metadata image unavailable")
	}
	return result.Image, nil
}
