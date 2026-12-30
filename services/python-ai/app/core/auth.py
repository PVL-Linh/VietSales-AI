import hmac

from fastapi import Header, HTTPException, Request, status

from app.core.config import get_settings


def verify_internal_service_token(
    request: Request,
    x_internal_service_token: str | None = Header(default=None, alias="X-Internal-Service-Token"),
) -> None:
    cfg = getattr(request.app.state, "settings", None) or get_settings()
    expected = cfg.internal_service_secret.strip()
    provided = (x_internal_service_token or "").strip()
    if not expected or not provided or not hmac.compare_digest(provided, expected):
        raise HTTPException(
            status_code=status.HTTP_401_UNAUTHORIZED,
            detail={
                "code": "UNAUTHORIZED",
                "message": "Invalid or missing X-Internal-Service-Token",
            },
        )
