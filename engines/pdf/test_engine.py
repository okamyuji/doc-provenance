import argparse
import base64
import json
import select
import subprocess
import tempfile
from pathlib import Path
from zipfile import ZipFile


def verify(classpath, path, trust=None, crl=None, tsa_crl=None, ocsp=None):
    request = {
        "type": "verify",
        "version": 1,
        "path": str(path),
        "verification_time": "2026-12-12T00:00:00Z",
    }
    if trust is not None:
        request["trust_config"] = str(trust)
    command = ["java", "-Xmx512m", "-Djava.awt.headless=true", "-cp", classpath, "dev.docprovenance.pdf.Worker"]
    with subprocess.Popen(
        command, stdin=subprocess.PIPE, stdout=subprocess.PIPE, stderr=subprocess.PIPE, text=True
    ) as proc:
        try:
            proc.stdin.write(json.dumps(request) + "\n")
            proc.stdin.flush()
            for _ in range(17):
                ready, _, _ = select.select([proc.stdout], [], [], 20)
                assert ready, "worker protocol timed out"
                line = proc.stdout.readline()
                assert line, proc.stderr.read()
                result = json.loads(line)
                assert result["version"] == 1, result
                if result["type"] == "result":
                    assert proc.wait(timeout=5) == 0, proc.stderr.read()
                    return result
                assert result["type"] == "fetch", result
                assert result["purpose"] in {"aia", "ocsp", "crl"}, result
                response = {"type": "fetched", "version": 1, "ok": False}
                if result["purpose"] == "crl":
                    assert result["method"] == "GET", result
                    url = result["url"]
                    if url == "https://doc-provenance.invalid/signing.crl":
                        source = crl
                    elif url == "https://doc-provenance.invalid/tsa.crl":
                        source = tsa_crl
                    else:
                        source = None
                    if source is not None:
                        response.update(ok=True, body=base64.b64encode(source.read_bytes()).decode("ascii"))
                if ocsp is not None and result["purpose"] == "ocsp":
                    assert result["method"] == "POST", result
                    assert result["url"] == "https://doc-provenance.invalid/signing.ocsp", result
                    assert result["content_type"] == "application/ocsp-request", result
                    assert base64.b64decode(result["body"]), result
                    response.update(ok=True, body=base64.b64encode(ocsp.read_bytes()).decode("ascii"))
                proc.stdin.write(json.dumps(response) + "\n")
                proc.stdin.flush()
            raise AssertionError("too many fetch requests")
        finally:
            if proc.poll() is None:
                proc.kill()


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("classpath")
    parser.add_argument("fixtures")
    options = parser.parse_args()

    with tempfile.TemporaryDirectory() as working, ZipFile(options.fixtures) as fixtures:
        directory = Path(working)
        names = {
            "unsigned": "documentEmptySignature.pdf",
            "baseline_b": "validation/pades3_Baseline_B.pdf",
            "baseline_t": "validation/doc-firmado-T.pdf",
            "modified": "validation/modified_after_signature.pdf",
            "multiple": "validation/pades-5-signatures-and-1-document-timestamp.pdf",
        }

        def fixture(name):
            path = directory / (name + ".pdf")
            path.write_bytes(fixtures.read(names[name]))
            return path

        result = verify(options.classpath, fixture("unsigned"))
        assert result["stage"] == "missing" and result["signatures"] == [], result

        for name in ("baseline_b", "baseline_t"):
            result = verify(options.classpath, fixture(name))
            assert result["stage"] == "valid" and result["signatures"], result
            assert all(s["status"] != "verified" for s in result["signatures"]), result
            assert any(s["current_revision"] == "covered" for s in result["signatures"]), result

        result = verify(options.classpath, fixture("modified"))
        assert result["stage"] == "valid", result
        assert any(s["current_revision"] == "disallowed_update" for s in result["signatures"]), result

        result = verify(options.classpath, fixture("multiple"))
        assert result["stage"] == "valid" and len(result["signatures"]) == 5, result

        unreadable = directory / "unreadable.pdf"
        unreadable.write_bytes(b"%PDF-1.7\n")
        result = verify(options.classpath, unreadable)
        assert result["stage"] == "blocked" and result["signatures"] == [], result

        malformed_trust = directory / "trust.json"
        malformed_trust.write_text('{"pdf_signer_roots":["bad"]}', encoding="utf-8")
        result = verify(options.classpath, fixture("baseline_b"), malformed_trust)
        assert result["stage"] == "blocked", result
        generator = subprocess.run([
            "java", "-Xmx512m", "-Djava.awt.headless=true", "-cp", options.classpath,
            "dev.docprovenance.pdf.GenerateFixtures", str(directory)
        ], timeout=30, capture_output=True, text=True)
        assert generator.returncode == 0, generator.stderr
        signed = directory / "signed.pdf"
        trust = directory / "signing.json"
        crl = directory / "signing.crl"
        result = verify(options.classpath, signed, trust, crl)
        expected = {"status": "verified", "spec_status": "TOTAL_PASSED", "current_revision": "covered"}
        assert result["stage"] == "valid" and result["signatures"] == [expected], result

        result = verify(options.classpath, signed, trust, directory / "revoked.crl")
        assert result["signatures"][0]["status"] != "verified", result

        result = verify(options.classpath, signed, trust)
        assert result["signatures"][0]["status"] == "indeterminate", result

        result = verify(options.classpath, signed, directory / "wrong-role.json", crl)
        assert result["signatures"][0]["status"] == "untrusted", result

        result = verify(options.classpath, signed, trust, ocsp=directory / "signing.ocsp")
        assert result["stage"] == "valid" and result["signatures"] == [expected], result

        timestamped = directory / "timestamped.pdf"
        tsa_crl = directory / "tsa.crl"
        result = verify(options.classpath, timestamped, directory / "timestamp.json", crl, tsa_crl)
        assert result["stage"] == "valid" and result["signatures"] == [expected], result
        result = verify(options.classpath, timestamped, trust, crl, tsa_crl)
        assert result["signatures"][0]["status"] != "verified", result


        document_only = directory / "document-timestamp.pdf"
        result = verify(options.classpath, document_only, directory / "timestamp.json", crl, tsa_crl)
        assert result["stage"] == "valid" and [s["status"] for s in result["signatures"]] == ["verified"], result
        result = verify(options.classpath, document_only, trust, crl, tsa_crl)
        assert result["signatures"][0]["status"] != "verified", result
        print("PDF engine: 16 public-fixture, local test-PKI and negative cases passed")


if __name__ == "__main__":
    main()
