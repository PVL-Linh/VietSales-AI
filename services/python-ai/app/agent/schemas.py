from typing import Literal
from uuid import UUID

from pydantic import BaseModel, ConfigDict, Field, model_validator

V1Intent = Literal[
    "greeting",
    "product_discovery",
    "product_spec_inquiry",
    "dimension_fit_check",
    "price_inquiry",
    "inventory_check",
    "product_comparison",
    "customization_request",
    "warranty_and_policy",
    "delivery_and_installation",
    "showroom_booking",
    "lead_capture",
    "human_handoff",
    "out_of_scope",
]


class MentionedPrice(BaseModel):
    model_config = ConfigDict(extra="forbid")

    variant_id: UUID
    price: int = Field(ge=0)


class MentionedStock(BaseModel):
    model_config = ConfigDict(extra="forbid")

    variant_id: UUID
    quantity: int = Field(ge=0)


class Citation(BaseModel):
    model_config = ConfigDict(extra="forbid")

    document_id: UUID
    title: str = Field(min_length=1)
    version: int = Field(ge=1)


class HandoffDecision(BaseModel):
    model_config = ConfigDict(extra="forbid")

    required: bool
    reason: str | None = Field(default=None, min_length=1, max_length=200)

    @model_validator(mode="after")
    def require_reason_when_handoff(self) -> "HandoffDecision":
        if self.required and not (self.reason and self.reason.strip()):
            raise ValueError("reason is required when handoff.required is true")
        return self


class AgentResponse(BaseModel):
    model_config = ConfigDict(extra="forbid")

    text: str = Field(min_length=1, max_length=4000)
    intent: V1Intent
    product_ids: list[UUID] = Field(default_factory=list)
    variant_ids: list[UUID] = Field(default_factory=list)
    mentioned_prices: list[MentionedPrice] = Field(default_factory=list)
    mentioned_stocks: list[MentionedStock] = Field(default_factory=list)
    citations: list[Citation] = Field(default_factory=list)
    handoff: HandoffDecision = Field(default_factory=lambda: HandoffDecision(required=False))


class ConversationTurn(BaseModel):
    model_config = ConfigDict(extra="ignore")

    role: Literal["user", "assistant"]
    content: str


class RetryMismatch(BaseModel):
    model_config = ConfigDict(extra="ignore")

    field: str
    target: str | None = None
    claimed: str | None = None
    reason: str


class AgentRunRequest(BaseModel):
    model_config = ConfigDict(extra="ignore")

    run_token: str = Field(min_length=10)
    tool_gateway_base_url: str = Field(min_length=1)
    conversation_history: list[ConversationTurn] = Field(default_factory=list)
    user_message: str = Field(min_length=1, max_length=4000)
    retry_feedback: list[RetryMismatch] = Field(default_factory=list)


class AgentRunResponse(BaseModel):
    model_config = ConfigDict(extra="forbid")

    response: AgentResponse
    model: str
    input_tokens: int = Field(ge=0)
    output_tokens: int = Field(ge=0)
