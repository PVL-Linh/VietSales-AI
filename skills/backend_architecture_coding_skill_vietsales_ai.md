---
name: vietsales-ai-backend-skill
description: Backend Monorepo architecture (Go Core Orchestrator + Python AI Runtime/Workers), Neon PostgreSQL RLS rules, and mandatory engineering guardrails for VietSales AI (V1).
version: 1.0.0
---

# VietSales AI – Backend Architecture & Coding Skill

This document defines the canonical directory structure, service boundaries, and non-negotiable engineering rules for the **VietSales AI** backend. All APIs, database migrations, background workers, and AI agent flows must strictly adhere to this specification.

## 1. Backend Workspace Structure

The backend is split into **two independent services** sharing contracts and infrastructure (**Neon PostgreSQL, Valkey/Redis, Pinecone Serverless, S3/MinIO, LiteLLM/vLLM**):
- **Synchronous Chat & Tools:** Internal HTTP / MCP (Streamable HTTP).
- **Asynchronous PDF/DOCX Ingestion:** Redis Streams (`XADD` → `XREADGROUP` → `XACK` + `XAUTOCLAIM`).

```text
vietsales-ai/
├── contracts/
│   ├── openapi/
│   │   └── api-v1.yaml               # Canonical REST & WebSocket contract (Go ↔ FE)
│   └── tools/
│       └── tool-schemas.json         # JSON Schema for the 8 Tool Gateway tools (Go ↔ Python)
│
├── deploy/
│   ├── docker-compose.yml            # Local stack: Postgres, Valkey, MinIO (Pinecone Serverless is remote)
│   ├── migrations/                   # Versioned SQL migrations for Neon PostgreSQL (with RLS)
│   └── monitoring/                   # Prometheus, Grafana, OpenTelemetry configs
│
└── services/
    ├── go-orchestrator/              # Core Backend + AI Orchestrator + Tool Gateway (Go)
    └── python-ai/                    # AI Agent Runtime + MCP Tools + Ingestion Worker (Python)
```

---

## 2. Go Core & Orchestrator (`services/go-orchestrator/`)

Owns **100% of business logic, authentication, RBAC, PostgreSQL (RLS), Tool Gateway, WebSocket/SSE streaming, and deterministic price/stock verification**.

```text
services/go-orchestrator/
├── cmd/
│   └── server/
│       └── main.go                   # Entrypoint, DI wiring, graceful shutdown
├── internal/
│   ├── config/                       # Env loader (Neon Pooled URL, Valkey, Pinecone, LiteLLM, Python URL)
│   ├── middleware/
│   │   ├── auth.go                   # JWT verification, RBAC (admin | sales_manager | sales)
│   │   ├── tenant_rls.go             # Opens Tx and runs `SET LOCAL app.current_tenant_id`
│   │   ├── rate_limit.go             # Valkey/Redis rate limiter
│   │   └── request_id.go             # Injects request_id for logs and error payloads
│   ├── api/                          # Thin HTTP/WS Handlers (parse, validate, call service)
│   │   ├── auth_handler.go           # /auth/login, /refresh, /logout
│   │   ├── catalog_handler.go        # CRUD Products, Variants, Prices, Inventory, Excel Imports
│   │   ├── conversation_handler.go   # Live Inbox, /assign, /takeover, /release, /close
│   │   ├── widget_handler.go         # /widget/sessions, WS /widget/ws, /widget/consent
│   │   ├── crm_handler.go            # CRUD Customers, Leads, Sales Activities
│   │   ├── knowledge_handler.go      # Upload PDF/DOCX -> S3 -> Redis Streams, /approve
│   │   └── tool_gateway_handler.go   # Internal endpoint executing 8 tools via short-lived run_token
│   ├── orchestrator/                 # Real-time AI & Handoff Orchestration
│   │   ├── runner.go                 # Calls Python Agent, cancels context immediately on Takeover
│   │   ├── verifier.go               # Deterministic verification of product_id, price & stock vs tool_calls
│   │   ├── mcp_client.go             # Parallel tool execution (errgroup + per-tool timeout)
│   │   └── handoff.go                # Conversation state machine + optimistic locking (`version`)
│   ├── service/                      # Pure domain services (Catalog, Import, CRM, Knowledge)
│   ├── repository/                   # PostgreSQL queries (pgx / sqlc) executed strictly inside RLS Tx
│   ├── queue/
│   │   ├── producer.go               # Redis Streams XADD (`stream:pdf_ingestion`, `MAXLEN ~ 10000`)
│   │   └── pubsub.go                 # Subscribes to ingestion progress events for realtime UI updates
│   └── pkg/
│       ├── errors/                   # Unified error response: `{code, message, request_id}`
│       └── storage/                  # S3 / MinIO client (Presigned URLs, object upload/delete)
├── tests/
│   ├── rls_isolation_test.go         # MANDATORY: Verifies 0 cross-tenant data leakage
│   └── verifier_test.go              # Verifies 100% price & inventory accuracy guard
└── go.mod
```

---

## 3. Python AI Runtime & Workers (`services/python-ai/`)

**NEVER connects directly to PostgreSQL.** Must be deployed as **separate containers** for low-latency chat (`agent_service` / `tool_server`) and CPU/RAM-heavy document processing (`ingestion_worker`).

