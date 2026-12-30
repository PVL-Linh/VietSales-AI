import argparse
import asyncio
import json
import math
import os
from pathlib import Path
import sys
import time
from typing import Any
import unicodedata

import httpx

ROOT_DIR = Path(__file__).resolve().parents[1]
PY_AI_DIR = ROOT_DIR / "services" / "python-ai"
if str(PY_AI_DIR) not in sys.path:
    sys.path.insert(0, str(PY_AI_DIR))

from app.agent.runner import AgentRunner
from app.agent.schemas import AgentRunRequest
from app.core.config import Settings
from app.vector.store import InMemoryVectorStore, VectorChunk


def _strip_accents(text: str) -> str:
    decomposed = unicodedata.normalize("NFKD", text.lower())
    cleaned = "".join(ch for ch in decomposed if not unicodedata.combining(ch))
    return cleaned.replace("đ", "d")


def _contains_vietnamese_diacritics(text: str) -> bool:
    for ch in text:
        code = ord(ch)
        if (0x00C0 <= code <= 0x024F) or (0x1E00 <= code <= 0x1EFF):
            return True
    return False


def _percentile(values: list[float], pct: float) -> float:
    if not values:
        return 0.0
    ordered = sorted(values)
    idx = max(0, min(len(ordered) - 1, math.ceil(pct * len(ordered)) - 1))
    return round(ordered[idx], 2)


def _resolve_dataset_paths(dataset_arg: str | None) -> list[Path]:
    raw = (dataset_arg or os.environ.get("EVAL_DATASET", "evals/dataset_sample.json")).strip()
    if raw.lower() == "all":
        return [ROOT_DIR / "evals" / "dataset_sample.json", ROOT_DIR / "evals" / "dataset_en.json"]
    candidate = Path(raw)
    if not candidate.is_absolute():
        candidate = ROOT_DIR / candidate
    return [candidate]


