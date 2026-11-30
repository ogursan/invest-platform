#!/usr/bin/env python3
"""Validate this repository's framework with Python 3.11+ and no dependencies.

This is a project contract check, not the complete Codex or YAML schema.
Skill frontmatter supports flat, single-line string scalars only. Markdown link
checks cover inline links without titles; fragments and remote URLs are skipped.
Model availability, supported effort levels, and workflow approvals need runtime
or independent human/agent review; this script does not prove those properties.
"""

import argparse
import json
from pathlib import Path
import re
import sys
import tomllib
from urllib.parse import unquote, urlsplit


ROLES = {"backend", "frontend", "qa", "reviewer"}
SKILLS = {"agentic-delivery", "agentic-qa", "agentic-review"}


def validate(root: Path) -> list[str]:
    errors: list[str] = []

    def fail(path: Path, message: str) -> None:
        errors.append(f"{path.relative_to(root)}: {message}")

    def read(path: Path) -> str | None:
        try:
            return path.read_text(encoding="utf-8")
        except (OSError, UnicodeError) as exc:
            fail(path, str(exc))
            return None

    def toml(path: Path) -> dict:
        content = read(path)
        if content is None:
            return {}
        try:
            return tomllib.loads(content)
        except tomllib.TOMLDecodeError as exc:
            fail(path, f"invalid TOML: {exc}")
            return {}

    def string(data: dict, key: str, path: Path) -> None:
        if not isinstance(data.get(key), str) or not data[key].strip():
            fail(path, f"{key} must be a non-empty string")

    def model_settings(data: dict, path: Path) -> None:
        # The model and its supported efforts vary by client/provider. Do not pin
        # names or the bootstrap defaults here: configuration must stay editable.
        string(data, "model_reasoning_effort", path)
        if "model" in data:
            string(data, "model", path)

    config_path = root / ".codex/config.toml"
    config = toml(config_path)
    model_settings(config, config_path)
    agents = config.get("agents")
    if not isinstance(agents, dict):
        fail(config_path, "[agents] table is required")
    else:
        if agents.get("enabled", True) is not True:
            fail(config_path, "agents.enabled must be true when specified")
        limits = [key for key in ("max_concurrent_threads_per_session", "max_threads")
                  if key in agents]
        if not limits:
            fail(config_path, "explicit subagent concurrency limit is required")
        for key in limits:
            value = agents[key]
            if type(value) is not int or not 1 <= value <= 3:
                fail(config_path, f"agents.{key} must be an integer between 1 and 3")
        if len(limits) == 2 and agents[limits[0]] != agents[limits[1]]:
            fail(config_path, "canonical and legacy concurrency limits conflict")
        for key in ("default_subagent_model", "default_subagent_reasoning_effort"):
            if key in agents:
                string(agents, key, config_path)

    names: dict[str, Path] = {}
    for path in sorted((root / ".codex/agents").glob("*.toml")):
        data = toml(path)
        for key in ("name", "description", "developer_instructions"):
            string(data, key, path)
        model_settings(data, path)
        name = data.get("name")
        if isinstance(name, str):
            if name in names:
                fail(path, f"duplicate agent name {name!r} (also {names[name].name})")
            names[name] = path
        for key in ("sandbox_mode", "approval_policy", "model_provider", "mcp_servers"):
            if key in data:
                fail(path, f"{key} cannot override inherited settings; configure the parent")
    for name in sorted(ROLES - names.keys()):
        fail(root / ".codex/agents", f"missing agent named {name!r}")

    documents = sorted({root / "AGENTS.md", *(root / "docs/agentic").glob("*.md"),
                        *(root / "docs/agentic" / name for name in
                          ("AGENTS.md", "README.md", "WORKFLOW.md", "PROTOCOL.md"))})
    skill_names: set[str] = set()
    for name in sorted(SKILLS):
        path = root / ".agents/skills" / name / "SKILL.md"
        content = read(path)
        if content is None:
            continue
        documents.append(path)
        lines = content.splitlines()
        if not lines or lines[0] != "---" or "---" not in lines[1:]:
            fail(path, "frontmatter must begin and end with ---")
            continue
        end = lines.index("---", 1)
        data: dict[str, str] = {}
        for line in lines[1:end]:
            if not line.strip() or line.lstrip().startswith("#"):
                continue
            match = re.fullmatch(r"([a-zA-Z][a-zA-Z0-9_-]*):[ \t]*(.+)", line)
            if not match:
                fail(path, "frontmatter supports only flat single-line string fields")
                continue
            key, value = match.groups()
            value = value.strip()
            if key in data:
                fail(path, f"duplicate frontmatter field {key!r}")
            try:
                if value.startswith('"'):
                    value = json.loads(value)  # JSON-quoted strings are a YAML subset.
                elif value.startswith("'"):
                    if not re.fullmatch(r"'(?:[^']|'')*'", value):
                        raise ValueError("invalid single-quoted scalar")
                    value = value[1:-1].replace("''", "'")
                elif (value[0] in "|>[]{},&*!%@`#" or ": " in value or " #" in value
                      or re.match(r"-(?:[ \t]|$)", value)
                      or value.lower() in {"null", "true", "false", "~"}
                      or re.fullmatch(r"[-+]?\d[\d.eE+-]*", value)):
                    raise ValueError("quote this scalar; complex YAML is not supported")
                if not isinstance(value, str) or not value.strip():
                    raise ValueError("expected a non-empty string")
                data[key] = value
            except (ValueError, IndexError) as exc:
                fail(path, f"frontmatter {key}: {exc}")
        for key in ("name", "description"):
            string(data, key, path)
        skill_name = data.get("name")
        if skill_name:
            if skill_name in skill_names:
                fail(path, f"duplicate skill name {skill_name!r}")
            skill_names.add(skill_name)
            if skill_name != name:
                fail(path, f"skill name must match its directory {name!r}")
        if not "\n".join(lines[end + 1:]).strip():
            fail(path, "skill instructions are empty")

    for path in documents:
        content = read(path)
        if content is None:
            continue
        # Deliberately a small Markdown subset; not a Markdown parser.
        for target in re.findall(r"\[[^\]\n]*\]\(([^\s()]+)\)", content):
            target = target.removeprefix("<").removesuffix(">")
            parsed = urlsplit(target)
            if parsed.scheme or parsed.netloc or not parsed.path:
                continue
            local = unquote(parsed.path)
            destination = root / local.lstrip("/") if local.startswith("/") else path.parent / local
            if not destination.exists():
                fail(path, f"broken local link: {target}")
    return errors


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--root", type=Path, default=Path(__file__).resolve().parents[1],
                        help="repository root (defaults to this script's parent repository)")
    root = parser.parse_args().root.resolve()
    errors = validate(root)
    for error in errors:
        print(f"ERROR: {error}", file=sys.stderr)
    if errors:
        print(f"FAILED: {len(errors)} problem(s)", file=sys.stderr)
        return 1
    print("OK: framework TOML, four required roles, skill frontmatter, and local links")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
