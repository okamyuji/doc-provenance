#!/bin/sh
set -eu

config=${1:-DocProvenance.cfg}
case "$config" in
    DocProvenance.cfg|PreviousDesign.cfg) ;;
    *) printf '%s\n' 'Usage: sh formal/check-tlc.sh [DocProvenance.cfg|PreviousDesign.cfg]' >&2; exit 2 ;;
esac

formal_dir=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
tmp_dir=$(mktemp -d)
trap 'rm -rf "$tmp_dir"' EXIT HUP INT TERM
cp "$formal_dir/DocProvenance.tla" "$formal_dir/$config" "$tmp_dir/"
python3 - "$tmp_dir/tla2tools.jar" <<'PY'
import hashlib
import os
import shutil
import sys
import urllib.request

path = sys.argv[1]
local_jar = os.environ.get("TLC_JAR")
if local_jar:
    shutil.copyfile(local_jar, path)
else:
    url = "https://github.com/tlaplus/tlaplus/releases/download/v1.7.4/tla2tools.jar"
    urllib.request.urlretrieve(url, path)
with open(path, "rb") as jar:
    actual = hashlib.file_digest(jar, "sha256").hexdigest()
if actual != "936a262061c914694dfd669a543be24573c45d5aa0ff20a8b96b23d01e050e88":
    raise SystemExit(f"TLC JAR SHA-256 mismatch: {actual}")
PY
tar -C "$tmp_dir" -cf - DocProvenance.tla "$config" tla2tools.jar |
    docker run --rm -i --network none eclipse-temurin@sha256:29a28010cbba870b62ada5c495c258393aef8476c9ba886059de4901024bbd6b sh -c '
        set -eu
        cd /tmp
        tar -xf -
        exec java -XX:+UseParallelGC -cp tla2tools.jar tlc2.TLC -workers 1 -metadir /tmp/tlc -config "$1" DocProvenance.tla
    ' tlc "$config"
