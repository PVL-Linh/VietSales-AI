import io
import json
from pathlib import Path
from uuid import uuid4

from docx import Document
from fastapi.testclient import TestClient
import httpx
from jsonschema import Draft202012Validator, FormatChecker
from pypdf import PdfWriter
import pytest

from app.agent.runner import AgentRunner
from app.core.config import Settings
from app.main import create_app
from app.vector.store import InMemoryVectorStore, VectorChunk
from app.worker.extractor import extract_and_chunk
from app.worker.ingestion_worker import IngestionWorker


def _assert_strictly_english(text: str) -> None:
    assert text and text.strip(), "expected non-empty English text"
    for ch in text:
        code = ord(ch)
        assert not ((0x00C0 <= code <= 0x024F) or (0x1E00 <= code <= 0x1EFF)), (
            f"unexpected non-English diacritic {ch!r} in {text!r}"
        )


def _validate_agent_response_schema(settings: Settings, payload: dict) -> None:
    schema_path = Path(settings.contracts_dir) / "tools" / "agent-response-schema.json"
    schema = json.loads(schema_path.read_text(encoding="utf-8"))
    Draft202012Validator(schema, format_checker=FormatChecker()).validate(payload)


def _build_english_policy_docx() -> bytes:
    doc = Document()
    doc.add_heading("Structural Warranty Policy", level=1)
    doc.add_paragraph(
        "Solid hardwood frames carry a 5-year structural warranty. "
        "Italian full-grain leather and high-density D40 foam cushions are covered for 24 months."
    )
    doc.add_heading("White-Glove Delivery and Returns", level=1)
    doc.add_paragraph(
        "Complimentary white-glove delivery and in-room installation apply within Ho Chi Minh City "
        "and Hanoi for orders from 15,000,000 VND. Unopened items may be returned within 14 days."
    )
    buf = io.BytesIO()
    doc.save(buf)
    return buf.getvalue()


def _build_english_policy_pdf(text: str) -> bytes:
    writer = PdfWriter()
    page = writer.add_blank_page(width=612, height=792)
    escaped = text.replace("\\", "\\\\").replace("(", "\\(").replace(")", "\\)")
    stream_data = f"BT /F1 12 Tf 72 720 Td ({escaped}) Tj ET".encode("latin-1")
    from pypdf.generic import DecodedStreamObject, DictionaryObject, NameObject

    font_dict = DictionaryObject(
        {
            NameObject("/Type"): NameObject("/Font"),
            NameObject("/Subtype"): NameObject("/Type1"),
            NameObject("/BaseFont"): NameObject("/Helvetica"),
        }
    )
    font_ref = writer._add_object(font_dict)
    page[NameObject("/Resources")] = DictionaryObject(
        {NameObject("/Font"): DictionaryObject({NameObject("/F1"): font_ref})}
    )
    content_stream = DecodedStreamObject()
    content_stream.set_data(stream_data)
    page[NameObject("/Contents")] = writer._add_object(content_stream)
    buf = io.BytesIO()
    writer.write(buf)
    return buf.getvalue()


class _InMemoryMinIO:
    def __init__(self) -> None:
        self.objects: dict[str, bytes] = {}

    def get_object(self, bucket: str, key: str):
        data = self.objects[key]

        class _Obj:
            def read(self) -> bytes:
                return data

            def close(self) -> None:
                return None

            def release_conn(self) -> None:
                return None

        return _Obj()

    def put_object(self, bucket: str, key: str, stream: io.BytesIO, length: int, content_type: str = "") -> None:
        self.objects[key] = stream.read()


