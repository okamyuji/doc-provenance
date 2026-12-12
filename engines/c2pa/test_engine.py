#!/usr/bin/env python3
"""Check the C2PA worker protocol against the pinned upstream PDF fixtures."""

import argparse
import json
import pathlib
import subprocess
import tempfile
import unittest
import zlib

ARGS = None


def verify(path, **extra):
    request = {
        "type": "verify",
        "version": 1,
        "path": str(path),
        "verification_time": "2026-12-12T00:00:00Z",
        **extra,
    }
    proc = subprocess.Popen(
        [str(ARGS.worker)],
        stdin=subprocess.PIPE,
        stdout=subprocess.PIPE,
        stderr=subprocess.PIPE,
        text=True,
    )
    try:
        proc.stdin.write(json.dumps(request) + "\n")
        proc.stdin.flush()
        for _ in range(17):
            message = json.loads(proc.stdout.readline())
            if message["type"] == "result":
                proc.stdin.close()
                if proc.wait(timeout=10) != 0:
                    raise AssertionError(proc.stderr.read())
                if proc.stdout.read():
                    raise AssertionError("unexpected data after result")
                return message
            if (
                message["type"] != "fetch"
                or message["version"] != 1
                or message["purpose"] not in {"manifest", "ocsp", "aia", "crl"}
            ):
                raise AssertionError(f"unexpected worker request {message!r}")
            proc.stdin.write('{"type":"fetched","version":1,"ok":false}\n')
            proc.stdin.flush()
        raise AssertionError("worker exceeded fetch limit")
    finally:
        if proc.poll() is None:
            proc.kill()
            proc.wait()
        for pipe in [proc.stdin, proc.stdout, proc.stderr]:
            pipe.close()


def split_signed_store(path):
    data = path.read_bytes()
    index = data.index(b"jumb")
    length = int.from_bytes(data[index - 4:index], "big")
    body = data[index + 4:index + length - 4]
    parts = []
    while body:
        size = int.from_bytes(body[:4], "big")
        if not 8 <= size <= len(body):
            raise AssertionError("fixture JUMBF is malformed")
        parts.append(body[:size])
        body = body[size:]
    descriptor, parent, update = parts
    return [((8 + len(descriptor) + len(part)).to_bytes(4, "big")
             + b"jumb" + descriptor + part) for part in (parent, update)]


def pdf_revisions(stores, carrier="names", compressed=False):
    data = bytearray(b"%PDF-1.7\n")
    previous = None
    for rev, store in enumerate(stores):
        spec = 4 + rev * 2
        directory = ""
        if carrier in {"names", "docmdp"}:
            directory = f" /Names <</EmbeddedFiles <</Names [(Content Credentials) {spec} 0 R]>>>>"
        if carrier == "nested_names":
            directory = f" /Names <</EmbeddedFiles <</Kids [{spec+2} 0 R]>>>>"
        if carrier == "docmdp":
            directory += f" /Perms <</DocMDP {spec+2} 0 R>>"
        filter_entry = " /Filter /FlateDecode" if compressed else ""
        if compressed:
            store = zlib.compress(store)
        objects = {
            1: f"<</Type /Catalog /Pages 2 0 R /AF [{spec} 0 R]{directory}>>".encode(),
            spec: f"<</Type /Filespec /F (manifest.c2pa) /AFRelationship /C2PA_Manifest /EF <</F {spec+1} 0 R>>>>".encode(),
            spec + 1: (f"<</Type /EmbeddedFile /Subtype /application#2Fc2pa /Length {len(store)}{filter_entry}>>\nstream\n".encode() + store + b"\nendstream"),
        }
        if rev == 0:
            objects.update({2: b"<</Type /Pages /Count 1 /Kids [3 0 R]>>",
                            3: b"<</Type /Page /Parent 2 0 R /MediaBox [0 0 10 10]>>"})
        if carrier == "nested_names":
            objects[spec+2] = f"<</Limits [(Content Credentials) (Content Credentials)] /Names [(Content Credentials) {spec} 0 R]>>".encode()
        if carrier == "annotation":
            objects[3] = f"<</Type /Page /Parent 2 0 R /MediaBox [0 0 10 10] /Annots [{spec+2} 0 R]>>".encode()
            objects[spec+2] = f"<</Type /Annot /Subtype /FileAttachment /Rect [0 0 0 0] /FS {spec} 0 R>>".encode()
        if carrier == "docmdp":
            objects[spec+2] = b"<</Type /Sig>>"
        offsets = {}
        for obj, body in sorted(objects.items()):
            offsets[obj] = len(data)
            data.extend(f"{obj} 0 obj\n".encode() + body + b"\nendobj\n")
        xref = len(data)
        data.extend(b"xref\n0 1\n0000000000 65535 f \n")
        for obj, offset in offsets.items():
            data.extend(f"{obj} 1\n{offset:010d} 00000 n \n".encode())
        prev = f" /Prev {previous}" if previous is not None else ""
        data.extend(f"trailer\n<</Size {max(objects)+1} /Root 1 0 R{prev}>>\nstartxref\n{xref}\n%%EOF\n".encode())
        previous = xref
    return data


