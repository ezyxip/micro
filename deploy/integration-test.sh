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
compose up -d --wait --wait-timeout 120 postgres
compose build answers appeals access
for service in answers appeals access; do
    compose run --rm --no-deps "$service" migrate
done
compose up -d --wait --wait-timeout 120 answers appeals access
db_address=$(compose port postgres 5432)
case "$db_address" in *:*) ;; *) db_address="127.0.0.1:$db_address" ;; esac
for service in answers appeals access; do
    address=$(compose port "$service" 8080)
    # Some Compose providers return only the port instead of host:port.
    case "$address" in *:*) ;; *) address="127.0.0.1:$address" ;; esac
    name=$(printf '%s' "$service" | tr '[:lower:]' '[:upper:]')
    export "TEST_${name}_URL=http://$address"
    export "TEST_${name}_DSN=postgres://$service:$service-local@$db_address/$service?sslmode=disable"
done
# The stub worker can lease any due row. Run packages serially in this database.
go test -p 1 -race -count=1 -tags=integration ./...