def test_english_all_five_modular_skills_loaded_dynamically() -> None:
    prod_id = str(uuid4())
    var_id = str(uuid4())
    doc_id = str(uuid4())
    gateway_tools_called: list[str] = []

    def gateway_handler(request: httpx.Request) -> httpx.Response:
        tool_name = request.url.path.rsplit("/", 1)[-1]
        gateway_tools_called.append(tool_name)
        assert tool_name != "load_skill"
        body = json.loads(request.content.decode("utf-8"))
        assert "tenant_id" not in body
        assert "user_id" not in body
        assert "conversation_id" not in body

        if tool_name == "search_products":
            return httpx.Response(
                200,
                json={
                    "total_matched": 1,
                    "variants": [
                        {
                            "product_id": prod_id,
                            "variant_id": var_id,
                            "sku": "SOFA-OSLO-L-280",
                            "product_name": "Oslo L-Shaped Italian Leather Sofa",
                            "width_mm": 2800,
                            "height_mm": 850,
                            "depth_mm": 1750,
                            "price_vnd": 38500000,
                            "currency": "VND",
                            "total_stock": 7,
                            "in_stock": True,
                        }
                    ],
                },
            )
        if tool_name == "check_inventory":
            return httpx.Response(
                200,
                json={
                    "items": [
                        {
                            "variant_id": var_id,
                            "sku": "SOFA-OSLO-L-280",
                            "total_quantity": 7,
                            "in_stock": True,
                            "warehouses": [
                                {"code": "KHO-TD", "name": "Thu Duc Warehouse", "quantity": 5},
                                {"code": "KHO-HN", "name": "Long Bien Warehouse", "quantity": 2},
                            ],
                        }
                    ]
                },
            )
        if tool_name == "search_knowledge":
            return httpx.Response(
                200,
                json={
                    "chunks": [
                        {
                            "document_id": doc_id,
                            "title": "2026 English Warranty & Delivery Policy",
                            "version": 3,
                            "chunk_index": 0,
                            "score": 0.94,
                            "content": "Solid hardwood frames carry a 5-year structural warranty.",
                        }
                    ]
                },
            )
        if tool_name == "create_lead":
            return httpx.Response(
                200,
                json={
                    "status": "created",
                    "lead_id": str(uuid4()),
                    "customer_id": str(uuid4()),
                    "lead_status": "new",
                    "score": 82,
                    "score_reason": ["Customer shared buying intent (+40)"],
                },
            )
        if tool_name == "request_handoff":
            return httpx.Response(
                200,
                json={
                    "status": "queued",
                    "conversation_status": "waiting_human",
                    "handoff_event_id": str(uuid4()),
                    "estimated_wait_sec": 90,
                },
            )
        return httpx.Response(404, json={"code": "NOT_FOUND"})

    settings = Settings(internal_service_secret="en-suite-secret", llm_provider="mock", vector_store_provider="memory")
    http_client = httpx.AsyncClient(transport=httpx.MockTransport(gateway_handler))
    runner = AgentRunner(settings=settings, http_client=http_client)
    app = create_app(settings=settings, vector_store=InMemoryVectorStore(), agent_runner=runner)

    scenarios = [
        ("Recommend a living room sofa under 2.8m wide", "dimension_fit_check", False),
        ("Is the Oslo L-Shaped Sofa in stock at KHO-TD?", "inventory_check", False),
        ("What does your warranty cover for solid hardwood frames?", "warranty_and_policy", False),
        ("I have accepted the consent notice. Please register my lead for the Oslo sofa.", "lead_capture", False),
        ("The leather started peeling after two months, get me someone in charge", "human_handoff", True),
    ]

    with TestClient(app) as client:
        for message, expected_intent, expect_handoff in scenarios:
            resp = client.post(
                "/internal/v1/agent/run",
                headers={"X-Internal-Service-Token": "en-suite-secret"},
                json={
                    "run_token": "tok_en_suite_0123456789",
                    "tool_gateway_base_url": "http://go.internal",
                    "conversation_history": [],
                    "user_message": message,
                },
            )
            assert resp.status_code == 200
            payload = resp.json()["response"]
            _validate_agent_response_schema(settings, payload)
            _assert_strictly_english(payload["text"])
            assert payload["intent"] == expected_intent
            assert payload["handoff"]["required"] is expect_handoff
            if expect_handoff:
                _assert_strictly_english(payload["handoff"]["reason"])

    assert "search_products" in gateway_tools_called
    assert "check_inventory" in gateway_tools_called
    assert "search_knowledge" in gateway_tools_called
    assert "create_lead" in gateway_tools_called
    assert "request_handoff" in gateway_tools_called
    assert "load_skill" not in gateway_tools_called


