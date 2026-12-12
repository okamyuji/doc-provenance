package main

import (
	"bufio"
	"context"
	"errors"
	"io"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"time"

	"doc-provenance/internal/decision"
	json "encoding/json/v2"
)

var errWorker = errors.New("verification engine unavailable or invalid response")

type engines struct {
	c2pa  string
	pdf   string
	fetch func(context.Context, workerMessage) ([]byte, error)
}

type workerRequest struct {
	Type     string    `json:"type"`
	Version  int       `json:"version"`
	Path     string    `json:"path"`
	Manifest string    `json:"manifest_path,omitempty"`
	Trust    string    `json:"trust_config,omitempty"`
	At       time.Time `json:"verification_time"`
}

type workerMessage struct {
	EngineVersion string      `json:"engine_version"`
	Type          string      `json:"type"`
	Version       int         `json:"version"`
	Stage         string      `json:"stage"`
	Binding       string      `json:"binding"`
	Chain         string      `json:"chain"`
	Codes         []string    `json:"codes"`
	Signatures    []signature `json:"signatures"`
	Purpose       string      `json:"purpose"`
	Method        string      `json:"method"`
	URL           string      `json:"url"`
	Body          []byte      `json:"body"`
	ContentType   string      `json:"content_type"`
}

func (e engines) inspect(ctx context.Context, path, manifest, trust string, at time.Time) (check, check, error) {
	if e.fetch != nil {
		e.fetch = limitFetch(e.fetch)
	}
	req := workerRequest{Type: "verify", Version: 1, Path: path, Manifest: manifest, Trust: trust, At: at}
	snap, err := snapshot(ctx, path, manifest, trust)
	if err != nil {
		return changedSnapshot()
	}
	c2pa, c2paErr := e.c2paCheck(ctx, req)
	if !snap.unchanged(ctx) {
		return changedSnapshot()
	}
	req.Manifest = ""
	pdf, pdfErr := e.pdfCheck(ctx, req)
	if !snap.unchanged(ctx) {
		return changedSnapshot()
	}
	return c2pa, pdf, errors.Join(c2paErr, pdfErr)
}

func limitFetch(fetch func(context.Context, workerMessage) ([]byte, error)) func(context.Context, workerMessage) ([]byte, error) {
	remaining := 16
	return func(ctx context.Context, request workerMessage) ([]byte, error) {
		if remaining <= 0 {
			return nil, errWorker
		}
		remaining--
		return fetch(ctx, request)
	}
}

func changedSnapshot() (check, check, error) {
	result := check{Status: "not_checked", Codes: []string{"snapshot_changed"}}
	return result, result, errWorker
}

func (e engines) c2paCheck(ctx context.Context, req workerRequest) (check, error) {
	out, err := e.run(ctx, e.c2pa, req)
	if err != nil || !slices.Contains([]string{"missing", "blocked", "invalid", "valid"}, out.Stage) {
		return engineFailure()
	}
	return check{
		Status: decision.Classify(out.Stage, out.Binding, out.Chain), Manifest: out.Stage,
		Binding: out.Binding, Trust: out.Chain, Codes: out.Codes, EngineVersion: out.EngineVersion,
	}, nil
}

func (e engines) pdfCheck(ctx context.Context, req workerRequest) (check, error) {
	out, err := e.run(ctx, e.pdf, req)
	if err != nil {
		return engineFailure()
	}
	switch out.Stage {
	case "missing":
		if len(out.Signatures) == 0 {
			return check{Status: "not_found", Codes: out.Codes, EngineVersion: out.EngineVersion}, nil
		}
	case "blocked":
		return check{Status: "indeterminate", Codes: out.Codes, EngineVersion: out.EngineVersion}, nil
	case "valid":
		if len(out.Signatures) > 0 {
			return check{Status: "inspected", Codes: out.Codes, Signatures: out.Signatures, EngineVersion: out.EngineVersion}, nil
		}
	}
	return engineFailure()
}

func engineFailure() (check, error) {
	return check{Status: "not_checked", Codes: []string{"engine_unavailable_or_failed"}}, errWorker
}