```text
services/python-ai/
├── shared/
│   ├── config.py                     # Settings (LiteLLM/vLLM URL, Pinecone Serverless, Valkey, S3)
│   ├── schemas.py                    # Pydantic models matching `contracts/tools/tool-schemas.json`
│   ├── vector_store.py               # VectorStore interface backed by Pinecone Serverless
│   └── llm_client.py                 # OpenAI-compatible client for vLLM / LiteLLM
├── agent_service/                    # FastAPI — Low-latency Agent Runtime
│   ├── main.py                       # Endpoint: POST /internal/v1/agent/run
│   ├── prompts/                      # Git-versioned prompt templates (v1.0, v1.1...)
│   │   ├── system_base.md            # Core safety & prompt-injection defense layer
│   │   └── sales_furniture.md        # Furniture consultant persona, intent & lead extraction
│   ├── agent.py                      # LLM loop + Tool Gateway calls (max 5 tool calls per run)
│   └── tool_gateway_client.py        # Calls Go Tool Gateway using short-lived run_token
├── tool_server/                      # FastAPI + FastMCP (Streamable HTTP /mcp)
│   ├── main.py                       # Validates X-Internal-Secret & X-Tenant-ID headers
│   └── tools/                        # Specialized Python tools (data/table analysis if needed)
├── ingestion_worker/                 # Standalone Redis Streams Consumer container
│   ├── worker.py                     # XREADGROUP + XAUTOCLAIM (stale job recovery) + DLQ + XACK
│   ├── parser.py                     # Docling / PyMuPDF heading-aware chunking + metadata
│   └── indexer.py                    # Batch embeddings -> VectorStore (Pinecone Serverless) upsert on approval
└── evals/                            # Automated AI Quality Evaluation
    ├── datasets/
    │   ├── tuning_set.jsonl          # Dataset for prompt iteration
    │   └── acceptance_set.jsonl      # Held-out acceptance dataset (NEVER used for tuning)
    └── run_eval.py                   # Measures Recall@5 >= 90%, Intent >= 90%, Lead >= 95%
```

---

## 4. Non-Negotiable Backend Guardrails

1. **Multi-Tenant Isolation & Neon RLS:**
   - All Go application queries must connect using the non-`BYPASSRLS` role (`vietsales_app`) via Neon's **Pooled URL**, opening a transaction and executing `SET LOCAL app.current_tenant_id = $1`.
   - Use Neon's **Direct URL** exclusively for schema migrations.
   - Python AI must **never** receive PostgreSQL credentials; LLMs must **never** be passed `tenant_id`, `user_id`, or RBAC roles in prompts or tool arguments.
2. **Furniture Data Precision:**
   - Currency (VND) must use `NUMERIC(18,0)` in PostgreSQL and `int64` (or integer string) in JSON—never `float`.
   - Dimensions must be stored as `INT` in millimeters (`width_mm`, `height_mm`, `depth_mm`).
3. **100% Deterministic Price & Stock Verification:**
   - Every AI response referencing `product_id`, `variant_id`, prices, or stock levels must be cross-checked by `verifier.go` against the `tool_calls` logged for that exact `agent_run_id`.
   - On mismatch: trigger 1 retry. If still mismatched: return a safe fallback message and transition conversation to `waiting_human`.
4. **Takeover Concurrency & Immediate Cancellation:**
   - Human takeover must use optimistic locking (`WHERE id = $1 AND version = $2`) to prevent two agents from claiming the same conversation.
   - Upon takeover, immediately cancel the active `context.Context` for any in-flight AI run so the AI never replies after an agent joins.
5. **Consent Enforcement (Vietnam Personal Data Protection Law 91/2025/QH15):**
   - The `create_lead` tool in Go Tool Gateway must reject execution if `customers.consent_at IS NULL`.
6. **Idempotency & Vector Hygiene (`VectorStore` / Pinecone Serverless):**
   - Widget messages require `client_msg_id` (`UNIQUE(conversation_id, client_msg_id)`).
   - Write tools (`create_lead`, `update_lead`, `request_handoff`) require an `idempotency_key`.
   - All RAG vector operations must go through a `VectorStore` interface backed by **Pinecone Serverless** with strict tenant isolation via `namespace = tenant_id`.
   - Vector IDs must be deterministic: `{document_id}#chunk_{index:04d}` to guarantee idempotent upserts and clean per-document deletion.
   - Chunks must be embedded and upserted into Pinecone **only after** `POST /knowledge/documents/{id}/approve` transitions the document to `approved`.
   - **Zero customer PII** (`customers`, `leads`, `messages`) and **zero product catalog rows** (`products`, `product_variants`, `product_prices`, `inventory`) may ever be stored in Pinecone — Pinecone stores approved knowledge policy/document chunks only.

---

## 5. Backend Development Workflow

1. Update `contracts/openapi/api-v1.yaml` or `contracts/tools/tool-schemas.json` first.
2. Add versioned SQL migration in `deploy/migrations/` (include RLS policy for any new tenant-scoped table).
3. Implement in Go: `repository` → `service` → `api` → unit & `rls_isolation_test.go`.
4. If AI logic changes: update Pydantic schemas & prompts in `services/python-ai/`, then run `evals/run_eval.py`.