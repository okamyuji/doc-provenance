package main

import (
	"crypto/sha256"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	json "encoding/json/v2"
)

var (
	safeID = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,63}$`)
	digest = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)
	runID  = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)
)

type jobRef struct{ key, version, id string }

type settings struct {
	inputBucket, outputBucket, inputPrefix, outputPrefix, image string
}

type input struct {
	ID             string `json:"id"`
	Key            string `json:"key"`
	Version        string `json:"version_id"`
	SidecarKey     string `json:"sidecar_key"`
	SidecarVersion string `json:"sidecar_version_id"`
}

type jobRequest struct {
	Schema int     `json:"schema_version"`
	RunID  string  `json:"run_id"`
	Trust  string  `json:"trust_config"`
	Inputs []input `json:"inputs"`
}

func readSettings(lookup func(string) string) (settings, error) {
	config := settings{
		inputBucket:  lookup("DOCPROV_INPUT_BUCKET"),
		outputBucket: lookup("DOCPROV_OUTPUT_BUCKET"),
		inputPrefix:  lookup("DOCPROV_INPUT_PREFIX"),
		outputPrefix: lookup("DOCPROV_OUTPUT_PREFIX"),
		image:        lookup("DOCPROV_IMAGE_DIGEST"),
	}
	if config.inputBucket == "" || config.outputBucket == "" || !digest.MatchString(config.image) {
		return config, errors.New("missing bucket or invalid image digest")
	}
	if !strings.HasSuffix(config.inputPrefix, "/") || !strings.HasSuffix(config.outputPrefix, "/") {
		return config, errors.New("S3 prefixes must end with a slash")
	}
	return config, nil
}

func parseJob(args []string, prefix string) (jobRef, error) {
	var ref jobRef
	flags := flag.NewFlagSet("doc-provenance-job", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	flags.StringVar(&ref.key, "request-key", "", "versioned S3 request key")
	flags.StringVar(&ref.version, "request-version", "", "version of the S3 request")
	flags.StringVar(&ref.id, "run-id", "", "run UUID")
	if err := flags.Parse(args); err != nil {
		return ref, err
	}
	if flags.NArg() != 0 || !runID.MatchString(ref.id) || !validObject(prefix, ref.key, ref.version) {
		return ref, errors.New("invalid request key, version or run ID")
	}
	return ref, nil
}

func validObject(prefix, key, version string) bool {
	return strings.HasPrefix(key, prefix) && key != prefix && version != "" && version != "null"
}

func readRequest(path, prefix, expectedID string) (jobRequest, error) {
	var request jobRequest
	data, err := os.ReadFile(path)
	if err != nil {
		return request, err
	}
	if err := json.Unmarshal(data, &request, json.RejectUnknownMembers(true)); err != nil {
		return request, err
	}
	if request.Schema != 1 || request.RunID != expectedID || len(request.Inputs) == 0 || len(request.Inputs) > 32 {
		return request, errors.New("invalid request version, identity or input count")
	}
	if request.Trust != "" && !safeID.MatchString(request.Trust) {
		return request, errors.New("invalid trust configuration identifier")
	}
	seen := make(map[string]bool)
	for _, item := range request.Inputs {
		if err := validateInput(prefix, item, seen[item.ID]); err != nil {
			return request, err
		}
		seen[item.ID] = true
	}
	return request, nil
}

func validateInput(prefix string, item input, duplicate bool) error {
	if duplicate || !safeID.MatchString(item.ID) || !validObject(prefix, item.Key, item.Version) {
		return errors.New("invalid or repeated input identity")
	}
	if item.SidecarKey == "" && item.SidecarVersion == "" {
		return nil
	}
	if !validObject(prefix, item.SidecarKey, item.SidecarVersion) {
		return errors.New("invalid sidecar reference")
	}
	return nil
}

func readTrust(id string) (path, hash string, err error) {
	return readTrustFrom("/etc/doc-provenance/trust", id)
}

func readTrustFrom(dir, id string) (path, hash string, err error) {
	if id == "" {
		return "", fmt.Sprintf("%x", sha256.Sum256(nil)), nil
	}
	path = filepath.Join(dir, id+".json")
	data, err := os.ReadFile(path)
	if err != nil {
		return "", "", err
	}
	return path, fmt.Sprintf("%x", sha256.Sum256(data)), nil
}

func requestIdentity(bucket string, ref jobRef) string {
	hash := sha256.New()
	fmt.Fprintf(hash, "%d:%s%d:%s%d:%s", len(bucket), bucket, len(ref.key), ref.key, len(ref.version), ref.version)
	return fmt.Sprintf("%x", hash.Sum(nil))
}
