# Copyright 2026 Simon Ostendorf
# SPDX-License-Identifier: Apache-2.0
"""Picks the release the action jobs of the checks workflow download.

The action downloads the release that the VERSION file names. On a release pull
request that file names the version the pull request is about to release, and no
release of it exists yet, so the download fails with HTTP 404. This script prints
`version=<version>` for the VERSION file when that release is published, and the
newest published release otherwise. The jobs still download, verify, extract and
run a real release.

It only reads: `gh release view` and `gh release list`, with the token of the job.

Usage:
    python scripts/pick_action_version.py [VERSION_FILE]

It writes the line to the file named by GITHUB_OUTPUT, and to standard output
when the variable is not set.
"""

from __future__ import annotations

import os
import subprocess
import sys
from collections.abc import Callable, Sequence
from pathlib import Path

Run = Callable[[Sequence[str]], "subprocess.CompletedProcess[str]"]

NOT_FOUND = "release not found"


class PickError(Exception):
    """The release lookup failed in a way that is not "no such release"."""


def run(args: Sequence[str]) -> subprocess.CompletedProcess[str]:
    return subprocess.run(list(args), check=False, text=True, capture_output=True)


def file_version(text: str) -> str:
    """The version of a VERSION file: its first word, which a marker comment may follow."""
    words = text.split()
    if not words:
        raise PickError("the VERSION file is empty")
    return words[0].removeprefix("v")


def is_published(version: str, runner: Run) -> bool:
    """True for a published release. A draft and a missing release are not."""
    result = runner(
        [
            "gh",
            "release",
            "view",
            f"v{version}",
            "--json",
            "isDraft",
            "--jq",
            ".isDraft",
        ]
    )
    if result.returncode == 0:
        return result.stdout.strip() == "false"
    if NOT_FOUND in result.stderr.lower():
        return False
    raise PickError(f"cannot read the release v{version}: {result.stderr.strip()}")


def newest_published(runner: Run) -> str:
    result = runner(
        [
            "gh", "release", "list",
            "--exclude-drafts", "--exclude-pre-releases",
            "--limit", "1",
            "--json", "tagName", "--jq", ".[0].tagName",
        ]
    )  # fmt: skip
    tag = result.stdout.strip()
    if result.returncode != 0 or not tag.startswith("v"):
        raise PickError(f"cannot find a published release: {result.stderr.strip()}")
    return tag.removeprefix("v")


def pick(version_file: Path, runner: Run | None = None) -> str:
    runner = runner or run
    wanted = file_version(version_file.read_text())
    if is_published(wanted, runner):
        return wanted
    newest = newest_published(runner)
    print(f"v{wanted} is not published, the job runs v{newest}", file=sys.stderr)
    return newest


def main(argv: Sequence[str], environ: dict[str, str] | None = None) -> int:
    env = os.environ if environ is None else environ
    if len(argv) > 1:
        print("usage: pick_action_version.py [VERSION_FILE]", file=sys.stderr)
        return 2
    path = Path(argv[0] if argv else "VERSION")
    try:
        line = f"version={pick(path)}\n"
    except (PickError, OSError) as error:
        print(f"pick_action_version: {error}", file=sys.stderr)
        return 1
    target = env.get("GITHUB_OUTPUT")
    if target:
        with open(target, "a", encoding="utf-8") as output:
            output.write(line)
    else:
        sys.stdout.write(line)
    return 0


if __name__ == "__main__":
    sys.exit(main(sys.argv[1:]))