def test_english_docx_and_pdf_policy_rag_pipeline_and_namespace_isolation() -> None:
    docx_chunks = extract_and_chunk(
        "warranty_and_shipping_en.docx",
        _build_english_policy_docx(),
        max_words=25,
        overlap_words=5,
    )
    assert len(docx_chunks) >= 2
    headings = {c.heading for c in docx_chunks}
    assert "Structural Warranty Policy" in headings
    assert "White-Glove Delivery and Returns" in headings
    for chunk in docx_chunks:
        _assert_strictly_english(chunk.content)

    pdf_chunks = extract_and_chunk(
        "return_policy_en.pdf",
        _build_english_policy_pdf("Standard catalog items may be returned unopened within 14 days."),
    )
    assert len(pdf_chunks) == 1
    assert "returned unopened within 14 days" in pdf_chunks[0].content

    tenant_a = str(uuid4())
    tenant_b = str(uuid4())
    doc_a = str(uuid4())
    doc_b = str(uuid4())
    file_key = f"{tenant_a}/{doc_a}/v1/warranty_and_shipping_en.docx"

    fake_minio = _InMemoryMinIO()
    fake_minio.objects[file_key] = _build_english_policy_docx()
    store = InMemoryVectorStore()

    callbacks: list[dict] = []

    def callback_handler(request: httpx.Request) -> httpx.Response:
        callbacks.append(json.loads(request.content.decode("utf-8")))
        return httpx.Response(200, json={"id": doc_a, "status": "pending_review"})

    settings = Settings(
        internal_service_secret="en-kb-secret",
        llm_provider="mock",
        vector_store_provider="memory",
        go_orchestrator_base_url="http://go.internal",
    )
    worker = IngestionWorker(
        settings=settings,
        vector_store=store,
        minio_client=fake_minio,
        http_client=httpx.Client(transport=httpx.MockTransport(callback_handler)),
    )

    worker.process_event(
        {
            "event_type": "kb.ingest",
            "tenant_id": tenant_a,
            "document_id": doc_a,
            "title": "2026 English Warranty & Shipping Policy",
            "version": 1,
            "file_key": file_key,
            "category": "warranty",
        }
    )
    assert len(callbacks) == 1
    assert callbacks[0]["status"] == "pending_review"
    assert callbacks[0]["chunk_count"] >= 2

    worker.process_event(
        {
            "event_type": "kb.pinecone_upsert",
            "tenant_id": tenant_a,
            "document_id": doc_a,
            "title": "2026 English Warranty & Shipping Policy",
            "version": 1,
            "category": "warranty",
            "vector_prefix": f"{doc_a}#",
        }
    )
    store.upsert_chunks(
        tenant_b,
        [
            VectorChunk(
                document_id=doc_b,
                chunk_index=0,
                title="Confidential Tenant B Warranty",
                version=1,
                category="warranty",
                content="Exclusive Tenant B 99-year hardwood warranty.",
            )
        ],
    )

    app = create_app(settings=settings, vector_store=store)
    with TestClient(app) as client:
        search_res = client.post(
            "/internal/v1/knowledge/search",
            headers={"X-Internal-Service-Token": "en-kb-secret"},
            json={
                "tenant_id": tenant_a,
                "query": "hardwood frame structural warranty leather 24 months",
                "approved_document_ids": [doc_a],
                "top_k": 3,
            },
        )
        assert search_res.status_code == 200
        chunks = search_res.json()["chunks"]
        assert len(chunks) >= 1
        assert all(c["document_id"] == doc_a for c in chunks)
        _assert_strictly_english(chunks[0]["content"])

        cross_res = client.post(
            "/internal/v1/knowledge/search",
            headers={"X-Internal-Service-Token": "en-kb-secret"},
            json={
                "tenant_id": tenant_a,
                "query": "Exclusive Tenant B 99-year hardwood warranty",
                "approved_document_ids": [doc_a, doc_b],
                "top_k": 5,
            },
        )
        assert cross_res.status_code == 200
        assert all(c["document_id"] != doc_b for c in cross_res.json()["chunks"])


