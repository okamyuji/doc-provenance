#!/bin/sh
set -eu

root=$(CDPATH= cd -- "$(dirname -- "$0")/.." && pwd)
cd "$root"
mkdir -p .quality
run_dir=$(mktemp -d "$root/.quality/run.XXXXXX")
printf 'Quality reports: %s\n' "$run_dir"
kotlin_status=0
sh scripts/kotlin-gate.sh || kotlin_status=$?

go build ./...
go test ./... -coverprofile="$run_dir/coverage.out"
go vet ./...

mutation_status=0
"${GREMLINS:-gremlins}" unleash --workers "${MUTATION_WORKERS:-4}" --test-cpu 1 \
    --threshold-efficacy 100 --threshold-mcover 100 \
    --timeout-min 20s --output-statuses=lcre --fail-on timed-out,errored --output "$run_dir/mutation.json" || mutation_status=$?

"${GO_CRAP:-go-crap}" scan --no-progress --format json \
    --coverage-profile "$run_dir/coverage.out" --mutation-report "$run_dir/mutation.json" \
    --output "$run_dir/crap.json"

go tool cover -func "$run_dir/coverage.out" > "$run_dir/coverage.txt"
python3 - "$run_dir/crap.json" "$run_dir/mutation.json" "$run_dir/coverage.txt" <<'PY'
import json
import sys

with open(sys.argv[1]) as file:
    scores = json.load(file)["entries"]
with open(sys.argv[2]) as file:
    mutants = json.load(file)
if not scores:
    raise SystemExit("No Go functions measured")
highest = max(row["crap"] for row in scores)
print(f"CRAP max: {highest:.3f} ({len(scores)} Go functions)")
for name in ("mutants_total", "mutants_killed", "mutants_lived", "mutants_not_covered"):
    print(f"{name}: {mutants.get(name, 0)}")
with open(sys.argv[3]) as file:
    total = next(line.split()[-1] for line in file if line.startswith("total:"))
print(f"Statement coverage: {total}")
if float(total.rstrip("%")) < 80:
    raise SystemExit("Go statement coverage below 80%")
if highest >= 15:
    raise SystemExit("A Go function has CRAP >= 15")
PY
[ "$kotlin_status" -eq 0 ] || exit "$kotlin_status"
exit "$mutation_status"
