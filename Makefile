.PHONY: help fmt line-cap vet test verify

help: ## List available targets
	@grep -hE '^[a-zA-Z0-9_-]+:.*?## ' $(MAKEFILE_LIST) | \
		awk 'BEGIN {FS = ":.*?## "} {printf "  %-10s %s\n", $$1, $$2}'

fmt: ## Check Go formatting across the repository
	@unfmt="$$(gofmt -l .)"; test -z "$$unfmt" || { printf 'unformatted Go files:\n%s\n' "$$unfmt" >&2; exit 1; }

line-cap: ## Check Go file line-cap gate
	@bash scripts/check-line-cap.sh

vet: ## Run go vet across all packages
	@go vet ./...

test: ## Run unit tests with race detector and required 120s timeout
	@go test -race -timeout 120s -count=1 ./...

verify: fmt line-cap vet test ## Run local gates: gofmt, line-cap, vet, and race tests (CI adds golangci-lint and fuzz)
