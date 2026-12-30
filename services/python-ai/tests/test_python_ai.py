import io
import json
import os
from pathlib import Path
from uuid import uuid4

from docx import Document
from fastapi.testclient import TestClient
import httpx
from jsonschema import Draft202012Validator, FormatChecker
from pypdf import PdfWriter
import pytest
import redis

from app.agent.llm_client import LLMCompletion, LLMToolCall
from app.agent.prompts import build_base_system_prompt
from app.agent.runner import AgentRunner
from app.agent.schemas import AgentRunRequest, RetryMismatch
from app.agent.skill_registry import SkillRegistry
from app.core.config import Settings
from app.main import create_app
from app.vector.store import InMemoryVectorStore, VectorChunk
from app.worker.extractor import extract_and_chunk
from app.worker.ingestion_worker import IngestionWorker


def _make_sample_docx_bytes() -> bytes:
    doc = Document()
    doc.add_heading("Chính sách bảo hành nội thất", level=1)
    doc.add_paragraph(
        "Khung gỗ sồi tự nhiên được bảo hành kết cấu 5 năm. "
        "Da bò Ý và đệm mút D40 bảo hành 24 tháng."
    )
    doc.add_heading("Chính sách vận chuyển lắp đặt", level=1)
    doc.add_paragraph("Miễn phí vận chuyển lắp đặt nội thành TP.HCM và Hà Nội cho đơn từ 15.000.000 VND.")
    buf = io.BytesIO()
    doc.save(buf)
    return buf.getvalue()


def _make_sample_pdf_bytes(text: str) -> bytes:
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


class _FakeMinIO:
    def __init__(self) -> None:
        self.objects: dict[str, bytes] = {}

    def get_object(self, bucket: str, key: str):
        data = self.objects[key]

        class _Resp:
            def read(self) -> bytes:
                return data

            def close(self) -> None:
                return None

            def release_conn(self) -> None:
                return None

        return _Resp()

    def put_object(self, bucket: str, key: str, stream: io.BytesIO, length: int, content_type: str = "") -> None:
        self.objects[key] = stream.read()


def test_security_zero_postgres_drivers_or_db_url() -> None:
    root = Path(__file__).resolve().parents[1]
    forbidden_tokens = [
        "psycopg",
        "asyncpg",
        "sqlalchemy",
        "pg8000",
        "DATA" + "BASE_URL",
    ]
    targets = list((root / "app").rglob("*.py")) + [root / "pyproject.toml"]
    for file_path in targets:
        content = file_path.read_text(encoding="utf-8")
        for token in forbidden_tokens:
            assert token not in content, f"Forbidden token {token} found in {file_path}"


def test_docx_and_pdf_extraction_and_chunking() -> None:
    docx_chunks = extract_and_chunk("warranty_policy.docx", _make_sample_docx_bytes(), max_words=20, overlap_words=5)
    assert len(docx_chunks) >= 2
    headings = {c.heading for c in docx_chunks}
    assert "Chính sách bảo hành nội thất" in headings
    assert "Chính sách vận chuyển lắp đặt" in headings

    pdf_chunks = extract_and_chunk("policy.pdf", _make_sample_pdf_bytes("Warranty 5 years for oak frame furniture"))
    assert len(pdf_chunks) == 1
    assert "Warranty 5 years" in pdf_chunks[0].content


def test_vector_store_namespace_isolation_filter_and_prefix_delete() -> None:
    store = InMemoryVectorStore()
    tenant_a = str(uuid4())
    tenant_b = str(uuid4())
    doc_a1 = str(uuid4())
    doc_a2 = str(uuid4())
    doc_b1 = str(uuid4())

    store.upsert_chunks(
        tenant_a,
        [
            VectorChunk(doc_a1, 0, "Bảo hành 2026", 2, "warranty", "Khung gỗ bảo hành 5 năm"),
            VectorChunk(doc_a2, 0, "Tài liệu nháp", 1, "warranty", "Khung gỗ bảo hành 99 năm"),
        ],
    )
    store.upsert_chunks(
        tenant_b,
        [
            VectorChunk(doc_b1, 0, "Bí mật Tenant B", 1, "warranty", "Khung gỗ bảo hành đặc biệt Tenant B"),
        ],
    )

    hits_a = store.search(tenant_a, "bảo hành khung gỗ", approved_document_ids=[doc_a1], top_k=5)
    assert len(hits_a) == 1
    assert hits_a[0].document_id == doc_a1

    cross_hits = store.search(tenant_a, "Bí mật Tenant B", approved_document_ids=[doc_a1, doc_b1], top_k=5)
    assert all(h.document_id != doc_b1 for h in cross_hits)

    assert store.search(tenant_a, "bảo hành", approved_document_ids=[], top_k=5) == []

    deleted = store.delete_by_prefix(tenant_a, f"{doc_a1}#")
    assert deleted == 1
    assert store.search(tenant_a, "bảo hành khung gỗ", approved_document_ids=[doc_a1], top_k=5) == []


