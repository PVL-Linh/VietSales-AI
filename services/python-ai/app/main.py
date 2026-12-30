import asyncio
from contextlib import asynccontextmanager

from fastapi import Depends, FastAPI

from app.agent.runner import AgentRunner
from app.agent.schemas import AgentRunRequest, AgentRunResponse
from app.core.auth import verify_internal_service_token
from app.core.config import Settings, get_settings
from app.knowledge.search import router as knowledge_router
from app.vector.store import VectorStore, create_vector_store
from app.worker.ingestion_worker import IngestionWorker, run_worker_background


def create_app(
    settings: Settings | None = None,
    vector_store: VectorStore | None = None,
    agent_runner: AgentRunner | None = None,
) -> FastAPI:
    cfg = settings or get_settings()
    store = vector_store or create_vector_store(cfg)
    runner = agent_runner or AgentRunner(cfg)

    @asynccontextmanager
    async def lifespan(application: FastAPI):
        stop_event = asyncio.Event()
        worker_task: asyncio.Task[None] | None = None
        if cfg.enable_embedded_worker:
            worker = IngestionWorker(settings=cfg, vector_store=store)
            worker_task = asyncio.create_task(run_worker_background(worker, stop_event))
        try:
            yield
        finally:
            if worker_task is not None:
                stop_event.set()
                await worker_task

    app = FastAPI(title="VietSales AI Python Runtime", version="1.0.0", lifespan=lifespan)
    app.state.settings = cfg
    app.state.vector_store = store
    app.state.agent_runner = runner
    app.include_router(knowledge_router)

    @app.get("/health")
    def health() -> dict[str, str]:
        return {"status": "ok"}

    @app.post(
        "/internal/v1/agent/run",
        response_model=AgentRunResponse,
        response_model_exclude_none=True,
        dependencies=[Depends(verify_internal_service_token)],
    )
    async def run_agent(payload: AgentRunRequest) -> AgentRunResponse:
        return await app.state.agent_runner.run(payload)

    return app


app = create_app()
