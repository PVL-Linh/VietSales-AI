from dataclasses import dataclass
from pathlib import Path
from typing import Any

import yaml


@dataclass(frozen=True)
class SkillMetadata:
    name: str
    description: str
    allowed_tools: tuple[str, ...]
    path: Path


class SkillRegistry:
    def __init__(self, skills_dir: Path | None = None) -> None:
        self._skills_dir = skills_dir or (Path(__file__).resolve().parent / "skills")
        self._metadata: dict[str, SkillMetadata] = {}
        self._bodies: dict[str, str] = {}
        self._discover()

    def _discover(self) -> None:
        if not self._skills_dir.is_dir():
            return
        for md_path in sorted(self._skills_dir.glob("*.md")):
            raw = md_path.read_text(encoding="utf-8")
            meta, body = _parse_skill_document(raw, md_path)
            self._metadata[meta.name] = meta
            self._bodies[meta.name] = body

    def list_metadata(self) -> list[SkillMetadata]:
        return list(self._metadata.values())

    def has_skill(self, skill_name: str) -> bool:
        return skill_name in self._metadata

    def load_skill(self, skill_name: str) -> dict[str, Any]:
        meta = self._metadata.get(skill_name)
        if meta is None:
            return {
                "status": "not_found",
                "error": f"unknown skill '{skill_name}'",
                "available_skills": sorted(self._metadata.keys()),
            }
        return {
            "status": "loaded",
            "name": meta.name,
            "description": meta.description,
            "allowed_tools": list(meta.allowed_tools),
            "instructions": self._bodies[skill_name],
        }

    def render_index_prompt(self) -> str:
        lines: list[str] = []
        for meta in self.list_metadata():
            tools_csv = ", ".join(meta.allowed_tools)
            lines.append(f"- `{meta.name}`: {meta.description} (tools: {tools_csv})")
        return "\n".join(lines)


def _parse_skill_document(raw: str, path: Path) -> tuple[SkillMetadata, str]:
    stripped = raw.lstrip()
    if not stripped.startswith("---"):
        raise ValueError(f"skill file {path.name} missing YAML frontmatter")
    parts = stripped.split("---", 2)
    if len(parts) < 3:
        raise ValueError(f"skill file {path.name} has malformed YAML frontmatter")
    frontmatter = yaml.safe_load(parts[1]) or {}
    if not isinstance(frontmatter, dict):
        raise ValueError(f"skill file {path.name} frontmatter must be a mapping")
    name = str(frontmatter.get("name", "")).strip()
    description = str(frontmatter.get("description", "")).strip()
    allowed_raw = frontmatter.get("allowed_tools") or []
    if not name or not description:
        raise ValueError(f"skill file {path.name} requires non-empty name and description")
    if not isinstance(allowed_raw, list):
        raise ValueError(f"skill file {path.name} allowed_tools must be a list")
    allowed_tools = tuple(str(item).strip() for item in allowed_raw if str(item).strip())
    body = parts[2].strip()
    return SkillMetadata(name=name, description=description, allowed_tools=allowed_tools, path=path), body
