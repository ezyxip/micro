SHELL := /bin/sh

# Ignore tracked files removed from the working tree during refactoring.
GO_FILES = $(shell git ls-files --cached --others --exclude-standard '*.go' | while IFS= read -r file; do test ! -f "$$file" || printf '%s\n' "$$file"; done)

GOIMPORTS := go run golang.org/x/tools/cmd/goimports@v0.52.0
GOLANGCI := go run github.com/golangci/golangci-lint/v2/cmd/golangci-lint@v2.15.0
GOVULNCHECK := go run golang.org/x/vuln/cmd/govulncheck@v1.9.0

.PHONY: fmt fmt-check fix fix-check vet lint test build vuln check

# Explicit formatting and modernization commands modify source files
fmt:
	@files="$(GO_FILES)"; \
	if [ -n "$$files" ]; then $(GOIMPORTS) -w -local github.com/ezyxip/micro $$files; else echo 'SKIP fmt: no Go files'; fi

fix:
	go fix ./...

fix-check:
	@packages="$$(go list ./...)" || exit $$?; if [ -n "$$packages" ]; then go fix -diff ./...; else echo 'SKIP fix-check: no Go packages'; fi

fmt-check:
	@files="$(GO_FILES)"; \
	if [ -z "$$files" ]; then echo 'SKIP fmt-check: no Go files'; exit 0; fi; \
	diff="$$($(GOIMPORTS) -d -local github.com/ezyxip/micro $$files)" || exit $$?; \
	if [ -n "$$diff" ]; then printf '%s\n' "$$diff"; exit 1; fi

vet:
	@packages="$$(go list ./...)" || exit $$?; if [ -n "$$packages" ]; then go vet -tags=integration ./...; else echo 'SKIP vet: no Go packages'; fi

lint:
	@packages="$$(go list ./...)" || exit $$?; if [ -n "$$packages" ]; then $(GOLANGCI) run --build-tags=integration; else echo 'SKIP lint: no Go packages'; fi

test:
	@packages="$$(go list ./...)" || exit $$?; if [ -n "$$packages" ]; then go test -race -count=1 ./...; else echo 'SKIP test: no Go packages'; fi

build:
	@packages="$$(go list ./...)" || exit $$?; if [ -n "$$packages" ]; then go build ./...; else echo 'SKIP build: no Go packages'; fi

vuln:
	@packages="$$(go list ./...)" || exit $$?; if [ -n "$$packages" ]; then $(GOVULNCHECK) ./...; else echo 'SKIP vuln: no Go packages'; fi

check:
	$(MAKE) fmt-check
	$(MAKE) fix-check
	$(MAKE) vet
	$(MAKE) lint
	$(MAKE) test
	$(MAKE) build
	$(MAKE) vuln

.PHONY: dev down reset integration-test
dev:
	docker compose up -d --wait postgres
	docker compose build answers appeals access
	@set -e; for service in answers appeals access; do docker compose run --rm --no-deps "$$service" migrate; done
	docker compose up --build --watch

down:
	docker compose down

# Explicitly destructive, removes local volumes
reset:
	docker compose down --volumes --remove-orphans

integration-test:
	sh deploy/integration-test.sh
