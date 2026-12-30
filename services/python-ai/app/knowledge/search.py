from fastapi import APIRouter, Depends, Request
from pydantic import BaseModel, ConfigDict, Field

from app.core.auth import verify_internal_service_token
from app.vector.store import VectorStore

router = APIRouter(prefix="/internal/v1/knowledge", dependencies=[Depends(verify_internal_service_token)])


class KnowledgeSearchRequest(BaseModel):
    model_config = ConfigDict(extra="ignore")

    tenant_id: str = Field(min_length=1)
    query: str = Field(min_length=1, max_length=500)
    approved_document_ids: list[str] = Field(default_factory=list)
    top_k: int = Field(default=5, ge=1, le=5)


class KnowledgeSearchChunk(BaseModel):
    model_config = ConfigDict(extra="forbid")

    document_id: str
    title: str
    version: int
    chunk_index: int
    content: str
    score: float


class KnowledgeSearchResponse(BaseModel):
    model_config = ConfigDict(extra="forbid")

    chunks: list[KnowledgeSearchChunk]


@router.post("/search", response_model=KnowledgeSearchResponse)
def search_knowledge(payload: KnowledgeSearchRequest, request: Request) -> KnowledgeSearchResponse:
    if not payload.approved_document_ids:
        return KnowledgeSearchResponse(chunks=[])

    store: VectorStore = request.app.state.vector_store
    hits = store.search(
        tenant_id=payload.tenant_id,
        query=payload.query,
        approved_document_ids=payload.approved_document_ids,
        top_k=payload.top_k,
    )
    return KnowledgeSearchResponse(
        chunks=[
            KnowledgeSearchChunk(
                document_id=h.document_id,
                title=h.title,
                version=h.version,
                chunk_index=h.chunk_index,
                content=h.content,
                score=h.score,
            )
            for h in hits
        ]
    )
