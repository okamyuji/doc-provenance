#!/bin/sh
set -eu

root=$(CDPATH= cd -- "$(dirname -- "$0")/.." && pwd)
output="$root/.quality/c2pa-linux"
mkdir -p "$output"
tar -C "$root/engines/c2pa" -cf - Cargo.toml Cargo.lock src examples patches test_engine.py build |
    docker run --rm -i --platform linux/arm64 --mount "type=bind,src=$output,dst=/out" \
        rust@sha256:e8e9a26557403bec5a37ba8b0c3f57ec0992f984ade7dee820071ab418a86b85 \
        sh -c 'set -eu; mkdir /engine; tar -xf - -C /engine; CARGO_HOME=/out/cargo sh /engine/build /out/build'
printf 'C2PA worker: %s\n' "$output/build/doc-provenance-c2pa"
