.PHONY: run build index-docs docker-up docker-down test

## Run backend locally (requires .env + PostgreSQL with pgvector)
run:
	@echo "Starting Go backend..."
	@set -a && . ./.env && set +a && go run ./cmd/api

## Build binary
build:
	go build -ldflags="-w -s" -o bin/server ./cmd/api

## Start Docker services (PostgreSQL + pgvector + backend)
docker-up:
	docker compose up --build -d
	@echo "Services ready:"
	@echo "  Backend:  http://localhost:8280"
	@echo "  Postgres: localhost:5432"

## Stop Docker services
docker-down:
	docker compose down

## Index test documents into pgvector
index-docs:
	@echo "Indexing testdocs/ ..."
	@set -a && . ./.env && set +a && go run ./cmd/api --index ./testdocs

## Run unit tests
test:
	go test ./... -race -v

## Healthcheck
ping:
	curl -s http://localhost:8280/healthz