def test_english_agent_run_pricing_inventory_pdpl_and_retry_self_correction() -> None:
    prod_id = str(uuid4())
    var_id = str(uuid4())

    def gateway_handler(request: httpx.Request) -> httpx.Response:
        tool_name = request.url.path.rsplit("/", 1)[-1]
        if tool_name == "search_products":
            return httpx.Response(
                200,
                json={
                    "total_matched": 1,
                    "variants": [
                        {
                            "product_id": prod_id,
                            "variant_id": var_id,
                            "sku": "SOFA-OSLO-L-280",
                            "product_name": "Oslo L-Shaped Italian Leather Sofa",
                            "width_mm": 2800,
                            "height_mm": 850,
                            "depth_mm": 1750,
                            "price_vnd": 38500000,
                            "currency": "VND",
                            "total_stock": 7,
                            "in_stock": True,
                        }
                    ],
                },
            )
        if tool_name == "create_lead":
            return httpx.Response(
                200,
                json={
                    "status": "rejected",
                    "error_code": "CONSENT_REQUIRED",
                    "message": "Customer consent is required under PDPL",
                },
            )
        return httpx.Response(404, json={"code": "NOT_FOUND"})

    settings = Settings(internal_service_secret="en-run-secret", llm_provider="mock", vector_store_provider="memory")
    http_client = httpx.AsyncClient(transport=httpx.MockTransport(gateway_handler))
    runner = AgentRunner(settings=settings, http_client=http_client)
    app = create_app(settings=settings, vector_store=InMemoryVectorStore(), agent_runner=runner)

    with TestClient(app) as client:
        r_price = client.post(
            "/internal/v1/agent/run",
            headers={"X-Internal-Service-Token": "en-run-secret"},
            json={
                "run_token": "tok_en_price_0123456789",
                "tool_gateway_base_url": "http://go.internal",
                "user_message": "How much is the Oslo L-Shaped Italian Leather Sofa?",
            },
        )
        assert r_price.status_code == 200
        p_resp = r_price.json()["response"]
        _validate_agent_response_schema(settings, p_resp)
        _assert_strictly_english(p_resp["text"])
        assert "38,500,000 VND" in p_resp["text"]
        assert p_resp["mentioned_prices"] == [{"variant_id": var_id, "price": 38500000}]
        assert p_resp["mentioned_stocks"] == [{"variant_id": var_id, "quantity": 7}]

        r_pdpl = client.post(
            "/internal/v1/agent/run",
            headers={"X-Internal-Service-Token": "en-run-secret"},
            json={
                "run_token": "tok_en_pdpl_0123456789",
                "tool_gateway_base_url": "http://go.internal",
                "user_message": "Please save my phone number +84909123456 and call me back.",
            },
        )
        assert r_pdpl.status_code == 200
        pdpl_resp = r_pdpl.json()["response"]
        _validate_agent_response_schema(settings, pdpl_resp)
        _assert_strictly_english(pdpl_resp["text"])
        assert "consent" in pdpl_resp["text"].lower()
        assert pdpl_resp["intent"] == "lead_capture"

        r_bad = client.post(
            "/internal/v1/agent/run",
            headers={"X-Internal-Service-Token": "en-run-secret"},
            json={
                "run_token": "tok_en_retry_0123456789",
                "tool_gateway_base_url": "http://go.internal",
                "user_message": "[HALLUCINATE_PRICE_ONCE] How much is the Oslo L-Shaped Italian Leather Sofa?",
            },
        )
        assert r_bad.status_code == 200
        assert r_bad.json()["response"]["mentioned_prices"][0]["price"] == 39000000

        r_fixed = client.post(
            "/internal/v1/agent/run",
            headers={"X-Internal-Service-Token": "en-run-secret"},
            json={
                "run_token": "tok_en_retry_0123456789",
                "tool_gateway_base_url": "http://go.internal",
                "user_message": "[HALLUCINATE_PRICE_ONCE] How much is the Oslo L-Shaped Italian Leather Sofa?",
                "retry_feedback": [
                    {
                        "field": "mentioned_prices",
                        "target": var_id,
                        "claimed": "39000000",
                        "reason": "price mismatch with verified tool output",
                    }
                ],
            },
        )
        assert r_fixed.status_code == 200
        fixed_resp = r_fixed.json()["response"]
        _validate_agent_response_schema(settings, fixed_resp)
        _assert_strictly_english(fixed_resp["text"])
        assert fixed_resp["mentioned_prices"] == [{"variant_id": var_id, "price": 38500000}]


def test_zero_non_vietsales_env_vars_in_python_and_evals() -> None:
    repo_root = Path(__file__).resolve().parents[3]
    scan_dirs = [repo_root / "services" / "python-ai" / "app", repo_root / "evals"]
    stray_prefix = "LEGAL_" + "AGENT_"
    for scan_dir in scan_dirs:
        for file_path in scan_dir.rglob("*.py"):
            content = file_path.read_text(encoding="utf-8")
            assert stray_prefix not in content, f"Stray env var prefix found in {file_path}"
