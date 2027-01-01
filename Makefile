MODULE  := github.com/mbrosenberg/nodekeep
VERSION ?= dev
COMMIT  ?= $(shell git rev-parse --short HEAD 2>/dev/null || echo unknown)
DATE    ?= $(shell date -u +%Y-%m-%dT%H:%M:%SZ)
LDFLAGS := -s -w \
	-X $(MODULE)/internal/version.Version=$(VERSION) \
	-X $(MODULE)/internal/version.Commit=$(COMMIT) \
	-X $(MODULE)/internal/version.Date=$(DATE)

# Pinned. CI runs it through the targets below.
BUF := npx --yes @bufbuild/buf@1.76.0

SCRIPTS := deploy/install.sh deploy/update.sh test/system/run.sh test/system/guest.sh

.DEFAULT_GOAL := verify

.PHONY: verify
verify: lint generate-check test web-verify e2e build ## Run every quality gate that needs no other machine

.PHONY: lint
lint: lint-go lint-proto lint-scripts ## Run all linters except those of the web interface

.PHONY: lint-go
lint-go: ## Check Go formatting and vet Go code
	@unformatted="$$(gofmt -l cmd internal test web/*.go)"; \
	if [ -n "$$unformatted" ]; then echo "Run gofmt on:"; echo "$$unformatted"; exit 1; fi
	go vet ./...

.PHONY: lint-proto
lint-proto: ## Lint the contract
	$(BUF) lint proto
	$(BUF) format proto --diff --exit-code

.PHONY: lint-scripts
lint-scripts: ## Check the shell scripts, and with shellcheck if it is installed
	@for script in $(SCRIPTS); do bash -n "$$script" || exit 1; done
	@if command -v shellcheck >/dev/null; then echo "shellcheck $(SCRIPTS)"; shellcheck $(SCRIPTS); \
	elif [ -n "$$CI" ]; then echo "shellcheck is missing"; exit 1; \
	else echo "Skipping shellcheck: not installed"; fi

.PHONY: generate
generate: web-install ## Generate the Go and TypeScript code of the contract
	cd proto && $(BUF) generate

.PHONY: generate-check
generate-check: generate ## Check that the generated code matches the contract
	git diff --exit-code -- internal/gen web/src/gen
	@new="$$(git ls-files --others --exclude-standard -- internal/gen web/src/gen)"; \
	if [ -n "$$new" ]; then echo "Commit the generated files:"; echo "$$new"; exit 1; fi

.PHONY: test
test: ## Run Go tests with the race detector
	@# The check of pointers in SQLite, which is C translated to Go, takes a fifth of the time of all.
	@# The tests of the stack mostly wait, so more of them run at a time than there are cores.
	go test -race -gcflags='modernc.org/...=-d=checkptr=0' -count=1 -parallel=8 -timeout=20m ./...

# It asks the registries, so it is not a part of verify.
.PHONY: test-templates
test-templates: ## Check that the images of the known apps exist for each kind of node
	go test -count=1 -tags network -run TestTemplateImages -v ./internal/agent/apps

# Needs Docker, and downloads images of PostgreSQL, so it is not a part of verify.
.PHONY: test-databases
test-databases: ## Move data between the real images of PostgreSQL
	go test -count=1 -tags databases -run TestReal -v ./internal/agent/postgres

# Needs Docker, and for SYSTEM=vm also QEMU and cloud-localds. It is not a part of verify.
SYSTEM ?= container
.PHONY: test-system
test-system: snapshot ## Install Nodekeep on a new Debian 13 and test it there
	bash test/system/run.sh $(SYSTEM)

.PHONY: build
build: ## Build static binaries into bin/, with the web interface if it was built
	CGO_ENABLED=0 go build -trimpath -ldflags '$(LDFLAGS)' -o bin/ ./cmd/...

.PHONY: dev
dev: web-build ## Run Nodekeep at http://127.0.0.1:8080 with stand-ins for everything around it
	go run ./test/dev

# Needs GoReleaser.
.PHONY: snapshot
snapshot: web-build ## Build release archives into dist/ without publishing them
	goreleaser release --snapshot --clean --skip=sbom

.PHONY: web-install
web-install: ## Install web dependencies from the lockfile
	pnpm --dir web install --frozen-lockfile

.PHONY: web-build
web-build: web-install ## Build the web interface into web/dist/
	pnpm --dir web build

.PHONY: web-verify
web-verify: web-build ## Check, test, and build the web interface
	pnpm --dir web typecheck
	pnpm --dir web lint
	pnpm --dir web test

.PHONY: e2e
e2e: web-build ## Test the web interface in a browser, with the real server and agent
	pnpm --dir web e2e

.PHONY: clean
clean: ## Remove build output
	rm -rf bin dist
	find web/dist -mindepth 1 ! -name .gitkeep -delete
