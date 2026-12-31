FROM python:3.12-slim

ENV PYTHONDONTWRITEBYTECODE=1 \
    PYTHONUNBUFFERED=1 \
    CONTRACTS_DIR=/app/contracts \
    ENABLE_EMBEDDED_WORKER=true

RUN groupadd --system vietsales \
    && useradd --system --gid vietsales --create-home vietsales

WORKDIR /app

COPY services/python-ai/pyproject.toml /app/pyproject.toml
COPY services/python-ai/app /app/app
COPY contracts /app/contracts

RUN pip install --no-cache-dir --no-warn-script-location . \
    && chown -R vietsales:vietsales /app

USER vietsales

EXPOSE 8001
CMD ["sh", "-c", "uvicorn app.main:app --host 0.0.0.0 --port ${PORT:-${PYTHON_AI_PORT:-8001}}"]
