BINARY  := treblle
VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
LDFLAGS := -s -w -X main.version=$(VERSION)

# Path to a local checkout of the platform repository, used by sync-spec.
PLATFORM_REPO ?= ../platform

.PHONY: build install test lint vuln fmt fmt-check vet verify-spec sync-spec check clean

build: ## Build ./bin/treblle
	go build -ldflags "$(LDFLAGS)" -o bin/$(BINARY) ./cmd/treblle

install: ## Install treblle into GOPATH/bin
	go install -ldflags "$(LDFLAGS)" ./cmd/treblle

test:
	go test -race ./...

fmt: ## Rewrite files in place
	gofmt -l -w .

fmt-check: ## Fail if any file needs formatting, without changing it
	@test -z "$$(gofmt -l .)" || (echo "needs gofmt:"; gofmt -l .; exit 1)

lint:
	go run honnef.co/go/tools/cmd/staticcheck@latest ./...

vuln:
	go run golang.org/x/vuln/cmd/govulncheck@latest ./...

vet:
	go vet ./...

verify-spec: ## Check every route the CLI calls still exists in api/openapi.json
	go run ./tools/verifyspec

sync-spec: ## Refresh api/openapi.json from a local platform checkout
	cp $(PLATFORM_REPO)/openapi.json api/openapi.json
	@echo "Synced api/openapi.json from $(PLATFORM_REPO)"

# Verifies rather than rewrites, so it reports the same thing CI will.
check: fmt-check vet test verify-spec

clean:
	rm -rf bin dist
