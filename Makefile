-include .env
export

COMPOSE_FILE := deploy/docker-compose.yml
GO_DIR := services/go-orchestrator
GO_IMAGE := golang:1.23-alpine
MIGRATION_DATABASE_URL ?= postgresql://neondb_owner:vietsales_owner_dev_pass@localhost:5432/neondb?sslmode=disable
DATABASE_URL ?= postgresql://vietsales_app:vietsales_app_dev_pass@localhost:5432/neondb?sslmode=disable
VALKEY_URL ?= redis://localhost:6379/0
VIETSALES_APP_PASSWORD ?= vietsales_app_dev_pass

.PHONY: up down migrate-up migrate-down seed test-go

up:
	chmod +x deploy/scripts/init_local_db.sh
	docker compose -f $(COMPOSE_FILE) up -d

down:
	docker compose -f $(COMPOSE_FILE) down

migrate-up:
	psql "$(MIGRATION_DATABASE_URL)" -v ON_ERROR_STOP=1 -f deploy/migrations/000001_schema_and_indexes.up.sql
	psql "$(MIGRATION_DATABASE_URL)" -v ON_ERROR_STOP=1 -f deploy/migrations/000002_rls_policies.up.sql
	psql "$(MIGRATION_DATABASE_URL)" -v ON_ERROR_STOP=1 -v app_password="$(VIETSALES_APP_PASSWORD)" -f deploy/scripts/bootstrap_app_role.sql

migrate-down:
	psql "$(MIGRATION_DATABASE_URL)" -v ON_ERROR_STOP=1 -f deploy/migrations/000002_rls_policies.down.sql
	psql "$(MIGRATION_DATABASE_URL)" -v ON_ERROR_STOP=1 -f deploy/migrations/000001_schema_and_indexes.down.sql

seed:
	@if command -v go >/dev/null 2>&1; then \
		cd $(GO_DIR) && MIGRATION_DATABASE_URL="$(MIGRATION_DATABASE_URL)" go run ./cmd/seed; \
	else \
		docker run --rm --network host -v "$(CURDIR)/$(GO_DIR):/src" -v vietsales_gomodcache:/go/pkg/mod -w /src \
			-e MIGRATION_DATABASE_URL="$(MIGRATION_DATABASE_URL)" \
			$(GO_IMAGE) go run ./cmd/seed; \
	fi

test-go:
	@if command -v go >/dev/null 2>&1; then \
		cd $(GO_DIR) && DATABASE_URL="$(DATABASE_URL)" MIGRATION_DATABASE_URL="$(MIGRATION_DATABASE_URL)" VALKEY_URL="$(VALKEY_URL)" go test -v -count=1 ./...; \
	else \
		docker run --rm --network host -v "$(CURDIR)/$(GO_DIR):/src" -v vietsales_gomodcache:/go/pkg/mod -w /src \
			-e DATABASE_URL="$(DATABASE_URL)" \
			-e MIGRATION_DATABASE_URL="$(MIGRATION_DATABASE_URL)" \
			-e VALKEY_URL="$(VALKEY_URL)" \
			$(GO_IMAGE) go test -v -count=1 ./...; \
	fi
