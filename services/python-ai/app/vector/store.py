from abc import ABC, abstractmethod
from dataclasses import dataclass
import hashlib
import math
import re
import unicodedata

from openai import OpenAI
from pinecone import Pinecone

from app.core.config import Settings


@dataclass(frozen=True)
class VectorChunk:
    document_id: str
    chunk_index: int
    title: str
    version: int
    category: str
    content: str
    heading: str = ""

    @property
    def vector_id(self) -> str:
        return f"{self.document_id}#chunk_{self.chunk_index:04d}"


@dataclass(frozen=True)
class VectorSearchHit:
    document_id: str
    title: str
    version: int
    category: str
    chunk_index: int
    content: str
    score: float


class VectorStore(ABC):
    @abstractmethod
    def upsert_chunks(self, tenant_id: str, chunks: list[VectorChunk]) -> int:
        raise NotImplementedError

    @abstractmethod
    def delete_by_prefix(self, tenant_id: str, prefix: str) -> int:
        raise NotImplementedError

    @abstractmethod
    def search(
        self,
        tenant_id: str,
        query: str,
        approved_document_ids: list[str],
        top_k: int = 5,
    ) -> list[VectorSearchHit]:
        raise NotImplementedError


def _normalize_tokens(text: str) -> list[str]:
    decomposed = unicodedata.normalize("NFKD", text.lower())
    stripped = "".join(ch for ch in decomposed if not unicodedata.combining(ch))
    stripped = stripped.replace("đ", "d")
    return re.findall(r"[a-z0-9]+", stripped)


def _hash_embed(text: str, dim: int = 256) -> list[float]:
    vec = [0.0] * dim
    tokens = _normalize_tokens(text)
    if not tokens:
        return vec
    for tok in tokens:
        digest = hashlib.sha256(tok.encode("utf-8")).digest()
        idx = int.from_bytes(digest[:4], "big") % dim
        sign = 1.0 if (digest[4] & 1) == 0 else -1.0
        vec[idx] += sign
    norm = math.sqrt(sum(v * v for v in vec))
    if norm > 0:
        return [v / norm for v in vec]
    return vec


def _cosine_similarity(a: list[float], b: list[float]) -> float:
    if len(a) != len(b):
        return 0.0
    score = sum(x * y for x, y in zip(a, b))
    return max(0.0, min(1.0, (score + 1.0) / 2.0))


class InMemoryVectorStore(VectorStore):
    def __init__(self, dim: int = 256) -> None:
        self._dim = dim
        self._namespaces: dict[str, dict[str, tuple[list[float], VectorChunk]]] = {}

    def upsert_chunks(self, tenant_id: str, chunks: list[VectorChunk]) -> int:
        if not chunks:
            return 0
        ns = self._namespaces.setdefault(tenant_id, {})
        for chunk in chunks:
            embedding = _hash_embed(f"{chunk.title} {chunk.heading} {chunk.content}", self._dim)
            ns[chunk.vector_id] = (embedding, chunk)
        return len(chunks)

    def delete_by_prefix(self, tenant_id: str, prefix: str) -> int:
        ns = self._namespaces.get(tenant_id)
        if not ns:
            return 0
        to_delete = [vid for vid in ns if vid.startswith(prefix)]
        for vid in to_delete:
            del ns[vid]
        return len(to_delete)

    def search(
        self,
        tenant_id: str,
        query: str,
        approved_document_ids: list[str],
        top_k: int = 5,
    ) -> list[VectorSearchHit]:
        if not approved_document_ids:
            return []
        ns = self._namespaces.get(tenant_id)
        if not ns:
            return []
        allowed = set(approved_document_ids)
        q_vec = _hash_embed(query, self._dim)
        q_tokens = set(_normalize_tokens(query))

        scored: list[VectorSearchHit] = []
        for vec, chunk in ns.values():
            if chunk.document_id not in allowed:
                continue
            cos = _cosine_similarity(q_vec, vec)
            chunk_tokens = set(_normalize_tokens(f"{chunk.title} {chunk.heading} {chunk.content}"))
            overlap = (len(q_tokens & chunk_tokens) / len(q_tokens)) if q_tokens else 0.0
            final_score = round(min(1.0, 0.55 * cos + 0.45 * overlap), 4)
            scored.append(
                VectorSearchHit(
                    document_id=chunk.document_id,
                    title=chunk.title,
                    version=chunk.version,
                    category=chunk.category,
                    chunk_index=chunk.chunk_index,
                    content=chunk.content,
                    score=final_score,
                )
            )

        scored.sort(key=lambda h: (-h.score, h.chunk_index))
        return scored[: max(1, min(top_k, 5))]


