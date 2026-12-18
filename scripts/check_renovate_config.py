# Copyright 2026 Simon Ostendorf
# SPDX-License-Identifier: Apache-2.0
"""Checks that renovate.json is usable, without Renovate itself.

The check reads the file as JSON and verifies what a typo most often breaks: the top level is an
object, `extends` is a list of non-empty strings, and every pattern in a `managerFilePatterns` list
that is written as a regular expression (`/.../`) compiles. It does not
know the schema of Renovate. Renovate itself would, but its npm package fails the supply chain
trust policy of mise today, so the schema check is not part of this repository.

Exits 0 when the file is fine, 1 when it is not, 2 for wrong usage.
"""

from __future__ import annotations

import json
import re
import sys
from collections.abc import Sequence
from pathlib import Path
from typing import Any


def regex_patterns(value: Any) -> list[str]:
    """Finds every string below a key that holds file patterns and is written as /regex/."""
    found: list[str] = []
    if isinstance(value, dict):
        for key, item in value.items():
            if key in ("managerFilePatterns", "fileMatch") and isinstance(item, list):
                found += [text for text in item if isinstance(text, str)]
            else:
                found += regex_patterns(item)
    elif isinstance(value, list):
        for item in value:
            found += regex_patterns(item)
    return found


def problems(text: str) -> list[str]:
    try:
        data = json.loads(text)
    except json.JSONDecodeError as error:
        return [f"renovate.json:{error.lineno}: not valid JSON: {error.msg}"]
    if not isinstance(data, dict):
        return ["renovate.json: the top level must be an object"]
    found: list[str] = []
    extends = data.get("extends", [])
    if not isinstance(extends, list) or not all(
        isinstance(item, str) and item for item in extends
    ):
        found.append("renovate.json: extends must be a list of non-empty strings")
    for pattern in regex_patterns(data):
        if len(pattern) > 1 and pattern.startswith("/") and pattern.endswith("/"):
            try:
                re.compile(pattern[1:-1])
            except re.error as error:
                found.append(
                    f"renovate.json: the pattern {pattern} does not compile: {error}"
                )
    return found


def main(argv: Sequence[str], root: Path | None = None) -> int:
    if argv:
        print("usage: check_renovate_config.py", file=sys.stderr)
        return 2
    base = Path(__file__).resolve().parent.parent if root is None else root
    path = base / "renovate.json"
    try:
        text = path.read_text(encoding="utf-8")
    except OSError as error:
        print(f"renovate.json: {error}", file=sys.stderr)
        return 1
    found = problems(text)
    for message in found:
        print(message, file=sys.stderr)
    if found:
        return 1
    print("renovate.json: valid JSON, extends and patterns are well formed")
    return 0


if __name__ == "__main__":
    sys.exit(main(sys.argv[1:]))