def test_ingestion_worker_ingest_upsert_delete_and_valkey_stream() -> None:
    tenant_id = str(uuid4())
    doc_id = str(uuid4())
    file_key = f"{tenant_id}/{doc_id}/v1/warranty.docx"
    fake_minio = _FakeMinIO()
    fake_minio.objects[file_key] = _make_sample_docx_bytes()
    store = InMemoryVectorStore()

    callback_calls: list[dict] = []

    def handler(request: httpx.Request) -> httpx.Response:
        assert request.headers.get("X-Internal-Service-Token") == "test-internal-secret"
        callback_calls.append(json.loads(request.content.decode("utf-8")))
        return httpx.Response(200, json={"id": doc_id, "status": "pending_review"})

    mock_http = httpx.Client(transport=httpx.MockTransport(handler))
    stream_name = f"vietsales:kb:test:{uuid4().hex[:8]}"
    valkey_url = os.environ.get("VALKEY_URL", "redis://localhost:6381/0")
    rclient = redis.from_url(valkey_url, decode_responses=True)

    settings = Settings(
        internal_service_secret="test-internal-secret",
        valkey_url=valkey_url,
        kb_stream_name=stream_name,
        kb_consumer_group="test-group",
        kb_consumer_name="test-worker",
        go_orchestrator_base_url="http://go.internal",
    )
    worker = IngestionWorker(
        settings=settings,
        vector_store=store,
        minio_client=fake_minio,
        redis_client=rclient,
        http_client=mock_http,
    )
    worker.ensure_consumer_group()

    try:
        rclient.xadd(
            stream_name,
            {
                "event_type": "kb.ingest",
                "tenant_id": tenant_id,
                "document_id": doc_id,
                "payload": json.dumps(
                    {
                        "event_type": "kb.ingest",
                        "tenant_id": tenant_id,
                        "document_id": doc_id,
                        "title": "Chính sách bảo hành 2026",
                        "version": 1,
                        "file_key": file_key,
                        "category": "warranty",
                    }
                ),
            },
        )
        assert worker.poll_once(block_ms=500, count=5) == 1
        assert len(callback_calls) == 1
        assert callback_calls[0]["status"] == "pending_review"
        assert callback_calls[0]["chunk_count"] >= 2
        preview_key = callback_calls[0]["preview_key"]
        assert preview_key in fake_minio.objects

        worker.process_event(
            {
                "event_type": "kb.pinecone_upsert",
                "tenant_id": tenant_id,
                "document_id": doc_id,
                "title": "Chính sách bảo hành 2026",
                "version": 1,
                "category": "warranty",
                "vector_prefix": f"{doc_id}#",
            }
        )
        hits = store.search(tenant_id, "bảo hành khung gỗ sồi 5 năm", approved_document_ids=[doc_id], top_k=5)
        assert len(hits) >= 1
        assert hits[0].document_id == doc_id

        worker.process_event(
            {
                "event_type": "kb.pinecone_delete",
                "tenant_id": tenant_id,
                "document_id": doc_id,
                "vector_prefix": f"{doc_id}#",
            }
        )
        assert store.search(tenant_id, "bảo hành khung gỗ", approved_document_ids=[doc_id], top_k=5) == []
    finally:
        rclient.delete(stream_name)
        mock_http.close()


