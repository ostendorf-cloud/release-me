# Copyright 2026 Simon Ostendorf
# SPDX-License-Identifier: Apache-2.0
"""Runs addlicense in check mode over every file that has to carry the header.

The file set comes from scripts/license_files.py, shared with the CI job and with
scripts/check_license_spdx.py. An empty set fails instead of passing. addlicense
only checks that a header exists. check_license_spdx.py checks that it names the
right license.
"""

from __future__ import annotations

import subprocess
import sys
from collections.abc import Callable, Sequence
from pathlib import Path

import license_files

COMMAND = [
    "addlicense",
    "-check",
    "-c",
    "Simon Ostendorf",
    "-y",
    "2026",
    "-l",
    "apache",
    "-s=only",
]


def main(
    argv: Sequence[str],
    root: Path | None = None,
    runner: Callable[[list[str]], int] | None = None,
) -> int:
    if argv:
        print("usage: check_license_headers.py", file=sys.stderr)
        return 2
    base = Path(__file__).resolve().parent.parent if root is None else root
    files = license_files.covered_files(base)
    if not files:
        print(
            "no file matched scripts/license_files.py, nothing was checked",
            file=sys.stderr,
        )
        return 1
    command = [*COMMAND, *files]
    if runner is None:
        return subprocess.run(command, cwd=base, check=False).returncode
    return runner(command)


if __name__ == "__main__":
    sys.exit(main(sys.argv[1:]))
