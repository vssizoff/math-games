.PHONY: help generate build test test-integration vet frontend-build up-dev up-prod down-dev down-prod logs-dev logs-prod migrate backup

help:
	@echo "Targets:"
	@echo "  make generate          Regenerate Go and frontend game-type registries"
	@echo "  make build             Build Go backend binary and frontend dist"
	@echo "  make test              Run Go unit tests"
	@echo "  make test-integration  Run Go tests including DB integration tests (TEST_DATABASE_URL required)"
	@echo "  make up-dev            Build and start dev stack (podman-compose -f dev.compose.yaml)"
	@echo "  make up-prod           Build and start prod-like stack (podman-compose -f compose.yaml)"
	@echo "  make down-dev          Stop dev stack"
	@echo "  make down-prod         Stop prod-like stack"
	@echo "  make logs-dev          Follow dev logs"
	@echo "  make logs-prod         Follow prod logs"
	@echo "  make migrate           Apply migrations inside running backend container (dev stack)"
	@echo "  make backup            Dump PostgreSQL and export uploads volume"

generate:
	cd backend && go run ./cmd/genregistry -types ../game-types -out internal/gametypes
	node scripts/gen-frontend-registry.mjs

build:
	cd backend && go build -o bin/server ./cmd/server
	cd frontend && npm install --no-audit --no-fund && npm run build

test:
	cd backend && go test ./... -count=1

test-integration:
	cd backend && go test ./... -count=1 -timeout 180s

vet:
	cd backend && go vet ./...
	cd frontend && npm run typecheck

frontend-build:
	cd frontend && npm run build

up-dev:
	podman-compose -f dev.compose.yaml up -d --build --force-recreate

up-prod:
	podman-compose -f compose.yaml up -d --build --force-recreate

down-dev:
	podman-compose -f dev.compose.yaml down

down-prod:
	podman-compose -f compose.yaml down

logs-dev:
	podman-compose -f dev.compose.yaml logs -f

logs-prod:
	podman-compose -f compose.yaml logs -f

migrate:
	podman-compose -f dev.compose.yaml exec backend /usr/local/bin/server migrate

# Backup DB + uploads volume. Set COMPOSE_FILE=compose.yaml for prod.
COMPOSE_FILE ?= dev.compose.yaml
BACKUP_DIR ?= backups/$(shell date -u +%Y%m%dT%H%M%SZ)

backup:
	mkdir -p $(BACKUP_DIR)
	podman-compose -f $(COMPOSE_FILE) exec -T db sh -c 'pg_dump -U "$${POSTGRES_USER}" -d "$${POSTGRES_DB}" --clean --if-exists' > $(BACKUP_DIR)/db.sql
	PROJECT=$$(podman-compose -f $(COMPOSE_FILE) config | awk '/^name:/{print $$2; exit}'); \
	VOLUME=$$(podman volume ls --format '{{.Name}}' | grep -E "^$${PROJECT}_.*uploads" | head -n1); \
	test -n "$$VOLUME" || { echo "uploads volume not found"; exit 1; }; \
	podman volume export "$$VOLUME" -o $(BACKUP_DIR)/uploads.tar
	@echo "Backup written to $(BACKUP_DIR)"
