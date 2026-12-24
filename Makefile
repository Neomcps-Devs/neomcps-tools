# neomcps-tools: the CLI (cli/), its npm packages (npm/) and the Node SDK (sdk/node). `make help` lists the targets.
#
#   make check                    every check CI runs (.github/workflows/ci.yml), locally
#   make live HOST=<app url>      the live suite against a running neo (docs/DEVELOPMENT.md, "Live checks")
#   make live-fake                the live suite against a synthetic neo, approved by a fake person

# neo's app address, with its scheme: http://app.neo.localhost:24030 for a local neo. Never defaulted.
HOST ?=
# How long each sign-in waits for its approval (a Go duration).
WAIT ?= 5m
# An organization's slug for the consent screen to preselect (optional).
ORG ?=
GO ?= go
BUN ?= bun
NODE ?= node
GORELEASER ?= goreleaser

.DEFAULT_GOAL := help
.PHONY: help check cli-check npm-check sdk-check sdk-build live live-fake

help: ## List the targets
	@awk 'BEGIN {FS = ":.*## "} /^[a-z-]+:.*## / {printf "  %-12s %s\n", $$1, $$2}' $(MAKEFILE_LIST)

check: cli-check npm-check sdk-check ## Every check CI runs: the CLI's, its npm packages' and the SDK's

cli-check: ## The CLI: go vet, go test, the generated client against spec/openapi.json, goreleaser check
	cd cli && $(GO) vet ./...
	cd cli && $(GO) test ./...
	@# CI regenerates and diffs the tree; here the generated file is compared with what the spec generates now.
	@tmp=$$(mktemp -d) && cp cli/internal/api/neo.gen.go "$$tmp/" && (cd cli && $(GO) generate ./...) && \
		cmp -s "$$tmp/neo.gen.go" cli/internal/api/neo.gen.go; status=$$?; rm -rf "$$tmp"; \
		if [ $$status -ne 0 ]; then echo "cli/internal/api/neo.gen.go is not what spec/openapi.json generates" >&2; fi; \
		exit $$status
	cd cli && $(GORELEASER) check

npm-check: ## The CLI's npm packages: a snapshot release, types, tests, assembled and packed, installed and run
	cd cli && $(GORELEASER) release --snapshot --clean
	cd npm && $(BUN) install --frozen-lockfile
	cd npm && $(BUN) run check
	cd npm && $(BUN) test
	cd npm && $(BUN) run assemble
	cd npm && $(BUN) run smoke

sdk-check: ## The SDK: install, types, tests, the generated client against spec/openapi.json, the build in Node
	cd sdk/node && $(BUN) install --frozen-lockfile
	cd sdk/node && $(BUN) run check
	cd sdk/node && $(BUN) test
	@tmp=$$(mktemp -d) && cp -R sdk/node/src/client/generated "$$tmp/" && (cd sdk/node && $(BUN) run generate) && \
		diff -r "$$tmp/generated" sdk/node/src/client/generated; status=$$?; rm -rf "$$tmp"; exit $$status
	cd sdk/node && $(BUN) run build

sdk-build: ## Build the SDK into sdk/node/dist, as the live suite loads it
	cd sdk/node && $(BUN) install --frozen-lockfile && $(BUN) run build

live: ## The live suite against HOST (WAIT=5m per approval, ORG=<slug> to preselect; NEOMCPS_BROWSER approves)
	@if [ -z "$(HOST)" ]; then \
		echo "usage: make live HOST=<neo's app URL>, such as HOST=http://app.neo.localhost:24030" >&2; exit 2; fi
	$(MAKE) sdk-build
	cd cli && $(GO) run ./internal/live -host '$(HOST)' -wait '$(WAIT)' $(if $(ORG),-org '$(ORG)') \
		-sdk '$(CURDIR)/sdk/node/scripts/live.mjs' -node '$(NODE)'

live-fake: ## The live suite against a synthetic neo (cli/internal/fakeneo), with a fake person approving
	cd cli && $(GO) run ./internal/fakeneo run -- $(MAKE) -C '$(CURDIR)' live
