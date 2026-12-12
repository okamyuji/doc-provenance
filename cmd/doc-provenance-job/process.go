package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"time"
)

const awsPath = "/usr/local/bin/aws"
const verifierPath = "/usr/local/bin/doc-provenance"

type performer func(context.Context, string, ...string) ([]byte, int, error)

func operations(call performer) jobOps {
	return jobOps{
		fetch: func(ctx context.Context, bucket, key, version, path string, limit int64) (int64, error) {
			return fetchObject(ctx, call, bucket, key, version, path, limit)
		},
		verify: func(ctx context.Context, args ...string) ([]byte, int, error) {
			return call(ctx, verifierPath, args...)
		},
		publish: func(ctx context.Context, bucket, key, path string) error {
			return awsCall(ctx, call, "put-object", "--bucket="+bucket, "--key="+key, "--body="+path,
				"--if-none-match=*", "--content-type=application/json")
		},
	}
}

func fetchObject(ctx context.Context, call performer, bucket, key, version, path string, limit int64) (int64, error) {
	if limit <= 0 {
		return 0, errors.New("input_limit")
	}
	if err := awsCall(ctx, call, "get-object", "--bucket="+bucket, "--key="+key, "--version-id="+version,
		fmt.Sprintf("--range=bytes=0-%d", limit), path); err != nil {
		return 0, err
	}
	info, err := os.Stat(path)
	if err != nil {
		return 0, err
	}
	if info.Size() > limit {
		return 0, errors.New("input_limit")
	}
	return info.Size(), nil
}

func awsCall(ctx context.Context, call performer, operation string, args ...string) error {
	options := []string{"--no-cli-pager", "--no-cli-auto-prompt", "--cli-connect-timeout=5", "--cli-read-timeout=20", "s3api", operation}
	if _, code, err := call(ctx, awsPath, append(options, args...)...); err != nil || code != 0 {
		return errors.New("s3_operation_failed")
	}
	return nil
}

type capture struct {
	data     bytes.Buffer
	overflow bool
}

func (c *capture) Write(p []byte) (int, error) {
	if len(p) > (8<<20)-c.data.Len() {
		c.overflow = true
		return 0, errors.New("command_output_limit")
	}
	return c.data.Write(p)
}

func runProcess(ctx context.Context, path string, env []string, args ...string) ([]byte, int, error) {
	cmd := exec.CommandContext(ctx, path, args...)
	cmd.Env = env
	cmd.WaitDelay = time.Second
	var out capture
	cmd.Stdout = &out
	err := cmd.Run()
	if out.overflow {
		return nil, -1, errors.New("command_output_limit")
	}
	if exit, ok := errors.AsType[*exec.ExitError](err); ok {
		return out.data.Bytes(), exit.ExitCode(), nil
	}
	return out.data.Bytes(), 0, err
}
