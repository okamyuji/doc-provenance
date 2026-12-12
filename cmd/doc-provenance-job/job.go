package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	json "encoding/json/v2"
)

type jobOps struct {
	fetch   func(context.Context, string, string, string, string, int64) (int64, error)
	verify  func(context.Context, ...string) ([]byte, int, error)
	publish func(context.Context, string, string, string) error
}

func execute(ctx context.Context, config settings, ref jobRef, dir string, ops jobOps) error {
	path := filepath.Join(dir, "request.json")
	if _, err := ops.fetch(ctx, config.inputBucket, ref.key, ref.version, path, 1<<20); err != nil {
		return errors.New("request_fetch_failed")
	}
	request, err := readRequest(path, config.inputPrefix, ref.id)
	if err != nil {
		return errors.New("request_invalid")
	}
	trust, trustHash, err := readTrust(request.Trust)
	if err != nil {
		return errors.New("trust_unavailable")
	}
	report, err := runInputs(ctx, ops, config, request, dir, trust, trustHash)
	if err != nil {
		return err
	}
	report["run_id"] = stamp(ref.id)
	report["request_identity"] = stamp(requestIdentity(config.inputBucket, ref))
	report["image_digest"] = stamp(config.image)
	report["trust_policy_sha256"] = stamp(trustHash)
	return publishReport(ctx, ops, config, ref.id, dir, report)
}

func publishReport(ctx context.Context, ops jobOps, config settings, id, dir string, report object) error {
	data, err := json.Marshal(report)
	if err != nil || len(data) > maxResultSize {
		return errors.New("report_encoding_failed")
	}
	resultPath := filepath.Join(dir, "result.json")
	if err := os.WriteFile(resultPath, data, 0600); err != nil {
		return errors.New("report_staging_failed")
	}
	if ctx.Err() != nil {
		return errors.New("job_canceled")
	}
	if err := ops.publish(ctx, config.outputBucket, config.outputPrefix+id+".json", resultPath); err != nil {
		return errors.New("result_publication_unconfirmed")
	}
	return nil
}

func runInputs(ctx context.Context, ops jobOps, config settings, request jobRequest, dir, trust, trustHash string) (object, error) {
	paths, positions, rows := collect(ctx, ops, config.inputBucket, request.Inputs, dir)
	if ctx.Err() != nil {
		return nil, errors.New("job_canceled")
	}
	head := object{
		"schema_version":    stamp(1),
		"complete":          stamp(true),
		"verification_time": stamp(time.Now().UTC().Format(time.RFC3339Nano)),
	}
	if len(paths) != 0 {
		var err error
		head, err = verifyRows(ctx, ops, trust, trustHash, paths, positions, rows)
		if err != nil {
			return nil, err
		}
	}
	for i, row := range rows {
		attach(row, i+1, request.Inputs[i])
	}
	head["results"] = stamp(rows)
	return head, nil
}

func collect(ctx context.Context, ops jobOps, bucket string, inputs []input, dir string) (paths []string, positions []int, rows []object) {
	rows = make([]object, len(inputs))
	remaining := int64(512 << 20)
	for index, item := range inputs {
		if ctx.Err() != nil {
			break
		}
		folder := filepath.Join(dir, fmt.Sprintf("input-%d", index+1))
		path, size, err := stageDocument(ctx, ops, bucket, item, folder, remaining)
		if err != nil {
			rows[index] = failedItem()
			_ = os.RemoveAll(folder)
			continue
		}
		remaining -= size
		paths = append(paths, path)
		positions = append(positions, index)
	}
	return
}

func stageDocument(ctx context.Context, ops jobOps, bucket string, item input, dir string, remaining int64) (string, int64, error) {
	if err := os.Mkdir(dir, 0700); err != nil {
		return "", 0, err
	}
	path := filepath.Join(dir, "document.pdf")
	size, err := ops.fetch(ctx, bucket, item.Key, item.Version, path, min(remaining, 64<<20))
	if err != nil {
		return "", 0, err
	}
	if item.SidecarKey == "" {
		return path, size, nil
	}
	sidecar, err := ops.fetch(ctx, bucket, item.SidecarKey, item.SidecarVersion, path+".c2pa", min(remaining-size, 8<<20))
	return path, size + sidecar, err
}

func verifyRows(ctx context.Context, ops jobOps, trust, trustHash string, paths []string, positions []int, rows []object) (object, error) {
	args := []string{"verify", "--format=json"}
	if trust != "" {
		args = append(args, "--trust-config", trust)
	}
	args = append(append(args, "--"), paths...)
	data, code, err := ops.verify(ctx, args...)
	if err != nil || (code != 0 && code != 1) {
		return nil, errors.New("verifier_execution_failed")
	}
	head, checked, err := decodeReport(data, len(paths))
	if err != nil || !reportTrustMatches(head, trust, trustHash) {
		return nil, errors.New("verifier_report_invalid")
	}
	for i, index := range positions {
		rows[index] = checked[i]
	}
	return head, nil
}

func reportTrustMatches(head object, trust, digest string) bool {
	if trust == "" {
		return len(head["trust_policy_sha256"]) == 0
	}
	var actual string
	return json.Unmarshal(head["trust_policy_sha256"], &actual) == nil && actual == digest
}
