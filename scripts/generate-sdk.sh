#!/bin/sh
# Generates opt-in Go SDK bindings for till without touching api/gen/go.
# The output root defaults to api/gen/sdk and can be staged with SDK_OUTPUT_DIR.
set -eu

root=$(CDPATH= cd -- "$(dirname -- "$0")/.." && pwd)
cd "$root"
go_bin=${1:-go}
buf_bin=${BUF_BIN:-${2:-buf}}
case "$go_bin" in
    */*) export PATH="$(dirname -- "$go_bin"):$PATH" ;;
esac
export GOWORK=${GOWORK:-off}

run_buf() {
    if command -v "$buf_bin" >/dev/null 2>&1; then
        "$buf_bin" "$@"
    elif [ "$buf_bin" = buf ] && command -v mise >/dev/null 2>&1; then
        mise exec -- buf "$@"
    else
        echo "buf executable not found: $buf_bin" >&2
        return 127
    fi
}

trans_module=github.com/luminyra/trans/proto
trans_version=v0.3.3
output_dir=${SDK_OUTPUT_DIR:-$root/api/gen/sdk}
default_output_dir=$root/api/gen/go
case "$output_dir" in
    /*) ;;
    *) output_dir=$root/$output_dir ;;
esac
case "$output_dir" in
    "$default_output_dir"|"$default_output_dir"/*)
        echo "SDK_OUTPUT_DIR must stay outside $default_output_dir" >&2
        exit 2
        ;;
esac

stage=$(mktemp -d)
trap 'find "$stage" -depth -delete' EXIT
trap 'exit 130' INT
trap 'exit 143' TERM
mkdir -p "$stage/proto/trans/v1"
cp api/buf.yaml api/buf.lock api/buf.gen.sdk.yaml "$stage/"
(cd api/proto && find till -name '*.proto' -exec sh -c '
    mkdir -p "$1/proto/$(dirname "$2")"
    cp "$2" "$1/proto/$2"
' _ "$stage" {} \;)

if [ "$GOWORK" = off ]; then
    (cd api && "$go_bin" mod download "$trans_module@$trans_version")
    cache=$(cd api && "$go_bin" env GOMODCACHE)
    trans_dir="$cache/$trans_module@$trans_version/trans/v1"
else
    trans_dir=$(cd api && "$go_bin" list -f '{{.Dir}}' "$trans_module/trans/v1")
fi
cp "$trans_dir/access.proto" "$trans_dir/binding.proto" "$stage/proto/trans/v1/"

(
    cd "$stage"
    run_buf lint --path proto/till
    run_buf generate --template buf.gen.sdk.yaml --path proto/till
)

mkdir -p "$output_dir"
cp -R "$stage/gen/sdk/." "$output_dir/"
