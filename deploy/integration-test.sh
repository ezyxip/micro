#!/bin/sh
set -eu
root=$(CDPATH= cd -- "$(dirname -- "$0")/.." && pwd)
cd "$root"
# Random project names isolate concurrent runs and allow post-crash cleanup by label.
project="micro-test-$(date +%s)-$$"
TEST_RUNTIME_DIR=$(mktemp -d "${MICRO_TEST_TMPDIR:-/tmp}/micro-runtime.XXXXXXXX")
export TEST_RUNTIME_DIR
export TEST_COMPOSE_PROJECT="$project"
export TEST_IMAGE_PREFIX="${TEST_IMAGE_PREFIX:-$project}"
compose() { docker compose -p "$project" -f deploy/compose.test.yaml "$@"; }
compose_address() {
    address=$(compose port "$1" "$2") || return
    case "$address" in *:*) printf '%s\n' "$address" ;; *) printf '127.0.0.1:%s\n' "$address" ;; esac
}
cleanup() {
    code=$?
    trap - EXIT
    if [ "$code" -ne 0 ]; then
        compose ps -a >&2 || true
        compose logs --tail=80 >&2 || true
    fi
    compose down --volumes --remove-orphans || code=1
    rm -rf -- "$TEST_RUNTIME_DIR" || code=1
    exit "$code"
}
trap cleanup EXIT
trap 'exit 130' INT
trap 'exit 143' TERM
go run ./deploy/testenv "$TEST_RUNTIME_DIR"
compose up -d --wait --wait-timeout 120 postgres scan-storage
compose build answers appeals access
for service in answers appeals access; do
    compose run --rm --no-deps "$service" migrate
done
compose up -d --wait --wait-timeout 120 answers appeals access
db_address=$(compose_address postgres 5432)
for service in answers appeals access; do
    address=$(compose_address "$service" 8080)
    name=$(printf '%s' "$service" | tr '[:lower:]' '[:upper:]')
    export "TEST_${name}_URL=http://$address"
    if [ "$service" != appeals ]; then
        internal=$(compose_address "$service" 8443)
        export "TEST_${name}_INTERNAL_URL=https://$internal"
    fi
    export "TEST_${name}_DSN=postgres://$service:$service-local@$db_address/$service?sslmode=disable"
done
scan_address=$(compose_address scan-storage 8333)
scan_bucket="http://$scan_address/scans"
scan_key="$scan_bucket/integration-$project"
scan_access_key=$(compose exec -T scan-storage printenv AWS_ACCESS_KEY_ID)
scan_secret_key=$(compose exec -T scan-storage printenv AWS_SECRET_ACCESS_KEY)
s3() {
    curl --silent --show-error --fail --max-time 5 \
        --aws-sigv4 'aws:amz:us-east-1:s3' --user "$scan_access_key:$scan_secret_key" "$@"
}
s3 --retry 20 --retry-delay 1 --retry-max-time 45 --retry-all-errors "$scan_bucket" >/dev/null
s3 -X PUT --data-binary 'scan fixture' "$scan_key" >/dev/null
test "$(s3 "$scan_key")" = 'scan fixture'
anonymous_status=$(curl --silent --show-error --max-time 5 --output /dev/null --write-out '%{http_code}' "$scan_key")
if [ "$anonymous_status" != 403 ]; then
    printf 'Anonymous scan read: expected HTTP 403, got %s\n' "$anonymous_status" >&2
    exit 1
fi
s3 -X DELETE "$scan_key" >/dev/null
export TEST_SCAN_ENDPOINT="http://$scan_address" TEST_SCAN_BUCKET=scans
export TEST_SCAN_ACCESS_KEY="$scan_access_key" TEST_SCAN_SECRET_KEY="$scan_secret_key"
# Repository tests inspect their own outbox rows before a real worker starts.
go test -p 1 -race -count=1 -tags=integration -skip '^TestContainerWorkflow$' ./...
compose up -d --wait --wait-timeout 120 appeals-worker
go test -race -count=1 -tags=integration -run '^TestContainerWorkflow$' ./internal/integration
