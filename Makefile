# Developer entry points. Run `make help` to list them; CI runs `make check`.
# Tool versions come from mise.toml (`make tools` installs them).

# Put the tools pinned in mise.toml first on PATH even when mise isn't activated
# in the calling shell, as with IDE tasks, scripts and AI agents. Without mise,
# tools come from PATH as usual.
ifneq ($(shell command -v mise 2>/dev/null),)
export PATH := $(shell mise bin-paths 2>/dev/null | tr '\n' ':')$(PATH)
endif

BINARY  := netbox-trueup-ai
MODULE  := github.com/zeddD1abl0/netbox-trueup-ai
VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
LDFLAGS := -s -w -X $(MODULE)/internal/version.version=$(VERSION)

# NetBox release whose source `make reference` fetches (docs/adr/0003). Keep it
# in step with netboxtest.Version, the image in internal/netboxtest/compose.yaml
# and the base of internal/netboxtest/branching/Dockerfile.
NETBOX_VERSION ?= 4.7.2
REFERENCE_DIR  := .cache/reference/netbox-$(NETBOX_VERSION)

# The disposable local NetBox (internal/netboxtest/README.md). Only ever on
# 127.0.0.1; set NETBOX_PORT to use another port. NETBOX_PROFILE chooses the
# NetBox that `make netbox-up` starts and `make test-integration` tests
# against: stock, or branching, with netbox-branching and a worker. Neither
# variable is named TRUEUP_..., because TrueUp rejects TRUEUP_ variables it
# doesn't know.
NETBOX_PORT       ?= 8000
NETBOX_PROFILE    ?= stock
NETBOX_COMPOSE    := docker compose --file internal/netboxtest/compose.yaml
NETBOX_TOKEN_FILE := .cache/netbox/token

