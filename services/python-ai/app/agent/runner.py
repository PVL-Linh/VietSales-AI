import json
from typing import Any

import httpx

from app.agent.llm_client import LLMClient, create_llm_client
from app.agent.prompts import (
    LOAD_SKILL_TOOL_NAME,
    build_base_system_prompt,
    build_load_skill_tool_spec,
    build_openai_tool_specs,
    load_tool_schemas,
)
from app.agent.schemas import AgentResponse, AgentRunRequest, AgentRunResponse
from app.agent.skill_registry import SkillRegistry
from app.core.config import Settings

MAX_TOOL_CALLS_PER_RUN = 5
MAX_SKILL_LOADS_PER_RUN = 5
FORBIDDEN_TOOL_ARGS = {"tenant_id", "user_id", "conversation_id"}


def _assert_clean_tool_args(args: Any) -> None:
    if isinstance(args, dict):
        for k, v in args.items():
            if str(k).strip().lower() in FORBIDDEN_TOOL_ARGS:
                raise ValueError(f"forbidden tool argument: {k}")
            _assert_clean_tool_args(v)
    elif isinstance(args, list):
        for item in args:
            _assert_clean_tool_args(item)


def _extract_json_payload(raw_content: str) -> str:
    text = raw_content.strip()
    if text.startswith("```"):
        lines = text.splitlines()
        if lines and lines[0].startswith("```"):
            lines = lines[1:]
        if lines and lines[-1].strip() == "```":
            lines = lines[:-1]
        text = "\n".join(lines).strip()
    start = text.find("{")
    end = text.rfind("}")
    if start != -1 and end != -1 and end > start:
        return text[start : end + 1]
    return text


class ToolGatewayClient:
    def __init__(self, base_url: str, run_token: str, http_client: httpx.AsyncClient | None = None) -> None:
        self._base_url = base_url.rstrip("/")
        self._run_token = run_token
        self._external_client = http_client

    async def invoke(self, tool_name: str, arguments: dict[str, Any]) -> dict[str, Any]:
        _assert_clean_tool_args(arguments)
        url = f"{self._base_url}/internal/v1/tools/{tool_name}"
        headers = {
            "Authorization": f"Bearer {self._run_token}",
            "Content-Type": "application/json",
        }
        if self._external_client is not None:
            resp = await self._external_client.post(url, json=arguments, headers=headers)
            resp.raise_for_status()
            return dict(resp.json())

        async with httpx.AsyncClient(timeout=2.5) as client:
            resp = await client.post(url, json=arguments, headers=headers)
            resp.raise_for_status()
            return dict(resp.json())


class AgentRunner:
    def __init__(
        self,
        settings: Settings,
        http_client: httpx.AsyncClient | None = None,
        llm_client: LLMClient | None = None,
        skill_registry: SkillRegistry | None = None,
    ) -> None:
        self._settings = settings
        self._tools = load_tool_schemas(settings)
        self._http_client = http_client
        self._skill_registry = skill_registry or SkillRegistry()
        self._llm_client = llm_client or create_llm_client(settings)

    @property
    def skill_registry(self) -> SkillRegistry:
        return self._skill_registry

    async def run(self, req: AgentRunRequest) -> AgentRunResponse:
        gateway = ToolGatewayClient(
            base_url=req.tool_gateway_base_url,
            run_token=req.run_token,
            http_client=self._http_client,
        )
        load_skill_spec = build_load_skill_tool_spec(self._skill_registry)
        gateway_tool_specs = build_openai_tool_specs(self._tools)

        messages: list[dict[str, Any]] = [
            {"role": "system", "content": build_base_system_prompt(self._skill_registry)}
        ]
        for turn in req.conversation_history:
            messages.append({"role": turn.role, "content": turn.content})
        messages.append({"role": "user", "content": req.user_message})
        if req.retry_feedback:
            feedback_json = json.dumps([m.model_dump() for m in req.retry_feedback], ensure_ascii=False)
            messages.append(
                {
                    "role": "system",
                    "content": (
                        "Previous response failed deterministic verification: "
                        f"{feedback_json}. Reconcile against tool outputs from this run and return an exact corrected JSON response in the customer's language."
                    ),
                }
            )

        total_in = 0
        total_out = 0
        gateway_calls_used = 0
        skill_loads_used = 0
        max_iterations = MAX_TOOL_CALLS_PER_RUN + MAX_SKILL_LOADS_PER_RUN + 2

        for _ in range(max_iterations):
            active_tools: list[dict[str, Any]] | None = None
            if gateway_calls_used < MAX_TOOL_CALLS_PER_RUN:
                active_tools = list(gateway_tool_specs)
                if skill_loads_used < MAX_SKILL_LOADS_PER_RUN:
                    active_tools.insert(0, load_skill_spec)

            completion = await self._llm_client.create_completion(
                model=self._settings.llm_model,
                messages=messages,
                tools=active_tools,
                temperature=0.0,
            )
            total_in += completion.input_tokens
            total_out += completion.output_tokens

            if completion.tool_calls:
                messages.append(
                    {
                        "role": "assistant",
                        "content": completion.content or "",
                        "tool_calls": [
                            {
                                "id": tc.id,
                                "type": "function",
                                "function": {"name": tc.name, "arguments": tc.arguments},
                            }
                            for tc in completion.tool_calls
                        ],
                    }
                )
                for tc in completion.tool_calls:
                    try:
                        args = json.loads(tc.arguments or "{}")
                        if not isinstance(args, dict):
                            args = {}
                    except json.JSONDecodeError:
                        args = {}

                    if tc.name == LOAD_SKILL_TOOL_NAME:
                        if skill_loads_used >= MAX_SKILL_LOADS_PER_RUN:
                            local_res: dict[str, Any] = {
                                "status": "limit_reached",
                                "error": "maximum local skill loads reached for this run",
                            }
                        else:
                            skill_loads_used += 1
                            local_res = self._skill_registry.load_skill(str(args.get("skill_name", "")))
                        messages.append(
                            {
                                "role": "tool",
                                "tool_call_id": tc.id,
                                "content": json.dumps(local_res, ensure_ascii=False),
                            }
                        )
                        continue

                    if gateway_calls_used >= MAX_TOOL_CALLS_PER_RUN:
                        rejected = {
                            "status": "rejected",
                            "error_code": "TOOL_LIMIT_EXCEEDED",
                            "message": "maximum 5 tool gateway calls per run exceeded",
                        }
                        messages.append(
                            {
                                "role": "tool",
                                "tool_call_id": tc.id,
                                "content": json.dumps(rejected, ensure_ascii=False),
                            }
                        )
                        continue

                    gateway_calls_used += 1
                    result = await gateway.invoke(tc.name, args)
                    messages.append(
                        {
                            "role": "tool",
                            "tool_call_id": tc.id,
                            "content": json.dumps(result, ensure_ascii=False),
                        }
                    )
                continue

            raw_json = _extract_json_payload(completion.content or "{}")
            parsed = AgentResponse.model_validate_json(raw_json)
            return AgentRunResponse(
                response=parsed,
                model=completion.model or self._settings.llm_model,
                input_tokens=total_in,
                output_tokens=total_out,
            )

        raise RuntimeError("agent exceeded maximum reasoning iterations")
