#!/bin/sh
set -eu

root=$(CDPATH= cd -- "$(dirname -- "$0")/.." && pwd)
lean_bin=${LEAN:-lean}
output=$(mktemp)
trap 'rm -f "$output"' EXIT HUP INT TERM
"$lean_bin" "$root/formal/Decisions.lean"
"$lean_bin" --run "$root/formal/Decisions.lean" > "$output"
cmp "$root/internal/decision/testdata/lean.tsv" "$output"
printf '%s\n' 'Lean proofs verified and all 32 fixtures reproduced.'