# Fails a recipe unless NETBOX_PROFILE names one profile, since Compose would
# quietly start no NetBox for a profile it doesn't know.
# The profiles are filter's patterns, so a % in NETBOX_PROFILE matches nothing.
# In CI (CI is set), NETBOX_PROFILE must be given: a misspelled variable would
# otherwise test the stock NetBox in the branching job, whose tests would skip.
# NETBOXTEST_PROFILE, which the tests read, must agree with it if it is set.
CHECK_NETBOX_PROFILE = $(if $(and $(filter 1,$(words $(NETBOX_PROFILE))),$(filter stock branching,$(NETBOX_PROFILE))),,$(error NETBOX_PROFILE is "$(NETBOX_PROFILE)": use stock or branching))$(if $(and $(CI),$(filter file,$(origin NETBOX_PROFILE))),$(error NETBOX_PROFILE isn't set: in CI, name the profile to test))$(if $(and $(NETBOXTEST_PROFILE),$(filter-out $(NETBOX_PROFILE),$(NETBOXTEST_PROFILE))),$(error NETBOXTEST_PROFILE is "$(NETBOXTEST_PROFILE)" but NETBOX_PROFILE is "$(NETBOX_PROFILE)": set NETBOX_PROFILE))

# The packages sqlc generates, as sqlc.yaml names them (its out: lines). They
# hold nothing but generated files.
SQLC_OUT := $(shell sed -n 's/^[[:space:]]*out:[[:space:]]*//p' sqlc.yaml)

# The spec packages (docs/adr/0023). Each keeps a snapshot of NetBox's OpenAPI
# schema in testdata/openapi.json, from which its choice values are generated
# into choices_gen.go.
SPEC_PKGS := internal/model/dcim

# The web UI's generated files: templ's Go beside the .templ files, and the
# esbuild bundle under internal/web/assets/dist.
WEB_DIR  := internal/web
WEB_DIST := $(WEB_DIR)/assets/dist

.DEFAULT_GOAL := help

.PHONY: help
help: ## List available targets
	@awk 'BEGIN {FS = ":.*## "} /^[a-zA-Z_-]+:.*## / {printf "  %-16s %s\n", $$1, $$2}' $(MAKEFILE_LIST)

.PHONY: tools
tools: ## Install the pinned toolchain with mise and the web build's npm packages
	mise install
	mise exec -- npm ci

.PHONY: hooks
hooks: ## Install Git hooks (format, lint, secret scan, commit message)
	lefthook install

.PHONY: build
build: ## Build the binary into ./bin
	CGO_ENABLED=0 go build -trimpath -ldflags "$(LDFLAGS)" -o bin/$(BINARY) ./cmd/$(BINARY)

.PHONY: test
test: ## Run tests with the race detector
	go test -race -shuffle=on ./...

# Each package with integration tests starts its own NetBox, of the profile
# NETBOX_PROFILE names, which takes about 4 minutes and 1 GB, or its own
# PostgreSQL, which takes seconds, so packages run one at a time (-p 1). The
# long timeout applies to each package.
.PHONY: test-integration
test-integration: ## Run tests and integration tests against a disposable NetBox (NETBOX_PROFILE, default stock) and PostgreSQL (needs Docker)
	$(CHECK_NETBOX_PROFILE)
	@echo "Integration tests against the $(NETBOX_PROFILE) NetBox"
	NETBOXTEST_PROFILE=$(NETBOX_PROFILE) go test -race -shuffle=on -tags integration -p 1 -timeout 30m ./...

# --build rebuilds the branching profile's image when branching/ changes; with
# nothing changed, Docker's cache makes it a no-op.
.PHONY: netbox-up
netbox-up: ## Start a disposable NetBox (NETBOX_PROFILE, default stock) on 127.0.0.1 (port NETBOX_PORT, default 8000) and provision a token
	$(CHECK_NETBOX_PROFILE)
	NETBOX_PORT=$(NETBOX_PORT) $(NETBOX_COMPOSE) --profile $(NETBOX_PROFILE) up --build --detach --wait --wait-timeout 1200
	go run ./internal/netboxtest/cmd/netbox-token -url http://127.0.0.1:$(NETBOX_PORT) -out $(NETBOX_TOKEN_FILE)

# Every profile, so that it stops whichever is running.
.PHONY: netbox-down
netbox-down: ## Stop the disposable NetBox, of either profile, and delete its data
	$(NETBOX_COMPOSE) --profile '*' down --volumes --remove-orphans
	rm -f $(NETBOX_TOKEN_FILE)

# SQLC_FRESH generates the sqlc packages afresh into the directory "$tmp",
# from a copy of sqlc.yaml and internal/store, leaving the tree alone.
SQLC_FRESH = mkdir -p "$$tmp/internal" && cp sqlc.yaml "$$tmp/" && cp -R internal/store "$$tmp/internal/" && \
	for d in $(SQLC_OUT); do rm -f "$$tmp/$$d"/*.go; done && \
	sqlc generate --no-remote --file "$$tmp/sqlc.yaml"

# CHOICES_FRESH generates each spec package's choice values afresh into
# "$tmp", from its schema snapshot, leaving the tree alone.
CHOICES_FRESH = for d in $(SPEC_PKGS); do mkdir -p "$$tmp/$$d" && \
	go run ./internal/model/openapi/cmd/netbox-choices -schema "$$d/testdata/openapi.json" \
		-package "$$(basename "$$d")" -out "$$tmp/$$d/choices_gen.go" || exit 1; done

# TEMPL_FRESH generates the templ templates afresh into "$tmp", leaving the
# tree alone.
TEMPL_FRESH = mkdir -p "$$tmp/$(WEB_DIR)" && cp -R "$(WEB_DIR)/." "$$tmp/$(WEB_DIR)/" && \
	rm -f "$$tmp/$(WEB_DIR)"/*_templ.go && templ generate -path "$$tmp/$(WEB_DIR)"

# WEB_FRESH bundles the web UI's JavaScript and CSS afresh into "$tmp",
# leaving the tree alone.
WEB_FRESH = node scripts/build-web.mjs --outdir "$$tmp/$(WEB_DIST)"

# The packages are replaced whole, so that a deleted query file leaves no
# file behind, and only once every generator has succeeded, so that a mistake
# in the SQL, a snapshot or a template leaves the old code in place.
.PHONY: generate
generate: ## Regenerate the Go code generated from SQL (sqlc), schema snapshots (choices), templ templates and the web bundle
	@tmp=$$(mktemp -d) && trap 'rm -rf "$$tmp"' EXIT && $(SQLC_FRESH) && $(CHOICES_FRESH) && $(TEMPL_FRESH) && $(WEB_FRESH) && \
	for d in $(SQLC_OUT); do mkdir -p "$$d" && rm -f "$$d"/*.go && cp "$$tmp/$$d"/*.go "$$d"/; done && \
	for d in $(SPEC_PKGS); do cp "$$tmp/$$d/choices_gen.go" "$$d/"; done && \
	rm -f "$(WEB_DIR)"/*_templ.go && cp "$$tmp/$(WEB_DIR)"/*_templ.go "$(WEB_DIR)"/ && \
	rm -rf "$(WEB_DIST)" && mkdir -p "$(WEB_DIST)" && cp "$$tmp/$(WEB_DIST)"/* "$(WEB_DIST)"/

# Compares fresh output with the tree, so that a changed, missing or extra
# file fails.
.PHONY: generate-check
generate-check: ## Check that the generated code matches its sources
	@tmp=$$(mktemp -d) && trap 'rm -rf "$$tmp"' EXIT && $(SQLC_FRESH) && $(CHOICES_FRESH) && $(TEMPL_FRESH) && $(WEB_FRESH) && \
	for d in $(SQLC_OUT); do \
		diff -r "$$d" "$$tmp/$$d" || { echo "$$d doesn't match the SQL it is generated from: run make generate and commit the result"; exit 1; }; \
	done && \
	for d in $(SPEC_PKGS); do \
		diff "$$d/choices_gen.go" "$$tmp/$$d/choices_gen.go" || { echo "$$d/choices_gen.go doesn't match the schema snapshot it is generated from: run make generate and commit the result"; exit 1; }; \
	done && \
	for f in "$$tmp/$(WEB_DIR)"/*_templ.go; do \
		b=$$(basename "$$f"); \
		diff "$(WEB_DIR)/$$b" "$$f" || { echo "$(WEB_DIR)/$$b doesn't match its .templ file: run make generate and commit the result"; exit 1; }; \
	done && \
	for f in "$(WEB_DIR)"/*_templ.go; do \
		b=$$(basename "$$f"); \
		test -f "$$tmp/$(WEB_DIR)/$$b" || { echo "$(WEB_DIR)/$$b has no .templ source: run make generate and commit the result"; exit 1; }; \
	done && \
	diff -r "$(WEB_DIST)" "$$tmp/$(WEB_DIST)" || { echo "$(WEB_DIST) doesn't match its sources: run make generate and commit the result"; exit 1; }

# Rewrites each spec package's schema snapshot from the schema of a fresh
# disposable NetBox, of the stock profile, which takes about 4 minutes to start, regenerates the
# choice values from it, and then checks the specs against it. Review the
# difference before committing it: it is how NetBox's API changed.
.PHONY: schema
schema: ## Refresh the OpenAPI schema snapshots from a disposable NetBox, regenerate, and check the specs (needs Docker)
	NETBOXTEST_PROFILE=stock go test -tags integration -run '^TestLiveSchema$$' -count=1 -timeout 30m $(addprefix ./,$(SPEC_PKGS)) -args -update
	$(MAKE) generate
	go test -count=1 $(addprefix ./,$(SPEC_PKGS))

.PHONY: fmt
fmt: ## Format Go code
	golangci-lint fmt

.PHONY: lint
lint: ## Lint Go code
	golangci-lint run

.PHONY: vuln
vuln: ## Report known vulnerabilities in code we call
	govulncheck ./...

.PHONY: lint-repo
lint-repo: ## Lint workflows and Markdown, and scan Git history for secrets
	actionlint
	zizmor .
	markdownlint-cli2
	gitleaks git --redact --no-banner

.PHONY: check
check: lint lint-repo generate-check test vuln build ## Run everything CI runs but the integration tests

.PHONY: reference
reference: ## Fetch NetBox source at NETBOX_VERSION into .cache/reference
	@if [ -d "$(REFERENCE_DIR)" ]; then \
		echo "$(REFERENCE_DIR) already exists"; \
	else \
		git clone --quiet --depth 1 --branch v$(NETBOX_VERSION) https://github.com/netbox-community/netbox.git "$(REFERENCE_DIR)"; \
		echo "NetBox $(NETBOX_VERSION) source is in $(REFERENCE_DIR)"; \
	fi

.PHONY: clean
clean: ## Remove build output
	rm -rf bin dist
