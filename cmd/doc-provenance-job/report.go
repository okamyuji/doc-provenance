package main

import (
	"errors"
	"fmt"
	"io"
	"os"

	"doc-provenance/internal/decision"
	"encoding/json/jsontext"
	json "encoding/json/v2"
)

const maxResultSize = 16 << 20

type object = map[string]jsontext.Value

func decodeReport(data []byte, count int) (object, []object, error) {
	var head object
	if err := json.Unmarshal(data, &head); err != nil {
		return nil, nil, err
	}
	var envelope struct {
		Schema   int      `json:"schema_version"`
		Complete bool     `json:"complete"`
		Results  []object `json:"results"`
	}
	if err := json.Unmarshal(data, &envelope); err != nil {
		return nil, nil, err
	}
	if envelope.Schema != 1 || !envelope.Complete || len(envelope.Results) != count {
		return nil, nil, errors.New("incomplete or incompatible verifier report")
	}
	for i, item := range envelope.Results {
		var index int
		if err := json.Unmarshal(item["index"], &index); err != nil || index != i+1 {
			return nil, nil, errors.New("verifier report is out of order")
		}
	}
	return head, envelope.Results, nil
}

type savedIdentity struct {
	Request string `json:"request_identity"`
	Image   string `json:"image_digest"`
	Trust   string `json:"trust_policy_sha256"`
}

func (existing savedIdentity) matches(expected savedIdentity) bool {
	return decision.Reusable(existing.Request == expected.Request, existing.Image == expected.Image, existing.Trust == expected.Trust)
}

func checkExisting(args []string, stderr io.Writer) int {
	if len(args) != 4 || !digest.MatchString("sha256:"+args[1]) ||
		!digest.MatchString(args[2]) || !digest.MatchString("sha256:"+args[3]) {
		fmt.Fprintln(stderr, "usage: doc-provenance-job check-result PATH REQUEST_HASH IMAGE_DIGEST TRUST_HASH")
		return 2
	}
	if !readExisting(args[0], savedIdentity{Request: args[1], Image: args[2], Trust: args[3]}) {
		fmt.Fprintln(stderr, "result is incomplete or does not match")
		return 1
	}
	return 0
}

func readExisting(path string, expected savedIdentity) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxResultSize+1))
	if err != nil || len(data) > maxResultSize {
		return false
	}
	var existing struct {
		RunID   string   `json:"run_id"`
		Results []object `json:"results"`
		savedIdentity
	}
	if err := json.Unmarshal(data, &existing); err != nil || !runID.MatchString(existing.RunID) ||
		len(existing.Results) == 0 || len(existing.Results) > 32 {
		return false
	}
	_, _, err = decodeReport(data, len(existing.Results))
	return err == nil && existing.savedIdentity.matches(expected)
}

func stamp(value any) jsontext.Value {
	// Every caller uses only strings, integers, booleans, or decoded JSON values.
	data, err := json.Marshal(value)
	if err != nil {
		panic(err)
	}
	return data
}

func attach(row object, index int, item input) {
	row["index"] = stamp(index)
	row["id"] = stamp(item.ID)
	row["version_id"] = stamp(item.Version)
	if item.SidecarVersion != "" {
		row["sidecar_version_id"] = stamp(item.SidecarVersion)
	}
}

func failedItem() object {
	return object{
		"processing":    jsontext.Value(`"error"`),
		"code":          jsontext.Value(`"input_fetch_failed"`),
		"c2pa":          jsontext.Value(`{"status":"not_checked","codes":[],"signatures":[]}`),
		"pdf_signature": jsontext.Value(`{"status":"not_checked","codes":[],"signatures":[]}`),
	}
}
