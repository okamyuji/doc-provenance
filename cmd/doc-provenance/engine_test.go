package main

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

func workerFixture(t *testing.T, commands string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "worker")
	data := "#!/bin/sh\nset -eu\nIFS= read -r request\n" + commands + "\n"
	writeInput(t, path, data)
	if err := os.Chmod(path, 0700); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestWorkerContract(t *testing.T) {
	c2pa := workerFixture(t, `case "$request" in
*'"type":"verify"'*'"version":1'*'"manifest_path"'*) ;;
*) exit 9 ;;
esac
printf '%s\n' '{"type":"result","version":1,"stage":"valid","binding":"matched","chain":"trusted","codes":["claimSignature.validated"]}'`)
	pdf := workerFixture(t, `printf '%s\n' '{"type":"result","version":1,"stage":"valid","signatures":[{"status":"untrusted","spec_status":"INDETERMINATE","current_revision":"covered"}]}'`)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	c2paResult, pdfResult, err := (engines{c2pa: c2pa, pdf: pdf}).inspect(ctx, engineInput(t), stageWorkerData(t, "sidecar"), "", time.Unix(1_800_000_000, 0))
	if err != nil || c2paResult.Status != "verified" || !slices.Contains(c2paResult.Codes, "claimSignature.validated") ||
		pdfResult.Status != "inspected" || len(pdfResult.Signatures) != 1 || pdfResult.Signatures[0].Status != "untrusted" {
		t.Fatalf("C2PA %+v PDF %+v err %v", c2paResult, pdfResult, err)
	}
}

func TestWorkerFailuresFailClosed(t *testing.T) {
	for _, tc := range []struct{ name, script string }{
		{"bad-json", `printf '%s\n' 'not-json'`},
		{"wrong-version", `printf '%s\n' '{"type":"result","version":2,"stage":"missing"}'`},
		{"unknown-message", `printf '%s\n' '{"type":"unexpected","version":1}'`},
		{"late-failure", `printf '%s\n' '{"type":"result","version":1,"stage":"missing"}'; exit 1`},
		{"unexpected-extra-output", `printf '%s\n' '{"type":"result","version":1,"stage":"missing"}' 'extra'`},
		{"unknown-c2pa-stage", `printf '%s\n' '{"type":"result","version":1,"stage":"surprise"}'`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c2pa := workerFixture(t, tc.script)
			pdf := workerFixture(t, `printf '%s\n' '{"type":"result","version":1,"stage":"missing"}'`)
			got, gotPDF, err := (engines{c2pa: c2pa, pdf: pdf}).inspect(t.Context(), engineInput(t), "", "", time.Now())
			if err == nil || got.Status != "not_checked" || gotPDF.Status != "not_found" {
				t.Fatalf("result %+v / %+v err %v", got, gotPDF, err)
			}
		})
	}
}

func TestWorkerGetsRejectionWithoutLeakingURL(t *testing.T) {
	worker := workerFixture(t, `printf '%s\n' '{"type":"fetch","version":1,"purpose":"manifest","method":"GET","url":"https://127.0.0.1/private?token=secret"}'
IFS= read -r response
case "$response" in
*'"type":"fetched"'*'"version":1'*'"ok":false'*) ;;
*) exit 9 ;;
esac
printf '%s\n' '{"type":"result","version":1,"stage":"blocked","codes":["manifest.inaccessible"]}'`)
	c2pa, _, err := (engines{c2pa: worker}).inspect(t.Context(), engineInput(t), "", "", time.Now())
	if err == nil || c2pa.Status != "indeterminate" || !slices.Contains(c2pa.Codes, "manifest.inaccessible") {
		t.Fatalf("result %+v, err %v", c2pa, err)
	}
}

