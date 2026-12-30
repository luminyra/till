GO ?= go
BUF ?= buf
# An application: what is left uncovered is mostly process-level failure
# paths. Coverage counts the integration tests, which need Docker or
# TILL_TEST_DATABASE_URL.
COVER_MIN ?= 84
SDK_COVER_MIN ?= 95
USAGE_TESTS := sdk/go/usage/integration

# Inside the Luminyra workspace, build against the local libraries in
# ../go.work; a standalone checkout, such as CI, uses published versions.
WORKSPACE := $(abspath $(dir $(lastword $(MAKEFILE_LIST)))../go.work)
export GOWORK ?= $(if $(wildcard $(WORKSPACE)),$(WORKSPACE),off)

.DEFAULT_GOAL := help
.PHONY: help generate fmt fmt-check tidy vet fix test sdk-cover cover check integration live run build image

help: ## List the available targets
	@awk 'BEGIN { FS = ":.*## " } /^[a-z-]+:.*## / { printf "  %-12s %s\n", $$1, $$2 }' $(MAKEFILE_LIST)

generate: ## Generate the Go bindings of the API
	sh scripts/generate.sh "$(GO)" "$(BUF)"

fmt: ## Format Go source files
	gofmt -w .

fmt-check: ## Verify Go source formatting
	@files="$$(gofmt -l .)" || exit 1; \
	test -z "$$files" || { echo "Run gofmt on:"; echo "$$files"; exit 1; }

tidy: ## Verify module metadata against the selected dependencies
	GOWORK=off $(GO) mod tidy -diff
	cd api && GOWORK=off $(GO) mod tidy -diff
	cd event && GOWORK=off $(GO) mod tidy -diff
	cd sdk/go && GOWORK=off $(GO) mod tidy -diff
	cd $(USAGE_TESTS) && GOWORK=off $(GO) mod tidy -diff

vet: ## Run Go static analysis, the integration tests included
	$(GO) vet -tags=integration ./...
	cd api && $(GO) vet ./...
	cd event && $(GO) vet ./...
	cd sdk/go && $(GO) vet ./...
	cd $(USAGE_TESTS) && GOWORK=off $(GO) vet -tags=integration ./...

fix: ## Fail if go fix would change a file in any module (the CI gate)
	@status=0; for dir in . api event sdk/go $(USAGE_TESTS); do \
		work="$$GOWORK"; [ "$$dir" != $(USAGE_TESTS) ] || work=off; \
		out=$$(cd "$$dir" && export GOWORK="$$work" && $(GO) fix -diff ./... && $(GO) fix -tags=integration -diff ./...) || status=1; \
		if [ -n "$$out" ]; then printf '%s\n' "$$out"; status=1; fi; \
	done; exit $$status

test: ## Run the unit tests of every module
	$(GO) test -count=1 ./...
	cd api && $(GO) test -count=1 ./...
	cd event && $(GO) test -count=1 ./...
	cd sdk/go && $(GO) test -count=1 ./...

# The PostgreSQL store of sdk/go/usage is tested in a module of its own, which
# brings the driver, so coverage merges both runs.
sdk-cover: ## Test the SDK module with the race detector and check its coverage
	@set -eu; tmp=$$(mktemp -d); out="$$tmp/all"; trap 'rm -r "$$tmp"' EXIT; \
	(cd sdk/go; $(GO) test -race -count=1 -coverprofile="$$tmp/unit" ./...); \
	DIR=$(USAGE_TESTS) GOWORK=off ./scripts/integration.sh "$(GO)" -coverpkg=github.com/luminyra/till/sdk/go/usage -coverprofile="$$tmp/sql"; \
	awk 'NR == 1 { print; next } FNR == 1 { next } { k = $$1 " " $$2; if (!(k in c)) o[++n] = k; c[k] += $$3 } \
		END { for (i = 1; i <= n; i++) print o[i], c[o[i]] }' "$$tmp/unit" "$$tmp/sql" > "$$out"; \
	cd sdk/go; $(GO) tool cover -func="$$out" > "$$tmp/report"; \
	awk -v min="$(SDK_COVER_MIN)" '/^total:/ { print "sdk coverage: " $$NF " (minimum " min "%)"; found = 1; pass = $$NF+0 >= min } END { exit !(found && pass) }' "$$tmp/report"

cover: ## Check unit, integration and end-to-end coverage with the race detector
	@set -eu; tmp=$$(mktemp -d); trap 'rm -r "$$tmp"' EXIT; \
	./scripts/integration.sh "$(GO)" -shuffle=on -coverpkg=./... -coverprofile="$$tmp/cover"; \
	awk '!/\.pb\.go:|stripetest|alipaytest|wechatpaytest|appstoretest/' "$$tmp/cover" > "$$tmp/source"; \
	$(GO) tool cover -func="$$tmp/source" > "$$tmp/report"; \
	awk -v min="$(COVER_MIN)" '/^total:/ { print "source coverage: " $$NF " (minimum " min "%)"; found = 1; pass = $$NF+0 >= min } END { exit !(found && pass) }' "$$tmp/report"

check: fmt-check tidy vet fix test sdk-cover cover ## Run the repository checks

integration: ## Run unit and integration tests against a disposable PostgreSQL
	./scripts/integration.sh "$(GO)"
	DIR=$(USAGE_TESTS) GOWORK=off ./scripts/integration.sh "$(GO)"

live: ## Run the opt-in test against Stripe's test mode, with STRIPE_SECRET_KEY=sk_test_...
	$(GO) test -count=1 -run Live -v ./internal/adapter/stripe/

run: ## Run till with the configuration file CONFIG, deploy/till.toml by default
	$(GO) run ./cmd/till -config $(or $(CONFIG),deploy/till.toml)

build: ## Build bin/till
	CGO_ENABLED=0 $(GO) build -trimpath -o bin/till ./cmd/till

image: ## Build the till image from the workspace root, using go.work
	docker build --build-arg GOPROXY="$$($(GO) env GOPROXY)" -f Dockerfile -t till:dev ..
