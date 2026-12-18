.DEFAULT_GOAL := help

BINARY := jellyseen
CSS_IN := assets/css/input.css
CSS_OUT := assets/static/app.css

.PHONY: help generate build run test lint

help: ## Show available targets
	@awk 'BEGIN {FS = ":.*## "} /^[a-z]+:.*## / {printf "  %-10s %s\n", $$1, $$2}' $(MAKEFILE_LIST)

generate: ## Regenerate sqlc, templ and the CSS (commit the output)
	sqlc generate
	go tool templ generate
	tailwindcss -i $(CSS_IN) -o $(CSS_OUT) --minify

build: ## Build the binary
	CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o $(BINARY) ./cmd/jellyseen

run: ## Run with the settings in .env
	set -a && . ./.env && set +a && go run ./cmd/jellyseen

test: ## Run every test with the race detector
	go test -race ./...

lint: ## Run golangci-lint
	golangci-lint run ./...