func TestWorkerPreservesStructuredPDFOutcomes(t *testing.T) {
	for _, tc := range []struct{ name, message, want string }{
		{"unsigned", `{"type":"result","version":1,"stage":"missing"}`, "not_found"},
		{"blocked", `{"type":"result","version":1,"stage":"blocked","codes":["unsupported_pdf"]}`, "indeterminate"},
		{"missing-with-signatures", `{"type":"result","version":1,"stage":"missing","signatures":[{"status":"untrusted"}]}`, "not_checked"},
		{"unexpected-codes", `{"type":"result","version":1,"stage":"valid","codes":["untrusted\nlog"]}`, "not_checked"},
		{"unexpected-signature", `{"type":"result","version":1,"stage":"valid","signatures":[{"status":"trust_me"}]}`, "not_checked"},
		{"contradictory-native-status", `{"type":"result","version":1,"stage":"valid","signatures":[{"status":"verified","spec_status":"TOTAL_FAILED","current_revision":"covered"}]}`, "not_checked"},
		{"missing-native-status", `{"type":"result","version":1,"stage":"valid","signatures":[{"status":"verified","current_revision":"covered"}]}`, "not_checked"},
		{"verified-native-status", `{"type":"result","version":1,"stage":"valid","signatures":[{"status":"verified","spec_status":"TOTAL_PASSED","current_revision":"covered"}]}`, "inspected"},
		{"rejected-native-status", `{"type":"result","version":1,"stage":"valid","signatures":[{"status":"invalid","spec_status":"TOTAL_FAILED","current_revision":"unknown"}]}`, "inspected"},
		{"policy-indeterminate-despite-native-pass", `{"type":"result","version":1,"stage":"valid","signatures":[{"status":"indeterminate","spec_status":"TOTAL_PASSED","current_revision":"unknown","code":"PDF_TIMESTAMP_TRUST_NOT_ESTABLISHED"}]}`, "inspected"},
		{"no-signatures", `{"type":"result","version":1,"stage":"valid"}`, "not_checked"},
		{"unexpected-engine-version", `{"type":"result","version":1,"stage":"missing","engine_version":"https://internal"}`, "not_checked"},
		{"unexpected-binding", `{"type":"result","version":1,"stage":"valid","binding":"https://private"}`, "not_checked"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := workerFixture(t, "printf '%s\\n' '"+tc.message+"'")
			got, err := (engines{pdf: path}).pdfCheck(t.Context(), workerRequest{Path: "/input", At: time.Now()})
			if got.Status != tc.want || (err != nil) != (tc.want == "not_checked") {
				t.Fatalf("result %+v, err %v", got, err)
			}
		})
	}
}

func TestWorkerFetchBudgetAndTransportResult(t *testing.T) {
	worker := workerFixture(t, `
passes=0
while [ "$passes" -lt 16 ]; do
  printf '%s\n' '{"type":"fetch","version":1,"purpose":"ocsp","method":"GET","url":"http://example.test/result"}'
  IFS= read -r response
  case "$response" in
  *'"ok":true'*'"body":"ZXZpZGVuY2U="'*) ;;
  *) exit 9 ;;
  esac
  passes=$((passes + 1))
done
printf '%s\n' '{"type":"result","version":1,"stage":"missing"}'`)
	request := workerRequest{Path: "/input", At: time.Now()}
	calls := 0
	get := func(_ context.Context, message workerMessage) ([]byte, error) {
		calls++
		if message.Purpose != "ocsp" || message.Method != "GET" || message.URL != "http://example.test/result" {
			t.Errorf("request %+v", message)
		}
		return []byte("evidence"), nil
	}
	message, err := (engines{fetch: get}).run(t.Context(), worker, request)
	if err != nil || calls != 16 || message.Stage != "missing" {
		t.Fatalf("calls %d, message %+v, err %v", calls, message, err)
	}
	worker = workerFixture(t, `
passes=0
while [ "$passes" -lt 17 ]; do
  printf '%s\n' '{"type":"fetch","version":1,"purpose":"ocsp","method":"GET","url":"http://example.test/result"}'
  IFS= read -r response
  passes=$((passes + 1))
done
printf '%s\n' '{"type":"result","version":1,"stage":"missing"}'`)
	calls = 0
	_, err = (engines{fetch: get}).run(t.Context(), worker, request)
	if err == nil || calls != 16 {
		t.Fatalf("received %d fetches, err %v", calls, err)
	}
}

