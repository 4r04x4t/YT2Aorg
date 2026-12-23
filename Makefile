# Developer entry points. Run `make help` for the list.

GOLANGCI_LINT_VERSION := v2.16.0
LEFTHOOK_VERSION      := v2.3.2
GORELEASER_VERSION    := v2.20.5

GOLANGCI_LINT := go run github.com/golangci/golangci-lint/v2/cmd/golangci-lint@$(GOLANGCI_LINT_VERSION)
GORELEASER    := go run github.com/goreleaser/goreleaser/v2@$(GORELEASER_VERSION)
GOBIN         := $(shell go env GOPATH)/bin

.DEFAULT_GOAL := help
.PHONY: help build fmt lint test cover check hooks snapshot tidy release-check

help: ## Show this help
	@awk 'BEGIN {FS = ":.*## "} /^[a-z-]+:.*## / {printf "  %-13s %s\n", $$1, $$2}' $(MAKEFILE_LIST)

build: ## Build the yt2aorg binary into ./bin
	CGO_ENABLED=0 go build -trimpath -o bin/yt2aorg ./cmd/yt2aorg

fmt: ## Format the code
	$(GOLANGCI_LINT) fmt

lint: ## Run go vet and golangci-lint
	go vet ./...
	$(GOLANGCI_LINT) run

test: ## Run all tests with the race detector
	go test -race ./...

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

release-check: ## Check that VERSION=x.y.z can be tagged; publishes nothing
	@sh scripts/release-check.sh "$(VERSION)"
