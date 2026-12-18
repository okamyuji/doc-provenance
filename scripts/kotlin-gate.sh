#!/bin/sh
set -eu

root=$(CDPATH= cd -- "$(dirname -- "$0")/.." && pwd)
cd "$root"
./gradlew check koverVerify pitest detektComplexity koverXmlReport
python3 -I scripts/test_kotlin_crap.py
python3 -I scripts/kotlin-crap.py "$root"