class PineconeVectorStore(VectorStore):
    def __init__(self, settings: Settings) -> None:
        self._settings = settings
        self._pc = Pinecone(api_key=settings.pinecone_api_key)
        self._index = self._pc.Index(host=settings.pinecone_index_host)
        self._embedding_model = settings.pinecone_embedding_model
        self._openai_client: OpenAI | None = None
        if settings.llm_api_key and settings.llm_base_url:
            self._openai_client = OpenAI(
                api_key=settings.llm_api_key,
                base_url=settings.llm_base_url,
            )

    def _embed_texts(self, texts: list[str], input_type: str) -> list[list[float]]:
        if not texts:
            return []
        try:
            response = self._pc.inference.embed(
                model=self._embedding_model,
                inputs=texts,
                parameters={"input_type": input_type, "truncate": "END"},
            )
            return [list(item["values"]) for item in response]
        except Exception:
            if self._openai_client is not None:
                resp = self._openai_client.embeddings.create(
                    model=self._embedding_model,
                    input=texts,
                )
                return [list(item.embedding) for item in resp.data]
            raise

    def upsert_chunks(self, tenant_id: str, chunks: list[VectorChunk]) -> int:
        if not chunks:
            return 0
        texts = [f"{c.title}\n{c.heading}\n{c.content}".strip() for c in chunks]
        vectors = self._embed_texts(texts, input_type="passage")
        records = []
        for chunk, vec in zip(chunks, vectors):
            records.append(
                {
                    "id": chunk.vector_id,
                    "values": vec,
                    "metadata": {
                        "document_id": chunk.document_id,
                        "chunk_index": chunk.chunk_index,
                        "title": chunk.title,
                        "version": chunk.version,
                        "category": chunk.category,
                        "heading": chunk.heading,
                        "content": chunk.content,
                    },
                }
            )
        batch_size = 96
        for start in range(0, len(records), batch_size):
            self._index.upsert(vectors=records[start : start + batch_size], namespace=tenant_id)
        return len(records)

    def delete_by_prefix(self, tenant_id: str, prefix: str) -> int:
        deleted = 0
        for page in self._index.list(prefix=prefix, namespace=tenant_id):
            ids = list(page)
            if ids:
                self._index.delete(ids=ids, namespace=tenant_id)
                deleted += len(ids)
        return deleted

    def search(
        self,
        tenant_id: str,
        query: str,
        approved_document_ids: list[str],
        top_k: int = 5,
    ) -> list[VectorSearchHit]:
        if not approved_document_ids:
            return []
        query_vectors = self._embed_texts([query], input_type="query")
        if not query_vectors:
            return []
        result = self._index.query(
            namespace=tenant_id,
            vector=query_vectors[0],
            top_k=max(1, min(top_k, 5)),
            include_metadata=True,
            filter={"document_id": {"$in": approved_document_ids}},
        )
        hits: list[VectorSearchHit] = []
        for match in result.get("matches", []):
            meta = match.get("metadata") or {}
            doc_id = str(meta.get("document_id", ""))
            if doc_id not in approved_document_ids:
                continue
            hits.append(
                VectorSearchHit(
                    document_id=doc_id,
                    title=str(meta.get("title", "")),
                    version=int(meta.get("version", 1)),
                    category=str(meta.get("category", "")),
                    chunk_index=int(meta.get("chunk_index", 0)),
                    content=str(meta.get("content", "")),
                    score=float(match.get("score", 0.0)),
                )
            )
        return hits


def create_vector_store(settings: Settings) -> VectorStore:
    if settings.vector_store_provider.strip().lower() == "pinecone" and settings.pinecone_api_key and settings.pinecone_index_host:
        return PineconeVectorStore(settings)
    return InMemoryVectorStore()
