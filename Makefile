MODULE  := github.com/mbrosenberg/nodekeep
VERSION ?= dev
COMMIT  ?= $(shell git rev-parse --short HEAD 2>/dev/null || echo unknown)
DATE    ?= $(shell date -u +%Y-%m-%dT%H:%M:%SZ)
LDFLAGS := -s -w \
	-X $(MODULE)/internal/version.Version=$(VERSION) \
	-X $(MODULE)/internal/version.Commit=$(COMMIT) \
	-X $(MODULE)/internal/version.Date=$(DATE)

# Keep these in sync with .github/workflows/ci.yml.
REDOCLY := npx --yes @redocly/cli@2.99.0
BUF     := npx --yes @bufbuild/buf@1.76.0

.DEFAULT_GOAL := verify

.PHONY: verify
verify: lint test build web-verify ## Run every local quality gate

.PHONY: lint
lint: ## Check Go formatting, vet Go code, and lint the API contracts
	@unformatted="$$(gofmt -l cmd internal)"; \
	if [ -n "$$unformatted" ]; then echo "Run gofmt on:"; echo "$$unformatted"; exit 1; fi
	go vet ./...
	$(REDOCLY) lint api/openapi.yaml
	$(BUF) lint proto
	$(BUF) format proto --diff --exit-code

.PHONY: test
test: ## Run Go tests with the race detector
	go test -race -count=1 ./...

.PHONY: build
build: ## Build static binaries into bin/
	CGO_ENABLED=0 go build -trimpath -ldflags '$(LDFLAGS)' -o bin/ ./cmd/...

.PHONY: web-install
web-install: ## Install web dependencies from the lockfile
	pnpm --dir web install --frozen-lockfile

.PHONY: web-verify
web-verify: web-install ## Type-check, lint, and build the web interface
	pnpm --dir web typecheck
	pnpm --dir web lint
	pnpm --dir web build

.PHONY: clean
clean: ## Remove build output
	rm -rf bin dist web/dist
