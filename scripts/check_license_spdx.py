# Copyright 2026 Simon Ostendorf
# SPDX-License-Identifier: Apache-2.0
"""Checks that the SPDX identifier of every covered file names the license in LICENSE.

addlicense -check accepts a header that names another license. This script closes
that gap. It exits 0 when every file matches, 1 when a file does not or the set
is empty, and 2 when LICENSE is not recognized.

The covered files come from scripts/license_files.py, the same list the addlicense
check uses. The identifier is derived from the opening lines of LICENSE through a
pinned table. A text that is not in the table is an error, never a guess, so
adding a license to the repository means adding a row here.

What it cannot catch: a LICENSE that is wrong itself, a license text edited below
its opening lines, and files outside the covered set.
"""

from __future__ import annotations

import re
import sys
from collections.abc import Sequence
from pathlib import Path

import license_files

HEADER = re.compile(r"^(?://|#) SPDX-License-Identifier: *(.*[^\s])\s*$")
PERMISSION = (
    "Permission is hereby granted, free of charge, to any person obtaining a copy"
)
CONDITION = "the above copyright notice and this permission notice shall be included"


def flatten(text: str) -> str:
    """Whitespace squeezed to single spaces, so a wrapped sentence still matches."""
    return re.sub(r" +", " ", re.sub(r"[\n\t]", " ", text))


def is_mit(text: str, first: str) -> bool:
    """True for the MIT text in its common forms, false for look-alikes.

    The permission sentence must be in the first 10 lines and the condition clause
    anywhere in the file. A first line of "MIT No Attribution" is MIT-0, which lacks
    the condition, and a "Good, not Evil" clause is the JSON license.
    """
    if first == "MIT No Attribution":
        return False
    top = flatten("\n".join(text.split("\n")[:10]))
    everything = flatten(text).lower()
    return (
        PERMISSION in top
        and CONDITION in everything
        and "good, not evil" not in everything
    )


def identify(license_text: str) -> tuple[str | None, str, str]:
    """Returns the SPDX identifier, or None, and the two opening lines."""
    text = license_text.replace("\r", "")
    opening = [line.strip() for line in text.split("\n") if line.strip()][:2]
    first = opening[0] if opening else ""
    second = opening[1] if len(opening) > 1 else ""
    if first == "Apache License":
        return (
            ("Apache-2.0" if second == "Version 2.0, January 2004" else None),
            first,
            second,
        )
    if first == "Elastic License 2.0":
        return "Elastic-2.0", first, second
    return ("MIT" if is_mit(text, first) else None), first, second


def check_files(root: Path, files: Sequence[str], expected: str) -> list[str]:
    """Returns one message per file whose header does not name the expected license."""
    problems = []
    for file in files:
        try:
            with (root / file).open(encoding="utf-8", errors="replace") as handle:
                head = [handle.readline() for _ in range(5)]
        except OSError as error:
            problems.append(f"{file}: {error}")
            continue
        found = next(
            (m[1] for line in head if (m := HEADER.match(line.rstrip("\n")))), None
        )
        if found is None:
            problems.append(
                f"{file}: no SPDX-License-Identifier line in the first 5 lines"
            )
        elif found != expected:
            problems.append(f"{file}: names '{found}', LICENSE is {expected}")
    return problems


def main(argv: Sequence[str], root: Path | None = None) -> int:
    if argv:
        print("usage: check_license_spdx.py", file=sys.stderr)
        return 2
    base = Path(__file__).resolve().parent.parent if root is None else root
    license_path = base / "LICENSE"
    if not license_path.is_file():
        print(f"LICENSE not found at {license_path}", file=sys.stderr)
        return 2
    expected, first, second = identify(license_path.read_text(encoding="utf-8"))
    if expected is None:
        print(
            f"LICENSE is not recognized: opens with '{first}' / '{second}'.",
            file=sys.stderr,
        )
        print(
            "Add its SPDX identifier to the table in scripts/check_license_spdx.py.",
            file=sys.stderr,
        )
        return 2

    files = license_files.covered_files(base)
    if not files:
        print(
            "no file matched scripts/license_files.py, nothing was checked",
            file=sys.stderr,
        )
        return 1
    problems = check_files(base, files, expected)
    if problems:
        for problem in problems:
            print(problem, file=sys.stderr)
        print(
            f"{len(problems)} of {len(files)} file(s) do not carry"
            f" SPDX-License-Identifier: {expected}",
            file=sys.stderr,
        )
        return 1
    print(f"{len(files)} file(s) carry SPDX-License-Identifier: {expected}")
    return 0


if __name__ == "__main__":
    sys.exit(main(sys.argv[1:]))
