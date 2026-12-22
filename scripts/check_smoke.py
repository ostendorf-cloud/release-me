# Copyright 2026 Simon Ostendorf
# SPDX-License-Identifier: Apache-2.0
"""Builds the release-me binary and runs it end to end on a scratch repository.

The check runs on every system the CLI ships for. It proves that the binary starts
(`version` and `--version`), that it reads a configuration and finds the forge of the origin remote
(`check`), and that it walks the history with git (`next`). No network is used: the
scratch repository points at a host that is never contacted, and the token variables
are removed, so `check` stops at the missing token before any request.

Usage:
    python scripts/check_smoke.py
"""

from __future__ import annotations

import os
import subprocess
import sys
import tempfile
from collections.abc import Mapping, Sequence
from pathlib import Path

from isolated_git import ISOLATED

VERSION = "0.0.0-smoke"
EXPECTED_NEXT = "0.1.1 (fix)"
TOKEN_VARIABLES = ("GITHUB_TOKEN", "GITLAB_TOKEN", "GH_TOKEN", "CI_JOB_TOKEN")
# A GitLab on a loopback port nothing listens on: `check` resolves the forge
# from the configuration and the origin remote, and its one request is refused.
FORGE_URL = "http://127.0.0.1:9"
CONFIG = f"initial-version: 0.1.0\nforge: gitlab\nbase-url: {FORGE_URL}\n"
REMOTE = f"{FORGE_URL}/example/example.git"


def binary_name(platform: str) -> str:
    """The file name of the built binary: Windows needs the .exe suffix."""
    return "release-me.exe" if platform == "win32" else "release-me"


def clean_environment(environment: Mapping[str, str]) -> dict[str, str]:
    """The environment of the release-me binary.

    It has no token variable, so `check` never reaches the network, and it hides the
    git config of the machine.
    """
    return {
        key: value
        for key, value in environment.items()
        if key.upper() not in TOKEN_VARIABLES
    } | ISOLATED


def git(directory: Path, *args: str) -> None:
    identity = ["-c", "user.name=Smoke", "-c", "user.email=smoke@example.com"]
    subprocess.run(
        ["git", *identity, *args],
        cwd=directory,
        env=os.environ | ISOLATED,
        check=True,
        capture_output=True,
    )


def build_repository(directory: Path) -> None:
    """A configuration, one tagged feature and one fix after it, and an origin."""
    git(directory, "init", "--quiet", "--initial-branch", "main")
    (directory / "release-me.yaml").write_text(CONFIG, encoding="utf-8")
    git(directory, "add", "release-me.yaml")
    git(directory, "commit", "--quiet", "--no-gpg-sign", "-m", "feat: first")
    git(directory, "tag", "v0.1.0")
    git(
        directory,
        "commit",
        "--quiet",
        "--allow-empty",
        "--no-gpg-sign",
        "-m",
        "fix: second",
    )
    git(directory, "remote", "add", "origin", REMOTE)


def run(
    command: Sequence[str], directory: Path, environment: Mapping[str, str]
) -> subprocess.CompletedProcess[str]:
    return subprocess.run(
        list(command),
        cwd=directory,
        env=dict(environment),
        check=False,
        capture_output=True,
        text=True,
    )


def judge_version(result: subprocess.CompletedProcess[str]) -> str:
    """An error message, or an empty string when `version` printed the built version."""
    want = f"release-me {VERSION}\n"
    if result.returncode != 0 or result.stdout != want:
        return (
            f"release-me version exited {result.returncode} and printed "
            f"{result.stdout!r}, want {want!r}: {result.stderr.strip()}"
        )
    return ""


def judge_check(result: subprocess.CompletedProcess[str]) -> str:
    """`check` must read the config, find the forge and report the missing token.

    No config problem may show, and the refused request shows as a labels problem.
    """
    lines = [line.strip() for line in result.stdout.splitlines() if line.strip()]
    forge_found = any(line.startswith("forge: gitlab") for line in lines)
    token_found = any(line.startswith("token: ") for line in lines)
    config_problem = any(line.startswith("config: ") for line in lines)
    if result.returncode != 1 or not forge_found or not token_found or config_problem:
        return (
            f"release-me check exited {result.returncode} and printed {lines!r}, "
            "want exit 1, the forge line, the missing token and no config problem: "
            f"{result.stderr.strip()}"
        )
    return ""


def judge_next(result: subprocess.CompletedProcess[str]) -> str:
    if result.returncode != 0 or result.stdout.strip() != EXPECTED_NEXT:
        return (
            f"release-me next exited {result.returncode} and printed "
            f"{result.stdout.strip()!r}, want {EXPECTED_NEXT!r}: {result.stderr.strip()}"
        )
    return ""


def build(root: Path, target: Path) -> str:
    """Builds the binary at target, and returns an error message or an empty string."""
    result = subprocess.run(
        [
            "go", "build",
            "-ldflags", f"-X main.Version={VERSION}",
            "-o", str(target),
            "./cmd/release-me",
        ],
        cwd=root,
        check=False,
        capture_output=True,
        text=True,
    )  # fmt: skip
    if result.returncode != 0:
        return f"go build failed: {result.stderr.strip()}"
    return ""


def smoke(root: Path, platform: str, environment: Mapping[str, str]) -> list[str]:
    """Every problem found, an empty list when the binary passes."""
    with tempfile.TemporaryDirectory() as tmp:
        scratch = Path(tmp)
        binary = scratch / binary_name(platform)
        error = build(root, binary)
        if error:
            return [error]
        repository = scratch / "repository"
        repository.mkdir()
        build_repository(repository)
        env = clean_environment(environment)
        steps = (
            ("version", judge_version),
            ("--version", judge_version),
            ("check", judge_check),
            ("next", judge_next),
        )
        problems = []
        for command, judge in steps:
            message = judge(run([str(binary), command], repository, env))
            if message:
                problems.append(message)
        return problems


def main(argv: Sequence[str]) -> int:
    if argv:
        print("usage: check_smoke.py", file=sys.stderr)
        return 2
    root = Path(__file__).resolve().parent.parent
    problems = smoke(root, sys.platform, os.environ)
    for problem in problems:
        print(problem, file=sys.stderr)
    if problems:
        return 1
    print(
        f"{sys.platform}: version, --version, check and next work on the built binary"
    )
    return 0


if __name__ == "__main__":
    sys.exit(main(sys.argv[1:]))