def test_agent_endpoint_tool_loop_auth_and_schema_compliance() -> None:
    prod_id = str(uuid4())
    var_id = str(uuid4())
    captured_tool_calls: list[tuple[str, dict, str]] = []

    def gateway_handler(request: httpx.Request) -> httpx.Response:
        body = json.loads(request.content.decode("utf-8"))
        auth_header = request.headers.get("Authorization", "")
        captured_tool_calls.append((request.url.path, body, auth_header))
        assert "tenant_id" not in body
        assert "user_id" not in body
        assert "conversation_id" not in body
        return httpx.Response(
            200,
            json={
                "total_matched": 1,
                "variants": [
                    {
                        "product_id": prod_id,
                        "variant_id": var_id,
                        "sku": "SOFA-OSLO-L-280",
                        "product_name": "Oslo L-Shaped Sofa",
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

    settings = Settings(
        internal_service_secret="agent-test-secret",
        llm_provider="mock",
        vector_store_provider="memory",
    )
    mock_client = httpx.AsyncClient(transport=httpx.MockTransport(gateway_handler))
    runner = AgentRunner(settings=settings, http_client=mock_client)
    app = create_app(settings=settings, vector_store=InMemoryVectorStore(), agent_runner=runner)

    with TestClient(app) as client:
        unauth = client.post(
            "/internal/v1/agent/run",
            json={
                "run_token": "tok_0123456789abcdef",
                "tool_gateway_base_url": "http://go.internal",
                "user_message": "Sofa Oslo giá bao nhiêu?",
            },
        )
        assert unauth.status_code == 401

        resp = client.post(
            "/internal/v1/agent/run",
            headers={"X-Internal-Service-Token": "agent-test-secret"},
            json={
                "run_token": "tok_0123456789abcdef",
                "tool_gateway_base_url": "http://go.internal",
                "conversation_history": [],
                "user_message": "Sofa Oslo giá bao nhiêu?",
            },
        )
        assert resp.status_code == 200
        data = resp.json()
        assert len(captured_tool_calls) == 1
        assert captured_tool_calls[0][0] == "/internal/v1/tools/search_products"
        assert captured_tool_calls[0][2] == "Bearer tok_0123456789abcdef"

        schema_path = Path(settings.contracts_dir) / "tools" / "agent-response-schema.json"
        schema = json.loads(schema_path.read_text(encoding="utf-8"))
        Draft202012Validator(schema, format_checker=FormatChecker()).validate(data["response"])
        assert data["response"]["mentioned_prices"] == [{"variant_id": var_id, "price": 38500000}]
        assert data["response"]["mentioned_stocks"] == [{"variant_id": var_id, "quantity": 7}]

        empty_kb = client.post(
            "/internal/v1/knowledge/search",
            headers={"X-Internal-Service-Token": "agent-test-secret"},
            json={"tenant_id": str(uuid4()), "query": "bảo hành", "approved_document_ids": [], "top_k": 5},
        )
        assert empty_kb.status_code == 200
        assert empty_kb.json() == {"chunks": []}


def test_skill_registry_progressive_disclosure_and_frontmatter() -> None:
    registry = SkillRegistry()
    metas = registry.list_metadata()
    names = {m.name for m in metas}
    assert names == {
        "product_discovery",
        "pricing_inventory",
        "policy_advisor",
        "lead_qualification",
        "human_handoff",
    }

    base_prompt = build_base_system_prompt(registry)
    for meta in metas:
        assert meta.name in base_prompt
        assert meta.description in base_prompt
        loaded = registry.load_skill(meta.name)
        assert loaded["status"] == "loaded"
        assert loaded["allowed_tools"] == list(meta.allowed_tools)
        assert len(loaded["instructions"]) > 100
        assert loaded["instructions"] not in base_prompt

    missing = registry.load_skill("nonexistent_skill")
    assert missing["status"] == "not_found"
    assert sorted(missing["available_skills"]) == sorted(names)


@pytest.mark.asyncio
async def test_load_skill_meta_tool_is_local_and_exempt_from_gateway_budget() -> None:
    prod_id = str(uuid4())
    var_id = str(uuid4())
    gateway_calls: list[str] = []

    def gateway_handler(request: httpx.Request) -> httpx.Response:
        tool_name = request.url.path.rsplit("/", 1)[-1]
        gateway_calls.append(tool_name)
        return httpx.Response(
            200,
            json={
                "total_matched": 1,
                "variants": [
                    {
                        "product_id": prod_id,
                        "variant_id": var_id,
                        "sku": "SOFA-OSLO-L-280",
                        "product_name": "Oslo L-Shaped Sofa",
                        "price_vnd": 38500000,
                        "total_stock": 7,
                    }
                ],
            },
        )

    class _ScriptedLLM:
        def __init__(self) -> None:
            self.step = 0
            self.captured_messages: list[list[dict]] = []

        async def create_completion(self, *, model, messages, tools, temperature):
            self.captured_messages.append(list(messages))
            self.step += 1
            if self.step == 1:
                tool_names = [t["function"]["name"] for t in (tools or [])]
                assert "load_skill" in tool_names
                assert "search_products" in tool_names
                return LLMCompletion(
                    content=None,
                    tool_calls=[
                        LLMToolCall(
                            id="skill_1",
                            name="load_skill",
                            arguments=json.dumps({"skill_name": "product_discovery"}),
                        ),
                        LLMToolCall(
                            id="skill_2",
                            name="load_skill",
                            arguments=json.dumps({"skill_name": "pricing_inventory"}),
                        ),
                    ],
                    model="scripted-llm",
                    input_tokens=50,
                    output_tokens=15,
                )
            if self.step == 2:
                return LLMCompletion(
                    content=None,
                    tool_calls=[
                        LLMToolCall(
                            id=f"gw_{i}",
                            name="search_products",
                            arguments=json.dumps({"query": f"q{i}", "limit": 5}),
                        )
                        for i in range(6)
                    ],
                    model="scripted-llm",
                    input_tokens=80,
                    output_tokens=30,
                )
            assert tools is None
            return LLMCompletion(
                content=json.dumps(
                    {
                        "text": "Mẫu Oslo có giá 38.500.000 VND và còn 7 bộ.",
                        "intent": "price_inquiry",
                        "product_ids": [prod_id],
                        "variant_ids": [var_id],
                        "mentioned_prices": [{"variant_id": var_id, "price": 38500000}],
                        "mentioned_stocks": [{"variant_id": var_id, "quantity": 7}],
                        "citations": [],
                        "handoff": {"required": False},
                    },
                    ensure_ascii=False,
                ),
                tool_calls=[],
                model="scripted-llm",
                input_tokens=90,
                output_tokens=40,
            )

    settings = Settings(llm_provider="mock", vector_store_provider="memory")
    fake_llm = _ScriptedLLM()
    http_client = httpx.AsyncClient(transport=httpx.MockTransport(gateway_handler))
    runner = AgentRunner(settings=settings, http_client=http_client, llm_client=fake_llm)

    res = await runner.run(
        AgentRunRequest(
            run_token="tok_0123456789abcdef",
            tool_gateway_base_url="http://go.internal",
            user_message="Tư vấn giúp mình sofa góc",
            retry_feedback=[
                RetryMismatch(
                    field="mentioned_prices",
                    target=var_id,
                    claimed="39000000",
                    reason="price mismatch with tool output",
                )
            ],
        )
    )
    await http_client.aclose()

    assert "load_skill" not in gateway_calls
    assert len(gateway_calls) == 5
    assert res.response.mentioned_prices[0].price == 38500000

    first_turn_messages = fake_llm.captured_messages[0]
    assert any(
        m.get("role") == "system" and "price mismatch with tool output" in str(m.get("content", ""))
        for m in first_turn_messages
    )

    last_turn_messages = fake_llm.captured_messages[-1]
    tool_contents = [json.loads(m["content"]) for m in last_turn_messages if m.get("role") == "tool"]
    assert any(tc.get("name") == "product_discovery" and tc.get("status") == "loaded" for tc in tool_contents)
    assert any(tc.get("name") == "pricing_inventory" and tc.get("status") == "loaded" for tc in tool_contents)
    assert any(tc.get("error_code") == "TOOL_LIMIT_EXCEEDED" for tc in tool_contents)


def test_zero_keyword_routing_in_production_agent_runtime() -> None:
    agent_dir = Path(__file__).resolve().parents[1] / "app" / "agent"
    production_files = [
        agent_dir / "runner.py",
        agent_dir / "skill_registry.py",
        agent_dir / "prompts.py",
        agent_dir / "schemas.py",
        agent_dir / "llm_client.py",
    ]
    forbidden_routing_phrases = [
        "import re",
        "re.search",
        "re.match",
        "re.compile",
        "bảo hành",
        "bao hanh",
        "vận chuyển",
        "van chuyen",
        "tồn kho",
        "ton kho",
        "gặp nhân viên",
        "gap nhan vien",
        "đặt đóng riêng",
        "dat dong rieng",
        "số điện thoại",
        "so dien thoai",
        "dưới 2m",
        "dưới 3m",
        "dưới 20 triệu",
        "oslo",
        "nordic",
        "kyoto",
        "milan",
        "HALLUCINATE_PRICE_ONCE",
    ]
    for path in production_files:
        text = path.read_text(encoding="utf-8")
        for phrase in forbidden_routing_phrases:
            if path.name == "prompts.py" and phrase in {"bảo hành", "vận chuyển", "tồn kho"}:
                continue
            assert phrase not in text, f"Forbidden routing phrase {phrase!r} found in {path.name}"

    runner_text = (agent_dir / "runner.py").read_text(encoding="utf-8")
    assert "MockLLMProvider" not in runner_text
    assert "_run_mock" not in runner_text

