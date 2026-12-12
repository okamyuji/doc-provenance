#!/bin/sh
set -eu

case "$#" in
    1|2) ;;
    *) printf '%s\n' 'Usage: sh scripts/build-image.sh TAG [LINUX_ARM64_C2PA_WORKER]' >&2; exit 2 ;;
esac
tag=$1
c2pa_worker=${2:-}
root=$(CDPATH= cd -- "$(dirname -- "$0")/.." && pwd)
cd "$root"
stage=$(mktemp -d)
trap 'rm -rf "$stage"' EXIT HUP INT TERM
mkdir -p "$stage/bin" "$stage/pdf/lib" "$stage/c2pa"
CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -trimpath -o "$stage/bin/doc-provenance" ./cmd/doc-provenance
CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -trimpath -o "$stage/bin/doc-provenance-job" ./cmd/doc-provenance-job
mvn -q -f engines/pdf/pom.xml package dependency:copy-dependencies -DincludeScope=runtime -DoutputDirectory="$stage/pdf/lib"
cp engines/pdf/target/pdf-engine-0.1.0.jar "$stage/pdf/"
install -m 0755 engines/pdf/doc-provenance-pdf "$stage/bin/doc-provenance-pdf"
if [ -n "$c2pa_worker" ]; then
    install -m 0755 "$c2pa_worker" "$stage/c2pa/worker"
    cat > "$stage/c2pa/doc-provenance-c2pa" <<'RUN_WORKER'
#!/bin/sh
set -eu
ulimit -v 1048576
exec /opt/doc-provenance/c2pa/worker "$@"
RUN_WORKER
    chmod 0755 "$stage/c2pa/doc-provenance-c2pa"
else
    printf '%s\n' 'No C2PA worker supplied; image is suitable for PDF and deployment smoke tests only.' >&2
fi
cp Dockerfile "$stage/Dockerfile"
docker build --platform linux/arm64 -t "$tag" "$stage"
