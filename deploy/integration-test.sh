#!/bin/sh
set -eu
root=$(CDPATH= cd -- "$(dirname -- "$0")/.." && pwd)
cd "$root"
# Random project names isolate concurrent runs and allow post-crash cleanup by label.
project="micro-test-$(date +%s)-$$"
export TEST_IMAGE_PREFIX="${TEST_IMAGE_PREFIX:-$project}"
compose() { docker compose -p "$project" -f deploy/compose.test.yaml "$@"; }
cleanup() { compose down --volumes --remove-orphans; }
trap cleanup EXIT
trap 'exit 130' INT
trap 'exit 143' TERM
compose up --build -d --wait --wait-timeout 120
for service in answers appeals access; do
    address=$(compose port "$service" 8080)
    # Some Compose providers return only the port instead of host:port.
    case "$address" in *:*) ;; *) address="127.0.0.1:$address" ;; esac
    name=$(printf '%s' "$service" | tr '[:lower:]' '[:upper:]')
    export "TEST_${name}_URL=http://$address"
done
go test -race -count=1 -tags=integration ./...
