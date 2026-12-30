from functools import lru_cache
from pathlib import Path

from pydantic import Field
from pydantic_settings import BaseSettings, SettingsConfigDict


def _default_contracts_dir() -> str:
    for parent in Path(__file__).resolve().parents:
        candidate = parent / "contracts"
        if candidate.is_dir():
            return str(candidate)
    return "/app/contracts"


class Settings(BaseSettings):
    model_config = SettingsConfigDict(env_file=(".env.VietSalesAI", ".env"), extra="ignore")

    app_env: str = "development"
    port: int = 8001
    internal_service_secret: str = "change_me_internal_service_secret_32_bytes"

    llm_provider: str = "mock"
    llm_base_url: str = "http://localhost:4000/v1"
    llm_api_key: str = ""
    llm_model: str = "qwen2.5-72b-instruct"

    vector_store_provider: str = "memory"
    pinecone_api_key: str = ""
    pinecone_index_name: str = "vietsales-knowledge"
    pinecone_index_host: str = ""
    pinecone_embedding_model: str = "multilingual-e5-large"
    pinecone_embedding_dim: int = 1024

    valkey_url: str = "redis://localhost:6379/0"
    kb_stream_name: str = "vietsales:kb:events"
    kb_consumer_group: str = "vietsales-kb-workers"
    kb_consumer_name: str = "worker-1"
    valkey_kb_stream_start_id: str = "0"

    s3_endpoint: str = "http://localhost:9000"
    s3_bucket: str = "vietsales-documents"
    s3_access_key: str = "vietsales_minio"
    s3_secret_key: str = "vietsales_minio_dev_pass"
    s3_use_ssl: bool = False

    go_orchestrator_base_url: str = "http://localhost:8080"
    enable_embedded_worker: bool = False
    contracts_dir: str = Field(default_factory=_default_contracts_dir)


@lru_cache
def get_settings() -> Settings:
    return Settings()
