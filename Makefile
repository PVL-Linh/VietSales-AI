ENV_FILE := $(if $(wildcard .env.VietSalesAI),.env.VietSalesAI,.env)
-include $(ENV_FILE)
export

COMPOSE_FILE := deploy/docker-compose.yml
COMPOSE_ENV_FLAG := $(if $(wildcard $(ENV_FILE)),--env-file $(ENV_FILE),)
GO_DIR := services/go-orchestrator
GO_IMAGE := golang:1.23-alpine
PY_DIR := services/python-ai
PY_IMAGE := python:3.12-slim
MIGRATION_DATABASE_URL ?= postgresql://neondb_owner:vietsales_owner_dev_pass@localhost:25432/neondb?sslmode=disable
DATABASE_URL ?= postgresql://vietsales_app:vietsales_app_dev_pass@localhost:25432/neondb?sslmode=disable
VALKEY_URL ?= redis://localhost:26379/0
VIETSALES_APP_PASSWORD ?= vietsales_app_dev_pass

.PHONY: up up-full down build-images migrate-up migrate-down seed test-go test-python eval-ai eval-ai-en

up:
	chmod +x deploy/scripts/init_local_db.sh
	docker compose $(COMPOSE_ENV_FLAG) -f $(COMPOSE_FILE) up -d

up-full:
	chmod +x deploy/scripts/init_local_db.sh
	docker compose $(COMPOSE_ENV_FLAG) -f $(COMPOSE_FILE) --profile app up -d --build

down:
	docker compose $(COMPOSE_ENV_FLAG) -f $(COMPOSE_FILE) --profile app down

build-images:
	docker compose $(COMPOSE_ENV_FLAG) -f $(COMPOSE_FILE) --profile app build go-orchestrator python-ai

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

test-python:
	@if command -v python3.12 >/dev/null 2>&1 && python3.12 -m pytest --version >/dev/null 2>&1; then \
		cd $(PY_DIR) && VALKEY_URL="$(VALKEY_URL)" python3.12 -m pytest -v; \
	else \
		docker run --rm --network host \
			-v "$(CURDIR):/workspace" \
			-v vietsales_pipcache:/root/.cache/pip \
			-w /workspace/$(PY_DIR) \
			-e VALKEY_URL="$(VALKEY_URL)" \
			-e CONTRACTS_DIR="/workspace/contracts" \
			$(PY_IMAGE) sh -c "pip install -q -e '.[dev]' && pytest -v"; \
	fi

eval-ai:
	@if command -v python3.12 >/dev/null 2>&1 && python3.12 -c "import fastapi, httpx, pydantic" >/dev/null 2>&1; then \
		PYTHONPATH="$(CURDIR)/$(PY_DIR)" python3.12 evals/run_eval.py; \
	else \
		docker run --rm --network host \
			-v "$(CURDIR):/workspace" \
			-v vietsales_pipcache:/root/.cache/pip \
			-w /workspace \
			-e PYTHONPATH="/workspace/$(PY_DIR)" \
			-e CONTRACTS_DIR="/workspace/contracts" \
			-e EVAL_MODE="$(or $(EVAL_MODE),mock)" \
			$(PY_IMAGE) sh -c "pip install -q -e $(PY_DIR) && python evals/run_eval.py"; \
	fi

eval-ai-en:
	@if command -v python3.12 >/dev/null 2>&1 && python3.12 -c "import fastapi, httpx, pydantic" >/dev/null 2>&1; then \
		PYTHONPATH="$(CURDIR)/$(PY_DIR)" python3.12 evals/run_eval.py --dataset evals/dataset_en.json; \
	else \
		docker run --rm --network host \
			-v "$(CURDIR):/workspace" \
			-v vietsales_pipcache:/root/.cache/pip \
			-w /workspace \
			-e PYTHONPATH="/workspace/$(PY_DIR)" \
			-e CONTRACTS_DIR="/workspace/contracts" \
			-e EVAL_MODE="$(or $(EVAL_MODE),mock)" \
			$(PY_IMAGE) sh -c "pip install -q -e $(PY_DIR) && python evals/run_eval.py --dataset evals/dataset_en.json"; \
	fi
