# Copyright 2026 Simon Ostendorf
# SPDX-License-Identifier: Apache-2.0
"""Runs the release-me image against a scratch git repository.

The image runs as user 65532 with a read-only root file system, the way a runner
starts it. The repository is a bind mount that another user owns, so git has to
accept the directory. `release-me next` walks the history with git and needs no
network, so the check proves that git works in the image: the passwd entry, the
home directory and safe.directory.

Usage:
    python scripts/check_image_run.py IMAGE [ENGINE]
"""

from __future__ import annotations

import os
import subprocess
import sys
import tempfile
from collections.abc import Sequence
from pathlib import Path

from isolated_git import ISOLATED

EXPECTED = "0.1.1 (fix)"


def git(directory: Path, *args: str) -> None:
    identity = ["-c", "user.name=Check", "-c", "user.email=check@example.com"]
    command = ["git", *identity, *args]
    subprocess.run(
        command,
        cwd=directory,
        env=os.environ | ISOLATED,
        check=True,
        capture_output=True,
    )


def commit(directory: Path, message: str) -> None:
    git(directory, "commit", "--quiet", "--allow-empty", "--no-gpg-sign", "-m", message)


def build_repository(directory: Path) -> None:
    """One tagged feature and one fix after it, with an origin that is never contacted."""
    git(directory, "init", "--quiet", "--initial-branch", "main")
    commit(directory, "feat: first")
    git(directory, "tag", "v0.1.0")
    commit(directory, "fix: second")
    remote = "https://github.com/example/example.git"
    git(directory, "remote", "add", "origin", remote)


def run_command(engine: str, image: str, directory: Path) -> list[str]:
    return [
        engine, "run", "--rm",
        "--read-only",
        "--user", "65532:65532",
        "--volume", f"{directory}:/work:ro",
        "--workdir", "/work",
        "--env", "GITHUB_TOKEN=unused",
        image, "next",
    ]  # fmt: skip


def check(image: str, engine: str) -> str:
    """Returns an error message, or an empty string when the image passes."""
    with tempfile.TemporaryDirectory() as tmp:
        directory = Path(tmp)
        build_repository(directory)
        # Any user can read the repository, and none of them is 65532 by name.
        subprocess.run(["chmod", "-R", "a+rX", str(directory)], check=True)
        result = subprocess.run(
            run_command(engine, image, directory),
            check=False,
            capture_output=True,
            text=True,
        )
    if result.returncode != 0 or result.stdout.strip() != EXPECTED:
        return (
            f"release-me next in the image exited {result.returncode} "
            f"and printed {result.stdout.strip()!r}, want {EXPECTED!r}: {result.stderr.strip()}"
        )
    return ""


def main(argv: Sequence[str]) -> int:
    if not 1 <= len(argv) <= 2:
        print("usage: check_image_run.py IMAGE [ENGINE]", file=sys.stderr)
        return 2
    error = check(argv[0], argv[1] if len(argv) == 2 else "docker")
    if error:
        print(error, file=sys.stderr)
        return 1
    print(f"{argv[0]}: git works as user 65532 on a read-only root file system")
    return 0


if __name__ == "__main__":
    sys.exit(main(sys.argv[1:]))
