# Common tasks. `make` on its own lists them.

GO_VERSION := $(shell grep -m1 '^go ' go.mod | cut -d' ' -f2)
# Podman if installed, otherwise Docker
CONTAINER ?= $(shell command -v podman 2>/dev/null || command -v docker 2>/dev/null)
DATE := $$(date '+%Y-%m-%d-%H-%M-%S')

.DEFAULT_GOAL := help

.PHONY: help
help: ## List the targets
	@grep -E '^[a-z-]+:.*## ' $(MAKEFILE_LIST) | awk -F':.*## ' '{printf "  %-14s %s\n", $$1, $$2}'

.PHONY: dev
dev: ## Run the site locally with made-up people (data thrown away on exit)
	go run ./cmd/devserver

.PHONY: build
build: ## Build the server into bin/
	CGO_ENABLED=0 go build -trimpath -o bin/secret-santa ./cmd/secret-santa

.PHONY: test
test: ## Run the tests
	go test ./...

.PHONY: race
race: ## Run the tests with the race detector, as CI does
	go test -race ./...

.PHONY: vet
vet: ## go vet
	go vet ./...

.PHONY: fmt
fmt: ## Format the code
	gofmt -w .

.PHONY: fmt-check
fmt-check: ## Fail if any file isn't formatted
	@out=$$(gofmt -l .); if [ -n "$$out" ]; then echo "Not formatted:"; echo "$$out"; exit 1; fi

.PHONY: vulncheck
vulncheck: ## Check dependencies for known vulnerabilities
	go run golang.org/x/vuln/cmd/govulncheck@latest ./...

.PHONY: check
check: fmt-check vet race vulncheck ## Everything CI's test job runs

.PHONY: image
image: ## Build the container image locally as secret-santa:dev
	@if [ -z "$(CONTAINER)" ]; then echo "Neither podman nor docker is installed"; exit 1; fi
	$(CONTAINER) build --build-arg GO_VERSION=$(GO_VERSION) -f Containerfile -t secret-santa:dev .

.PHONY: actions
actions: ## Run the GitHub workflows locally with act
	act

.PHONY: test-release
test-release: ## Pre-release that builds an image tagged test-<date>, without moving :latest
	gh release create test-$(DATE) --prerelease --notes "This is a test release $(DATE)"

# Usage: make release [BUMP=major|minor|patch] [VERSION=v1.2.3]
BUMP ?= minor
.PHONY: release
release: ## Release the next vX.Y.Z (minor by default; BUMP=patch or VERSION=v1.2.3)
	./scripts/release.sh $(BUMP) $(VERSION)
