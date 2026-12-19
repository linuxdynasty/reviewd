.PHONY: help vet test verify

help: ## List available targets
	@grep -hE '^[a-zA-Z0-9_-]+:.*?## ' $(MAKEFILE_LIST) | \
		awk 'BEGIN {FS = ":.*?## "} {printf "  %-10s %s\n", $$1, $$2}'

vet: ## Run go vet across all packages
	@go vet ./...

test: ## Run unit tests with race detector
	@go test -race -count=1 ./...

verify: vet test ## Run full local verification (vet + race tests)
