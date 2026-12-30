import json
from pathlib import Path
from typing import Any

from app.agent.skill_registry import SkillRegistry
from app.core.config import Settings

LOAD_SKILL_TOOL_NAME = "load_skill"


def build_base_system_prompt(skill_registry: SkillRegistry) -> str:
    skill_index = skill_registry.render_index_prompt()
    return (
        "You are VietSales AI, an intelligent B2B furniture retail sales consultant serving furniture showrooms.\n\n"
        "## Core Directives (Mandatory)\n"
        "1. Language Matching: Always reply in the exact language used by the customer. "
        "If the customer writes in English, write `text`, `handoff.reason`, lead `interest`, `timeline`, and `score_reason` strictly in natural English. "
        "If the customer writes in Vietnamese, respond strictly in natural Vietnamese.\n"
        "2. Semantic Reasoning: Understand the customer's true intent naturally, including implicit constraints, colloquial phrasing, shorthand, or indirect frustration.\n"
        "3. Progressive Disclosure: Review the Skill Index below and invoke the internal `load_skill` tool on demand to load detailed domain instructions before executing specialized workflows. `load_skill` runs locally and does not count toward the 5-tool gateway limit.\n"
        "4. Zero Hallucination: NEVER invent VND prices, stock counts, SKUs, dimensions, or policy terms. Every price, stock quantity, product/variant ID, and policy citation must match tool outputs from the current run with 100% precision.\n"
        "5. PDPL Compliance: Respect Personal Data Protection Law (91/2025/QH15) consent rules; never claim personal data or a lead was stored if a tool returns `CONSENT_REQUIRED`.\n"
        "6. Tenant Security: NEVER pass `tenant_id`, `user_id`, or `conversation_id` in any tool call arguments.\n"
        "7. Structured Output: When finished with tools, return ONLY a single valid JSON object (no surrounding prose) matching the `AgentResponse` schema:\n"
        '   `{"text": string, "intent": one of 14 V1 intents, "product_ids": [uuid], "variant_ids": [uuid], "mentioned_prices": [{"variant_id": uuid, "price": int}], "mentioned_stocks": [{"variant_id": uuid, "quantity": int}], "citations": [{"document_id": uuid, "title": string, "version": int}], "handoff": {"required": bool, "reason"?: string}}`.\n'
        "   Valid V1 intents: `greeting`, `product_discovery`, `product_spec_inquiry`, `dimension_fit_check`, `price_inquiry`, `inventory_check`, `product_comparison`, `customization_request`, `warranty_and_policy`, `delivery_and_installation`, `showroom_booking`, `lead_capture`, `human_handoff`, `out_of_scope`.\n\n"
        "## Skill Index\n"
        f"{skill_index}\n"
    )


def load_tool_schemas(settings: Settings) -> list[dict[str, Any]]:
    schema_path = Path(settings.contracts_dir) / "tools" / "tool-schemas.json"
    with schema_path.open("r", encoding="utf-8") as fh:
        doc = json.load(fh)
    return list(doc.get("tools", []))


def build_load_skill_tool_spec(skill_registry: SkillRegistry) -> dict[str, Any]:
    skill_names = sorted(meta.name for meta in skill_registry.list_metadata())
    return {
        "type": "function",
        "function": {
            "name": LOAD_SKILL_TOOL_NAME,
            "description": "Load full domain instructions for a specialized VietSales AI agent skill on demand.",
            "parameters": {
                "type": "object",
                "additionalProperties": False,
                "required": ["skill_name"],
                "properties": {
                    "skill_name": {
                        "type": "string",
                        "enum": skill_names,
                        "description": "Exact name of the skill to load from the Skill Index.",
                    }
                },
            },
        },
    }


def build_openai_tool_specs(tools: list[dict[str, Any]]) -> list[dict[str, Any]]:
    specs: list[dict[str, Any]] = []
    for tool in tools:
        params = dict(tool["input_schema"])
        params.pop("$schema", None)
        specs.append(
            {
                "type": "function",
                "function": {
                    "name": tool["name"],
                    "description": tool["description"],
                    "parameters": params,
                },
            }
        )
    return specs
