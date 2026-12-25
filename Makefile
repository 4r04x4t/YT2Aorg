# Developer entry points. Run `make help` for the list.

GOLANGCI_LINT_VERSION := v2.16.0
LEFTHOOK_VERSION      := v2.3.2
GORELEASER_VERSION    := v2.20.5

GOLANGCI_LINT := go run github.com/golangci/golangci-lint/v2/cmd/golangci-lint@$(GOLANGCI_LINT_VERSION)
GORELEASER    := go run github.com/goreleaser/goreleaser/v2@$(GORELEASER_VERSION)
GOBIN         := $(shell go env GOPATH)/bin

.DEFAULT_GOAL := help
.PHONY: help build colab fmt lint test cover check hooks snapshot server-bundle tidy web web-check release-check

help: ## Show this help
	@awk 'BEGIN {FS = ":.*## "} /^[a-z-]+:.*## / {printf "  %-13s %s\n", $$1, $$2}' $(MAKEFILE_LIST)

build: ## Build the yt2aorg binary into ./bin
	CGO_ENABLED=0 go build -trimpath -o bin/yt2aorg ./cmd/yt2aorg

COLAB_DIR ?= bin/colab-build
colab: ## Make a folder for Google Colab: program, checksum, notebooks and guide (COLAB_DIR=...)
	go run ./deploy/colab/notebook -build $(COLAB_DIR)

fmt: ## Format the code
	$(GOLANGCI_LINT) fmt

lint: ## Run go vet and golangci-lint
	go vet ./...
	$(GOLANGCI_LINT) run

test: ## Run all tests with the race detector
	go test -race -timeout 20m ./...

cover: ## Run tests and enforce the coverage threshold
	scripts/coverage.sh

tidy: ## Verify go.mod and go.sum are tidy
	go mod tidy -diff

check: tidy lint cover ## Run every check CI runs

hooks: ## Install the git hooks (lefthook)
	go install github.com/evilmartians/lefthook/v2@$(LEFTHOOK_VERSION)
	$(GOBIN)/lefthook install

snapshot: ## Build release artifacts locally without publishing
	$(GORELEASER) check
	$(GORELEASER) build --snapshot --clean

SERVER_BUNDLE ?= $(HOME)/.local/share/yt2aorg-work/port4/server-bundle

server-bundle: ## Build a folder that installs a server without a release (SERVER_BUNDLE=dir)
	sh scripts/server-bundle.sh "$(SERVER_BUNDLE)"

web: ## Build the web interface into the Go package that embeds it
	cd web && npm ci --ignore-scripts && npm run build

web-check: web ## Run every check of the web interface (needs a Playwright Chromium)
	cd web && npm run lint && npm run check && npm run legacy && npm test && npm run size && npm run e2e && npm run e2e:server
	@test -z "$$(git status --porcelain -- internal/adapters/web/dist)" || \
		{ echo "internal/adapters/web/dist differs from the sources; commit the result of 'make web'"; exit 1; }

release-check: ## Check that VERSION=x.y.z can be tagged; publishes nothing
	@sh scripts/release-check.sh "$(VERSION)"
