#!/bin/sh
# Run the tests, integration tests included, against a disposable
# PostgreSQL server; or against TILL_TEST_DATABASE_URL when it is set.
# Arguments after the Go command go to go test, which runs in DIR, the
# repository by default.
set -eu

cd "$(dirname "$0")/.."
go_bin=${1:-go}
if [ "$#" -gt 0 ]; then shift; fi

pg=
cleanup() {
    if [ -n "$pg" ]; then docker rm -fv "$pg" >/dev/null; fi
}
trap cleanup EXIT
trap 'exit 130' INT
trap 'exit 143' TERM

if [ -z "${TILL_TEST_DATABASE_URL:-}" ]; then
    password=$(openssl rand -hex 16)
    pg=$(docker run -d --rm -e POSTGRES_PASSWORD="$password" -e POSTGRES_DB=till -p 127.0.0.1::5432 postgres:18.7@sha256:64c8b0d31e4ab6ea665e8426ea406a94bf52de3c05b3a4a8bf713704eefa9328)
    host=$(docker port "$pg" 5432/tcp | head -n 1)
    attempts=90
    until docker exec "$pg" pg_isready -h 127.0.0.1 -U postgres -d till >/dev/null 2>&1; do
        attempts=$((attempts - 1))
        if [ "$attempts" -eq 0 ]; then docker logs "$pg"; exit 1; fi
        sleep 1
    done
    TILL_TEST_DATABASE_URL="postgres://postgres:$password@$host/till?sslmode=disable"
    export TILL_TEST_DATABASE_URL
fi

cd "${DIR:-.}"
"$go_bin" test -race -count=1 -tags=integration "$@" ./...