func engineInput(t *testing.T) string { return stageWorkerData(t, "evidence.pdf") }

func stageWorkerData(t *testing.T, name string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	writeInput(t, path, "%PDF-1.7\npayload")
	return path
}

func TestChangedSnapshotIsNeverReportedAsVerified(t *testing.T) {
	c2pa := workerFixture(t, `printf '%s' changed > evidence.pdf
printf '%s\n' '{"type":"result","version":1,"stage":"valid","binding":"matched","chain":"trusted"}'`)
	pdf := workerFixture(t, `printf '%s\n' '{"type":"result","version":1,"stage":"missing"}'`)
	c2paResult, pdfResult, err := (engines{c2pa: c2pa, pdf: pdf}).inspect(t.Context(), engineInput(t), "", "", time.Now())
	if err == nil || c2paResult.Status != "not_checked" || !slices.Contains(c2paResult.Codes, "snapshot_changed") ||
		pdfResult.Status != "not_checked" {
		t.Fatalf("results %+v and %+v, err %v", c2paResult, pdfResult, err)
	}
}

func TestWorkerCancellationDoesNotWaitForInheritedOutput(t *testing.T) {
	worker := workerFixture(t, `
sleep 3 &
printf '%s\n' '{"type":"fetch","version":1,"purpose":"ocsp","method":"GET","url":"http://example.test/result"}'
wait`)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	observed := time.Now()
	e := engines{fetch: func(context.Context, workerMessage) ([]byte, error) {
		observed = time.Now()
		cancel()
		return nil, context.Canceled
	}}
	_, err := e.run(ctx, worker, workerRequest{Path: "/input", At: time.Now()})
	if err == nil || ctx.Err() == nil || time.Since(observed) > time.Second {
		t.Fatalf("worker cancellation: elapsed %v, context %v, err %v", time.Since(observed), ctx.Err(), err)
	}
}

func TestExternalFetchBudgetSpansBothEngines(t *testing.T) {
	c2pa := workerFixture(t, `
passes=0
while [ "$passes" -lt 16 ]; do
  printf '%s\n' '{"type":"fetch","version":1,"purpose":"ocsp","method":"GET","url":"http://example.test/result"}'
  IFS= read -r response
  passes=$((passes + 1))
done
printf '%s\n' '{"type":"result","version":1,"stage":"missing"}'`)
	pdf := workerFixture(t, `
printf '%s\n' '{"type":"fetch","version":1,"purpose":"ocsp","method":"GET","url":"http://example.test/result"}'
IFS= read -r response
case "$response" in
*'"ok":false'*) ;;
*) exit 9 ;;
esac
printf '%s\n' '{"type":"result","version":1,"stage":"blocked"}'`)
	calls := 0
	_, result, err := (engines{c2pa: c2pa, pdf: pdf, fetch: func(context.Context, workerMessage) ([]byte, error) {
		calls++
		return []byte("ok"), nil
	}}).inspect(t.Context(), engineInput(t), "", "", time.Now())
	if err != nil || calls != 16 || result.Status != "indeterminate" {
		t.Fatalf("calls %d, PDF result %+v, err %v", calls, result, err)
	}
}

func TestUnsafeWorkerFieldsAreRejectedOneAtATime(t *testing.T) {
	safe := workerMessage{Binding: "matched", Chain: "trusted", EngineVersion: "1.0"}
	if !safeWorkerResult(safe) {
		t.Fatalf("rejected safe result %+v", safe)
	}
	for _, unsafe := range []workerMessage{
		{Binding: "bad value", Chain: "trusted", EngineVersion: "1.0"},
		{Binding: "matched", Chain: "bad value", EngineVersion: "1.0"},
		{Binding: "matched", Chain: "trusted", EngineVersion: "bad value"},
	} {
		if safeWorkerResult(unsafe) {
			t.Fatalf("accepted unsafe result %+v", unsafe)
		}
	}
}
