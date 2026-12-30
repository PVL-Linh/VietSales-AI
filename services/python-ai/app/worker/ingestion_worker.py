import asyncio
import io
import json
import logging
import time
from typing import Any

import httpx
from minio import Minio
import redis
from redis.exceptions import ResponseError

from app.core.config import Settings, get_settings
from app.vector.store import VectorChunk, VectorStore, create_vector_store
from app.worker.extractor import extract_and_chunk

logger = logging.getLogger("vietsales.ingestion_worker")


def build_minio_client(settings: Settings) -> Minio:
    endpoint = settings.s3_endpoint.strip().removeprefix("https://").removeprefix("http://").rstrip("/")
    return Minio(
        endpoint,
        access_key=settings.s3_access_key,
        secret_key=settings.s3_secret_key,
        secure=settings.s3_use_ssl,
    )


class IngestionWorker:
    def __init__(
        self,
        settings: Settings,
        vector_store: VectorStore,
        minio_client: Minio | None = None,
        redis_client: redis.Redis | None = None,
        http_client: httpx.Client | None = None,
    ) -> None:
        self._settings = settings
        self._vector_store = vector_store
        self._minio = minio_client or build_minio_client(settings)
        self._redis = redis_client or redis.from_url(settings.valkey_url, decode_responses=True)
        self._http = http_client

    def ensure_consumer_group(self) -> None:
        try:
            self._redis.xgroup_create(
                name=self._settings.kb_stream_name,
                groupname=self._settings.kb_consumer_group,
                id=self._settings.valkey_kb_stream_start_id,
                mkstream=True,
            )
        except ResponseError as exc:
            if "BUSYGROUP" not in str(exc):
                raise

    def process_event(self, event: dict[str, Any]) -> None:
        event_type = str(event.get("event_type", ""))
        tenant_id = str(event.get("tenant_id", ""))
        doc_id = str(event.get("document_id", ""))
        version = int(event.get("version", 1))
        if not tenant_id or not doc_id:
            return

        if event_type == "kb.ingest":
            self._handle_ingest(tenant_id, doc_id, version, event)
        elif event_type == "kb.pinecone_upsert":
            self._handle_upsert(tenant_id, doc_id, version, event)
        elif event_type == "kb.pinecone_delete":
            prefix = str(event.get("vector_prefix") or f"{doc_id}#")
            self._vector_store.delete_by_prefix(tenant_id, prefix)

    def _handle_ingest(self, tenant_id: str, doc_id: str, version: int, event: dict[str, Any]) -> None:
        file_key = str(event.get("file_key", ""))
        title = str(event.get("title") or doc_id)
        category = str(event.get("category") or "")
        preview_key = f"{tenant_id}/{doc_id}/v{version}/preview.json"

        try:
            raw_bytes = self._download_object(file_key)
            chunks = extract_and_chunk(file_key, raw_bytes)
            if not chunks:
                raise ValueError("no extractable text found in document")

            preview_payload = [
                {
                    "chunk_index": c.chunk_index,
                    "heading": c.heading,
                    "content": c.content,
                    "title": title,
                    "category": category,
                    "version": version,
                }
                for c in chunks
            ]
            encoded = json.dumps(preview_payload, ensure_ascii=False).encode("utf-8")
            self._upload_object(preview_key, encoded, "application/json")
            self._report_status(
                doc_id=doc_id,
                payload={
                    "tenant_id": tenant_id,
                    "status": "pending_review",
                    "chunk_count": len(chunks),
                    "preview_key": preview_key,
                },
            )
        except Exception as exc:
            logger.exception("kb_ingest_failed doc_id=%s", doc_id)
            try:
                self._report_status(
                    doc_id=doc_id,
                    payload={
                        "tenant_id": tenant_id,
                        "status": "failed",
                        "chunk_count": 0,
                        "error_message": str(exc)[:500],
                    },
                )
            except Exception:
                logger.exception("kb_report_failed_status_error doc_id=%s", doc_id)

    def _handle_upsert(self, tenant_id: str, doc_id: str, version: int, event: dict[str, Any]) -> None:
        preview_key = f"{tenant_id}/{doc_id}/v{version}/preview.json"
        raw_preview = self._download_object(preview_key)
        rows = json.loads(raw_preview.decode("utf-8"))
        fallback_title = str(event.get("title") or doc_id)
        fallback_category = str(event.get("category") or "")

        chunks = [
            VectorChunk(
                document_id=doc_id,
                chunk_index=int(item["chunk_index"]),
                title=str(item.get("title") or fallback_title),
                version=int(item.get("version") or version),
                category=str(item.get("category") or fallback_category),
                heading=str(item.get("heading") or ""),
                content=str(item["content"]),
            )
            for item in rows
        ]
        self._vector_store.upsert_chunks(tenant_id, chunks)

    def _download_object(self, key: str) -> bytes:
        resp = self._minio.get_object(self._settings.s3_bucket, key)
        try:
            return resp.read()
        finally:
            resp.close()
            resp.release_conn()

    def _upload_object(self, key: str, data: bytes, content_type: str) -> None:
        self._minio.put_object(
            self._settings.s3_bucket,
            key,
            io.BytesIO(data),
            length=len(data),
            content_type=content_type,
        )

    def _report_status(self, doc_id: str, payload: dict[str, Any]) -> None:
        url = f"{self._settings.go_orchestrator_base_url.rstrip('/')}/internal/v1/knowledge/documents/{doc_id}/ingestion-status"
        headers = {
            "X-Internal-Service-Token": self._settings.internal_service_secret,
            "Content-Type": "application/json",
        }
        backoffs = (0.2, 0.5)
        for attempt in range(3):
            try:
                if self._http is not None:
                    resp = self._http.patch(url, json=payload, headers=headers)
                    resp.raise_for_status()
                    return
                with httpx.Client(timeout=10.0) as client:
                    resp = client.patch(url, json=payload, headers=headers)
                    resp.raise_for_status()
                    return
            except httpx.HTTPError:
                if attempt >= 2:
                    raise
                time.sleep(backoffs[attempt])

    def poll_once(self, block_ms: int = 1000, count: int = 10) -> int:
        entries = self._redis.xreadgroup(
            groupname=self._settings.kb_consumer_group,
            consumername=self._settings.kb_consumer_name,
            streams={self._settings.kb_stream_name: ">"},
            count=count,
            block=block_ms,
        )
        processed = 0
        for _, messages in entries:
            for msg_id, fields in messages:
                raw_payload = fields.get("payload")
                event = json.loads(raw_payload) if raw_payload else dict(fields)
                try:
                    self.process_event(event)
                except Exception:
                    logger.exception("kb_event_processing_error msg_id=%s", msg_id)
                finally:
                    self._redis.xack(
                        self._settings.kb_stream_name,
                        self._settings.kb_consumer_group,
                        msg_id,
                    )
                    processed += 1
        return processed

    def run_forever(self) -> None:
        self.ensure_consumer_group()
        while True:
            try:
                self.poll_once(block_ms=2000, count=10)
            except Exception:
                logger.exception("kb_worker_poll_error")


async def run_worker_background(worker: IngestionWorker, stop_event: asyncio.Event) -> None:
    await asyncio.to_thread(worker.ensure_consumer_group)
    while not stop_event.is_set():
        try:
            await asyncio.to_thread(worker.poll_once, 500, 10)
        except Exception:
            logger.exception("kb_worker_background_poll_error")
            await asyncio.sleep(0.5)


if __name__ == "__main__":
    cfg = get_settings()
    store = create_vector_store(cfg)
    IngestionWorker(settings=cfg, vector_store=store).run_forever()