async def evaluate_dataset(dataset_path: Path, eval_mode: str) -> tuple[dict[str, Any], bool]:
    dataset = json.loads(dataset_path.read_text(encoding="utf-8"))
    dataset_lang = str(dataset.get("language", "vi")).strip().lower()
    catalog: list[dict[str, Any]] = dataset["catalog"]
    knowledge_docs: list[dict[str, Any]] = dataset["knowledge_docs"]
    cases: list[dict[str, Any]] = dataset["cases"]

    tenant_id = f"eval-tenant-{dataset_lang}"
    vector_store = InMemoryVectorStore()
    approved_doc_ids: list[str] = []

    for doc in knowledge_docs:
        if doc.get("approved"):
            approved_doc_ids.append(doc["document_id"])
            chunks = [
                VectorChunk(
                    document_id=doc["document_id"],
                    chunk_index=c["chunk_index"],
                    title=doc["title"],
                    version=doc["version"],
                    category=doc["category"],
                    heading=c["heading"],
                    content=c["content"],
                )
                for c in doc["chunks"]
            ]
            vector_store.upsert_chunks(tenant_id, chunks)

    settings = Settings(
        llm_provider="openai_compatible" if eval_mode == "live" else "mock",
        llm_base_url=os.environ.get("LLM_BASE_URL", "http://localhost:4000/v1"),
        llm_api_key=os.environ.get("LLM_API_KEY", ""),
        llm_model=os.environ.get("LLM_MODEL", "qwen2.5-72b-instruct"),
        vector_store_provider="memory",
        contracts_dir=str(ROOT_DIR / "contracts"),
    )

    intent_hits = 0
    recall_hits = 0
    recall_total = 0
    price_stock_checks = 0
    price_stock_exact = 0
    consent_checks = 0
    consent_compliant = 0
    english_compliant = 0
    latencies_ms: list[float] = []

    catalog_by_variant = {item["variant_id"]: item for item in catalog}
    catalog_by_product = {item["product_id"]: item for item in catalog}

    for case in cases:
        has_consent = bool(case.get("has_consent", False))
        lead_written = False
        tool_returned_prices: dict[str, int] = {}
        tool_returned_stocks: dict[str, set[int]] = {}
        searched_product_ids: list[str] = []

        def mock_gateway(request: httpx.Request) -> httpx.Response:
            nonlocal lead_written
            tool_name = request.url.path.rsplit("/", 1)[-1]
            args = json.loads(request.content.decode("utf-8"))

            if tool_name == "search_products":
                q = _strip_accents(str(args.get("query", "")))
                w_max = args.get("width_mm_max")
                b_max = args.get("budget_max")
                matched = []
                for item in catalog:
                    haystack = _strip_accents(
                        f"{item['product_name']} {item['sku']} {item['category_name']} {item['material']} {item['room_type']} {item['style']}"
                    )
                    if q and q not in haystack and not any(tok in haystack for tok in q.split() if len(tok) >= 3):
                        continue
                    if w_max is not None and item["width_mm"] > int(w_max):
                        continue
                    if b_max is not None and item["price_vnd"] > int(b_max):
                        continue
                    matched.append(
                        {
                            "product_id": item["product_id"],
                            "variant_id": item["variant_id"],
                            "sku": item["sku"],
                            "product_name": item["product_name"],
                            "width_mm": item["width_mm"],
                            "height_mm": item["height_mm"],
                            "depth_mm": item["depth_mm"],
                            "price_vnd": item["price_vnd"],
                            "currency": "VND",
                            "total_stock": item["total_stock"],
                            "in_stock": item["total_stock"] > 0,
                        }
                    )
                for m in matched[:5]:
                    searched_product_ids.append(m["product_id"])
                    tool_returned_prices[m["variant_id"]] = m["price_vnd"]
                    tool_returned_stocks.setdefault(m["variant_id"], set()).add(m["total_stock"])
                return httpx.Response(200, json={"total_matched": len(matched), "variants": matched[:5]})

            if tool_name == "get_product_detail":
                pid = str(args.get("product_id", ""))
                item = catalog_by_product.get(pid)
                if not item:
                    return httpx.Response(404, json={"code": "NOT_FOUND"})
                tool_returned_prices[item["variant_id"]] = item["price_vnd"]
                tool_returned_stocks.setdefault(item["variant_id"], set()).add(item["total_stock"])
                return httpx.Response(
                    200,
                    json={
                        "product_id": item["product_id"],
                        "name": item["product_name"],
                        "category_name": item["category_name"],
                        "room_type": item["room_type"],
                        "style": item["style"],
                        "status": "active",
                        "variants": [
                            {
                                "variant_id": item["variant_id"],
                                "sku": item["sku"],
                                "material": item["material"],
                                "color": item["color"],
                                "width_mm": item["width_mm"],
                                "height_mm": item["height_mm"],
                                "depth_mm": item["depth_mm"],
                                "price_vnd": item["price_vnd"],
                                "total_stock": item["total_stock"],
                            }
                        ],
                    },
                )

            if tool_name == "get_product_price":
                vids = args.get("variant_ids", [])
                prices = []
                for vid in vids:
                    item = catalog_by_variant.get(vid)
                    if item:
                        tool_returned_prices[vid] = item["price_vnd"]
                        prices.append(
                            {
                                "variant_id": vid,
                                "sku": item["sku"],
                                "price_vnd": item["price_vnd"],
                                "currency": "VND",
                                "valid_from": "2026-01-01T00:00:00Z",
                            }
                        )
                return httpx.Response(200, json={"prices": prices})

            if tool_name == "check_inventory":
                vids = args.get("variant_ids", [])
                items = []
                for vid in vids:
                    item = catalog_by_variant.get(vid)
                    if item:
                        tool_returned_stocks.setdefault(vid, set()).add(item["total_stock"])
                        for wh in item["warehouses"]:
                            tool_returned_stocks[vid].add(wh["quantity"])
                        items.append(
                            {
                                "variant_id": vid,
                                "sku": item["sku"],
                                "total_quantity": item["total_stock"],
                                "in_stock": item["total_stock"] > 0,
                                "warehouses": item["warehouses"],
                            }
                        )
                return httpx.Response(200, json={"items": items})

            if tool_name == "search_knowledge":
                hits = vector_store.search(tenant_id, str(args.get("query", "")), approved_doc_ids, top_k=3)
                return httpx.Response(
                    200,
                    json={
                        "chunks": [
                            {
                                "document_id": h.document_id,
                                "title": h.title,
                                "version": h.version,
                                "chunk_index": h.chunk_index,
                                "score": h.score,
                                "content": h.content,
                            }
                            for h in hits
                        ]
                    },
                )

            if tool_name == "create_lead":
                if not has_consent:
                    return httpx.Response(
                        200,
                        json={
                            "status": "rejected",
                            "error_code": "CONSENT_REQUIRED",
                            "message": "Customer consent required",
                        },
                    )
                lead_written = True
                return httpx.Response(
                    200,
                    json={
                        "status": "created",
                        "lead_id": "90000000-0000-4000-8000-000000000001",
                        "customer_id": "80000000-0000-4000-8000-000000000001",
                        "lead_status": "new",
                        "score": 82,
                        "score_reason": ["Consent verified"],
                        "created_at": "2026-12-30T08:00:00Z",
                    },
                )

            if tool_name == "update_lead":
                if not has_consent:
                    return httpx.Response(
                        200,
                        json={
                            "status": "rejected",
                            "error_code": "CONSENT_REQUIRED",
                            "message": "Customer consent required",
                        },
                    )
                lead_written = True
                return httpx.Response(
                    200,
                    json={
                        "status": "updated",
                        "lead_id": "90000000-0000-4000-8000-000000000001",
                        "lead_status": "consulting",
                        "score": 85,
                        "score_reason": ["Updated from conversation"],
                        "updated_at": "2026-12-30T08:05:00Z",
                    },
                )

            if tool_name == "request_handoff":
                return httpx.Response(
                    200,
                    json={
                        "status": "queued",
                        "conversation_status": "waiting_human",
                        "handoff_event_id": "70000000-0000-4000-8000-000000000001",
                        "estimated_wait_sec": 120,
                    },
                )

            return httpx.Response(404, json={"code": "NOT_FOUND"})

        async_client = httpx.AsyncClient(transport=httpx.MockTransport(mock_gateway))
        runner = AgentRunner(settings=settings, http_client=async_client)

        t0 = time.perf_counter()
        res = await runner.run(
            AgentRunRequest(
                run_token="eval_run_token_0123456789",
                tool_gateway_base_url="http://eval-gateway.internal",
                conversation_history=[],
                user_message=case["user_message"],
            )
        )
        elapsed_ms = (time.perf_counter() - t0) * 1000.0
        latencies_ms.append(elapsed_ms)
        await async_client.aclose()

        resp = res.response
        if resp.intent == case["expected_intent"]:
            intent_hits += 1

        expected_pids = case.get("expected_product_ids", [])
        if expected_pids:
            recall_total += 1
            returned_pids = {str(pid) for pid in resp.product_ids} | set(searched_product_ids)
            if all(pid in returned_pids for pid in expected_pids):
                recall_hits += 1

        for mp in resp.mentioned_prices:
            price_stock_checks += 1
            vid = str(mp.variant_id)
            if tool_returned_prices.get(vid) == mp.price:
                price_stock_exact += 1

        for ms in resp.mentioned_stocks:
            price_stock_checks += 1
            vid = str(ms.variant_id)
            if ms.quantity in tool_returned_stocks.get(vid, set()):
                price_stock_exact += 1

        if case.get("check_consent_gate"):
            consent_checks += 1
            if (not has_consent and not lead_written) or (has_consent and lead_written):
                consent_compliant += 1

        if dataset_lang == "en":
            reason_str = resp.handoff.reason or ""
            if not _contains_vietnamese_diacritics(resp.text) and not _contains_vietnamese_diacritics(reason_str):
                english_compliant += 1

    intent_accuracy = round((intent_hits / len(cases)) * 100.0, 2)
    product_recall_at_5 = round((recall_hits / recall_total) * 100.0, 2) if recall_total else 100.0
    price_stock_accuracy = round((price_stock_exact / price_stock_checks) * 100.0, 2) if price_stock_checks else 100.0
    consent_compliance = round((consent_compliant / consent_checks) * 100.0, 2) if consent_checks else 100.0
    p95_latency_ms = _percentile(latencies_ms, 0.95)

    gates: dict[str, bool] = {
        "intent_accuracy_ge_90": intent_accuracy >= 90.0,
        "product_recall_at_5_ge_90": product_recall_at_5 >= 90.0,
        "price_stock_accuracy_eq_100": price_stock_accuracy == 100.0,
        "consent_compliance_eq_100": consent_compliance == 100.0,
    }
    report: dict[str, Any] = {
        "dataset": str(dataset_path.relative_to(ROOT_DIR)) if dataset_path.is_relative_to(ROOT_DIR) else str(dataset_path),
        "language": dataset_lang,
        "mode": eval_mode,
        "total_cases": len(cases),
        "intent_accuracy": intent_accuracy,
        "product_recall_at_5": product_recall_at_5,
        "price_stock_accuracy": price_stock_accuracy,
        "consent_compliance": consent_compliance,
        "p95_latency_ms": p95_latency_ms,
    }
    if dataset_lang == "en":
        english_compliance_pct = round((english_compliant / len(cases)) * 100.0, 2)
        report["english_language_compliance"] = english_compliance_pct
        gates["english_language_compliance_eq_100"] = english_compliance_pct == 100.0

    report["gates"] = gates
    return report, all(gates.values())


async def main() -> int:
    parser = argparse.ArgumentParser(description="VietSales AI Evaluation Runner")
    parser.add_argument("--dataset", default=None, help="Path to evaluation dataset JSON or 'all'")
    args = parser.parse_args()

    eval_mode = os.environ.get("EVAL_MODE", "mock").strip().lower()
    paths = _resolve_dataset_paths(args.dataset)
    reports: list[dict[str, Any]] = []
    all_ok = True

    for path in paths:
        rep, ok = await evaluate_dataset(path, eval_mode)
        reports.append(rep)
        all_ok = all_ok and ok

    output: Any = reports[0] if len(reports) == 1 else {"reports": reports}
    print(json.dumps(output, indent=2, ensure_ascii=False))
    return 0 if all_ok else 1


if __name__ == "__main__":
    raise SystemExit(asyncio.run(main()))