func (e engines) run(ctx context.Context, executable string, req workerRequest) (workerMessage, error) {
	if !filepath.IsAbs(executable) {
		return workerMessage{}, errWorker
	}
	cmd := exec.CommandContext(ctx, executable)
	cmd.Dir = filepath.Dir(req.Path)
	cmd.Env = []string{"LANG=C", "PATH=/usr/bin:/bin", "TMPDIR=" + cmd.Dir}
	cmd.WaitDelay = time.Second
	in, err := cmd.StdinPipe()
	if err != nil {
		return workerMessage{}, err
	}
	defer in.Close()
	out, err := cmd.StdoutPipe()
	if err != nil {
		return workerMessage{}, err
	}
	defer out.Close()
	if err := cmd.Start(); err != nil {
		return workerMessage{}, err
	}
	stop := context.AfterFunc(ctx, func() {
		_ = in.Close()
		_ = out.Close()
	})
	defer stop()
	result, err := e.exchange(ctx, in, bufio.NewReaderSize(out, 1<<20), req)
	if err != nil {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		return workerMessage{}, err
	}
	if err := cmd.Wait(); err != nil {
		return workerMessage{}, err
	}
	return result, nil
}

func (e engines) exchange(ctx context.Context, in io.WriteCloser, out *bufio.Reader, req workerRequest) (workerMessage, error) {
	if err := sendMessage(in, req); err != nil {
		return workerMessage{}, err
	}
	for count := 0; count <= 16; count++ {
		line, err := out.ReadSlice('\n')
		if err != nil {
			return workerMessage{}, err
		}
		var message workerMessage
		if err := json.Unmarshal(line, &message, json.RejectUnknownMembers(true)); err != nil || message.Version != 1 {
			return workerMessage{}, errWorker
		}
		switch message.Type {
		case "result":
			return finishWorker(in, out, message)
		case "fetch":
			if count == 16 {
				return workerMessage{}, errWorker
			}
			if err := e.answerFetch(ctx, in, message); err != nil {
				return workerMessage{}, err
			}
		default:
			return workerMessage{}, errWorker
		}
	}
	return workerMessage{}, errWorker
}

func sendMessage(out io.Writer, value any) error {
	data, err := json.Marshal(value)
	if err != nil {
		return err
	}
	_, err = out.Write(append(data, '\n'))
	return err
}

func (e engines) answerFetch(ctx context.Context, in io.Writer, msg workerMessage) error {
	response := struct {
		Type    string `json:"type"`
		Version int    `json:"version"`
		OK      bool   `json:"ok"`
		Body    []byte `json:"body,omitempty"`
	}{Type: "fetched", Version: 1}
	if e.fetch != nil {
		body, err := e.fetch(ctx, msg)
		if err == nil {
			response.OK, response.Body = true, body
		}
	}
	return sendMessage(in, response)
}

func finishWorker(in io.Closer, out *bufio.Reader, message workerMessage) (workerMessage, error) {
	if err := in.Close(); err != nil {
		return workerMessage{}, err
	}
	if _, err := out.ReadByte(); !errors.Is(err, io.EOF) || !safeWorkerResult(message) {
		return workerMessage{}, errWorker
	}
	return message, nil
}

var safeToken = regexp.MustCompile(`^[a-zA-Z0-9_.-]{0,100}$`)

func safeWorkerResult(msg workerMessage) bool {
	if !safeToken.MatchString(msg.Binding) || !safeToken.MatchString(msg.Chain) || !safeToken.MatchString(msg.EngineVersion) {
		return false
	}
	for _, code := range msg.Codes {
		if !safeToken.MatchString(code) {
			return false
		}
	}
	for _, sig := range msg.Signatures {
		if !safeSignature(sig) {
			return false
		}
	}
	return true
}

func safeSignature(sig signature) bool {
	return validVerdict(sig.Status, sig.SpecStatus) &&
		slices.Contains([]string{"covered", "allowed_update", "disallowed_update", "unknown"}, sig.CurrentRevision) &&
		safeToken.MatchString(sig.Code)
}

func validVerdict(status, native string) bool {
	switch status {
	case "verified":
		return native == "TOTAL_PASSED"
	case "invalid":
		return native == "TOTAL_FAILED"
	case "untrusted", "indeterminate":
		return native == "INDETERMINATE" || native == "TOTAL_PASSED"
	default:
		return false
	}
}
