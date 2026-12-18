# Copyright 2026 Simon Ostendorf
# SPDX-License-Identifier: Apache-2.0
"""Prints, one per line, every file that has to carry the license header.

These are all Go files, all shell scripts and all Python files of the repository.
This is the one place that names the set. The task check:licence-headers, the
"licence-headers" CI job and scripts/check_license_spdx.py all read it from here, so the
presence check and the identifier check cannot cover different files.

Not covered, on purpose: Markdown, YAML, JSON, TOML, the Containerfile, go.mod,
go.sum, LICENSE and VERSION. These file types carry no header in this repository,
and AGENTS.md records the decision. Worktrees are skipped because they hold copies
of this repository's own files. Regular files only: a symlink or a directory named
like a source file is not listed.

Prints nothing when no file matches. The callers treat an empty set as a failure,
this script only selects.
"""

from __future__ import annotations

import os
import sys
from collections.abc import Sequence
from pathlib import Path

SUFFIXES = (".go", ".sh", ".py")
SKIPPED_AT_ROOT = (".git", ".worktrees", ".claude/worktrees")
SKIPPED_ANYWHERE = ("node_modules",)


def covered_files(root: Path) -> list[str]:
    """Returns the covered files as paths like ./cmd/x.go, sorted by byte value."""
    found: list[str] = []
    for directory, names, files in os.walk(root):
        relative = Path(directory).relative_to(root).as_posix()
        names[:] = [
            name
            for name in names
            if not _skipped(name if relative == "." else f"{relative}/{name}", name)
        ]
        for file in files:
            path = Path(directory) / file
            if file.endswith(SUFFIXES) and path.is_file() and not path.is_symlink():
                found.append("./" + path.relative_to(root).as_posix())
    return sorted(found, key=lambda item: item.encode("utf-8"))


def _skipped(relative: str, name: str) -> bool:
    return relative in SKIPPED_AT_ROOT or name in SKIPPED_ANYWHERE


def main(argv: Sequence[str]) -> int:
    if argv:
        print("usage: license_files.py", file=sys.stderr)
        return 2
    root = Path(__file__).resolve().parent.parent
    for path in covered_files(root):
        print(path)
    return 0


if __name__ == "__main__":
    sys.exit(main(sys.argv[1:]))