class WorkerTest(unittest.TestCase):
    def test_unsigned_fixture_is_not_found(self):
        result = verify(ARGS.fixtures / "basic.pdf")
        self.assertEqual(result["version"], 1)
        self.assertEqual(result["stage"], "missing")
        self.assertEqual(result["binding"], "unknown")

    def test_legacy_express_carrier_is_incomplete_under_2_5(self):
        result = verify(ARGS.fixtures / "express-signed.pdf")
        self.assertEqual(result["stage"], "blocked", result)
        self.assertEqual(result["binding"], "unknown")
        self.assertIn("c2pa_pdf_unsupported", result["codes"])

    def test_password_protected_pdf_is_incomplete(self):
        result = verify(ARGS.fixtures / "basic-password.pdf")
        self.assertEqual(result["stage"], "blocked", result)
        self.assertEqual(result["binding"], "unknown")
        self.assertIn("c2pa_pdf_unsupported", result["codes"])

    def test_conforming_generated_fixture_binds_the_pdf_bytes(self):
        with tempfile.TemporaryDirectory() as directory:
            path = pathlib.Path(directory) / "signed.pdf"
            subprocess.run([str(ARGS.generator), str(ARGS.fixtures), str(path)], check=True)
            result = verify(path)
        self.assertEqual(result["binding"], "matched", result)
        self.assertIn("assertion.dataHash.match", result["codes"])
        self.assertEqual(result["chain"], "unknown", result)

    def test_future_verification_clock_expires_untimestamped_signer(self):
        with tempfile.TemporaryDirectory() as directory:
            path = pathlib.Path(directory) / "signed.pdf"
            subprocess.run([str(ARGS.generator), str(ARGS.fixtures), str(path)], check=True)
            result = verify(path, verification_time="2032-01-01T00:00:00Z")
        self.assertEqual(result["stage"], "invalid", result)
        self.assertIn("signingCredential.expired", result["codes"])
        self.assertIn("claimSignature.outsideValidity", result["codes"])

    def test_update_resolves_signed_parent_in_an_earlier_pdf_revision(self):
        stores = split_signed_store(ARGS.fixtures / "update_manifest.jpg")
        with tempfile.TemporaryDirectory() as directory:
            path = pathlib.Path(directory) / "revisions.pdf"
            path.write_bytes(pdf_revisions(stores))
            result = verify(path)
        # Signed JUMBF children are unchanged, but they originally bind a JPEG,
        # so the merged PDF must reach and fail the hash comparison.
        self.assertIn("assertion.dataHash.mismatch", result["codes"], result)
        self.assertNotIn("claim.hardBindings.missing", result["codes"], result)
        self.assertNotEqual(result["stage"], "valid", result)

    def test_document_associated_file_needs_an_indirect_secondary_reference(self):
        store, _ = split_signed_store(ARGS.fixtures / "update_manifest.jpg")
        checks = [
            ("none", "c2pa_pdf_unsupported"),
            ("nested_names", "assertion.dataHash.mismatch"),
            ("annotation", "assertion.dataHash.mismatch"),
            ("docmdp", "c2pa_pdf_unsupported"),
        ]
        with tempfile.TemporaryDirectory() as directory:
            path = pathlib.Path(directory) / "link.pdf"
            for carrier, expected in checks:
                with self.subTest(carrier=carrier):
                    path.write_bytes(pdf_revisions([store], carrier=carrier))
                    result = verify(path)
                    self.assertIn(expected, result["codes"], result)

    def test_total_decoded_manifest_bytes_are_bounded_across_revisions(self):
        stores = [store.ljust(4 * 1024 * 1024 + 1, b"\0")
                  for store in split_signed_store(ARGS.fixtures / "update_manifest.jpg")]
        with tempfile.TemporaryDirectory() as directory:
            path = pathlib.Path(directory) / "oversized.pdf"
            path.write_bytes(pdf_revisions(stores, compressed=True))
            result = verify(path)
        self.assertEqual(result["stage"], "blocked", result)
        self.assertIn("c2pa_pdf_unsupported", result["codes"])

    def test_invalid_pdf_does_not_become_unsigned(self):
        with tempfile.TemporaryDirectory() as directory:
            path = pathlib.Path(directory) / "bad.pdf"
            path.write_bytes(b"%PDF-1.7\ninput without cross reference")
            result = verify(path)
        self.assertNotEqual(result["stage"], "missing")
        self.assertEqual(result["binding"], "unknown")


if __name__ == "__main__":
    parser = argparse.ArgumentParser()
    parser.add_argument("worker", type=lambda p: pathlib.Path(p).resolve())
    parser.add_argument("generator", type=lambda p: pathlib.Path(p).resolve())
    parser.add_argument("fixtures", type=lambda p: pathlib.Path(p).resolve())
    ARGS = parser.parse_args()
    unittest.main(argv=[__file__])
