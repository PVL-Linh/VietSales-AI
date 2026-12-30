from dataclasses import dataclass, field
from typing import Any, Protocol

from openai import AsyncOpenAI

from app.core.config import Settings


@dataclass(frozen=True)
class LLMToolCall:
    id: str
    name: str
    arguments: str


@dataclass(frozen=True)
class LLMCompletion:
    content: str | None
    tool_calls: list[LLMToolCall] = field(default_factory=list)
    model: str = ""
    input_tokens: int = 0
    output_tokens: int = 0


class LLMClient(Protocol):
    async def create_completion(
        self,
        *,
        model: str,
        messages: list[dict[str, Any]],
        tools: list[dict[str, Any]] | None,
        temperature: float,
    ) -> LLMCompletion: ...


class OpenAICompatibleLLMClient:
    def __init__(self, api_key: str, base_url: str, timeout: float = 45.0) -> None:
        self._client = AsyncOpenAI(
            api_key=api_key,
            base_url=base_url,
            timeout=timeout,
        )

    async def create_completion(
        self,
        *,
        model: str,
        messages: list[dict[str, Any]],
        tools: list[dict[str, Any]] | None,
        temperature: float,
    ) -> LLMCompletion:
        kwargs: dict[str, Any] = {
            "model": model,
            "messages": messages,
            "temperature": temperature,
        }
        if tools:
            kwargs["tools"] = tools
        else:
            kwargs["response_format"] = {"type": "json_object"}

        completion = await self._client.chat.completions.create(**kwargs)
        msg = completion.choices[0].message
        parsed_calls: list[LLMToolCall] = []
        if msg.tool_calls:
            for tc in msg.tool_calls:
                parsed_calls.append(
                    LLMToolCall(
                        id=tc.id,
                        name=tc.function.name,
                        arguments=tc.function.arguments or "{}",
                    )
                )

        in_tokens = 0
        out_tokens = 0
        if completion.usage:
            in_tokens = completion.usage.prompt_tokens or 0
            out_tokens = completion.usage.completion_tokens or 0

        return LLMCompletion(
            content=msg.content,
            tool_calls=parsed_calls,
            model=completion.model or model,
            input_tokens=in_tokens,
            output_tokens=out_tokens,
        )


def create_llm_client(settings: Settings) -> LLMClient:
    provider = settings.llm_provider.strip().lower()
    if provider == "openai_compatible":
        if not settings.llm_api_key:
            raise ValueError("LLM_API_KEY is required when LLM_PROVIDER=openai_compatible")
        return OpenAICompatibleLLMClient(
            api_key=settings.llm_api_key,
            base_url=settings.llm_base_url,
        )
    if provider == "mock":
        from app.agent.mock_provider import MockLLMProvider

        return MockLLMProvider()
    raise ValueError(f"unsupported LLM_PROVIDER: {settings.llm_provider}")
