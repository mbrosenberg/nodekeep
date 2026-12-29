MODULE  := github.com/mbrosenberg/nodekeep
VERSION ?= dev
COMMIT  ?= $(shell git rev-parse --short HEAD 2>/dev/null || echo unknown)
DATE    ?= $(shell date -u +%Y-%m-%dT%H:%M:%SZ)
LDFLAGS := -s -w \
	-X $(MODULE)/internal/version.Version=$(VERSION) \
	-X $(MODULE)/internal/version.Commit=$(COMMIT) \
	-X $(MODULE)/internal/version.Date=$(DATE)

# Pinned linters. CI runs them through the targets below.
REDOCLY := npx --yes @redocly/cli@2.99.0
BUF     := npx --yes @bufbuild/buf@1.76.0

.DEFAULT_GOAL := verify

.PHONY: verify
verify: lint test test-deploy web-verify build ## Run every local quality gate

.PHONY: lint
lint: lint-go lint-contracts lint-deploy ## Run all Go, contract, and deployment linters

.PHONY: lint-go
lint-go: ## Check Go formatting and vet Go code
	@unformatted="$$(gofmt -l cmd internal web/*.go)"; \
	if [ -n "$$unformatted" ]; then echo "Run gofmt on:"; echo "$$unformatted"; exit 1; fi
	go vet ./...

.PHONY: lint-contracts
lint-contracts: breaking ## Lint the OpenAPI and Protobuf contracts
	$(REDOCLY) lint api/openapi.yaml
	$(BUF) lint proto
	$(BUF) format proto --diff --exit-code

DEPLOY_SCRIPTS := deploy/install.sh deploy/upgrade.sh deploy/platform/openbao/setup.sh \
	test/deploy/scripts.sh test/deploy/ansible/sandbox.sh test/system/run.sh test/system/guest.sh

.PHONY: lint-deploy
lint-deploy: ## Check the deployment scripts, and with shellcheck if it is installed
	@for script in $(DEPLOY_SCRIPTS); do echo "bash -n $$script"; bash -n "$$script" || exit 1; done
	@shared() { sed -n '/^# --- begin shared/,/^# --- end shared/p' "$$1"; }; \
	if [ -z "$$(shared deploy/install.sh)" ] || [ "$$(shared deploy/install.sh)" != "$$(shared deploy/upgrade.sh)" ]; then \
		echo "The shared part of deploy/install.sh and deploy/upgrade.sh differs"; exit 1; fi
	@if command -v shellcheck >/dev/null; then echo "shellcheck $(DEPLOY_SCRIPTS)"; shellcheck $(DEPLOY_SCRIPTS); \
	elif [ -n "$$CI" ]; then echo "shellcheck is missing"; exit 1; \
	else echo "Skipping shellcheck: not installed"; fi

# Needs ansible-lint, which CI installs. It is not a part of verify.
.PHONY: lint-ansible
lint-ansible: ## Check the playbook of the host baseline
	cd deploy/ansible && ansible-lint --strict

# The comparison uses an extracted copy, so it does not depend on how the
# repository was cloned.
.PHONY: breaking
breaking: ## Check that the Protobuf contract stays compatible with main
	@base=; for ref in origin/main main; do \
		if git rev-parse --verify --quiet "$$ref^{commit}" >/dev/null; then base=$$ref; break; fi; \
	done; \
	if [ -z "$$base" ]; then \
		if [ -n "$$CI" ]; then echo "main is not available; fetch the full history"; exit 1; fi; \
		echo "Skipping buf breaking: main is not available"; exit 0; \
	fi; \
	dir="$$(mktemp -d)"; trap 'rm -rf "$$dir"' EXIT; \
	git archive "$$base" proto | tar -x -C "$$dir" && \
	echo "$(BUF) breaking proto --against $$base" && \
	$(BUF) breaking proto --against "$$dir/proto"

.PHONY: generate
generate: ## Generate code from the contracts
	cd proto && $(BUF) generate
	pnpm --dir web api:generate

.PHONY: generate-check
generate-check: ## Check that the generated Go code matches the contract
	cd proto && $(BUF) generate
	git diff --exit-code -- internal/gen
	@new="$$(git ls-files --others --exclude-standard -- internal/gen)"; \
	if [ -n "$$new" ]; then echo "Commit the generated files:"; echo "$$new"; exit 1; fi

.PHONY: test
test: ## Run Go tests with the race detector
	go test -race -count=1 ./...

.PHONY: test-deploy
test-deploy: ## Test the deployment scripts with fake programs
	bash test/deploy/scripts.sh

# Needs ansible-playbook, which ansible-lint brings along. It is not a part of verify.
.PHONY: test-ansible
test-ansible: ## Test the roles of the host baseline without changing this host
	ansible-playbook --inventory localhost, --connection local $(wildcard test/deploy/ansible/*.yml)
	bash test/deploy/ansible/sandbox.sh

# Needs Docker, and for SYSTEM=vm also QEMU and cloud-localds. It is not a part of verify.
SYSTEM ?= container
.PHONY: test-system
test-system: snapshot ## Install Nodekeep on a new Debian 13 and test it there
	bash test/system/run.sh $(SYSTEM)

.PHONY: build
build: ## Build static binaries into bin/, with the web interface if it was built
	CGO_ENABLED=0 go build -trimpath -ldflags '$(LDFLAGS)' -o bin/ ./cmd/...

.PHONY: build-all
build-all: web-build build ## Build the web interface, then binaries that contain it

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
web-verify: web-install ## Check, test, and build the web interface
	pnpm --dir web api:check
	pnpm --dir web typecheck
	pnpm --dir web lint
	pnpm --dir web test
	pnpm --dir web build

.PHONY: clean
clean: ## Remove build output
	rm -rf bin dist
	find web/dist -mindepth 1 ! -name .gitkeep -delete
