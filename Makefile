.PHONY: help up down logs build test lint fmt vet tidy clean migrate-up migrate-down

help: ## Show this help
	@grep -E '^[a-zA-Z_-]+:.*?## .*$$' $(MAKEFILE_LIST) | awk 'BEGIN {FS = ":.*?## "}; {printf "%-20s %s\n", $$1, $$2}'

# ─── Local stack ───
up: ## Start docker stack (postgres, redis, nats)
	docker compose -f deploy/docker-compose.yml up -d

down: ## Stop docker stack
	docker compose -f deploy/docker-compose.yml down

logs: ## Tail docker stack logs
	docker compose -f deploy/docker-compose.yml logs -f --tail=100

ps: ## Show docker stack status
	docker compose -f deploy/docker-compose.yml ps

# ─── Build & run ───
build: ## Build all binaries to bin/
	@mkdir -p bin
	go build -o bin/api      ./cmd/api
	@echo "Built bin/api"

run-api: ## Run api binary directly
	go run ./cmd/api

# ─── Code quality ───
test: ## Run all tests
	go test -race -timeout 60s ./...

test-v: ## Run all tests verbose
	go test -race -v -timeout 60s ./...

bench: ## Run benchmarks
	go test -bench=. -benchmem -run=^$$ ./...

lint: ## Run golangci-lint
	golangci-lint run ./...

fmt: ## Format all code
	go fmt ./...

vet: ## Run go vet
	go vet ./...

tidy: ## Tidy go.mod
	go mod tidy

check: fmt vet lint test ## Full quality pass

# ─── Migrations ───
migrate-up: ## Apply pending DB migrations
	@migrate -path scripts/migrations -database "postgres://$$POSTGRES_USER:$$POSTGRES_PASSWORD@$$POSTGRES_HOST:$$POSTGRES_PORT/$$POSTGRES_DB?sslmode=disable" up

migrate-down: ## Rollback last DB migration
	@migrate -path scripts/migrations -database "postgres://$$POSTGRES_USER:$$POSTGRES_PASSWORD@$$POSTGRES_HOST:$$POSTGRES_PORT/$$POSTGRES_DB?sslmode=disable" down 1

migrate-create: ## Create new migration: make migrate-create NAME=add_something
	@migrate create -ext sql -dir scripts/migrations -seq $(NAME)

# ─── Cleanup ───
clean: ## Remove build artifacts
	rm -rf bin/ coverage.out coverage.html
