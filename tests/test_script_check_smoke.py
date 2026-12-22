# Copyright 2026 Simon Ostendorf
# SPDX-License-Identifier: Apache-2.0
"""Tests of scripts/check_smoke.py, without building the binary."""

from __future__ import annotations

import os
import subprocess
import sys
import tempfile
import unittest
from pathlib import Path
from unittest import mock

sys.path.insert(0, str(Path(__file__).resolve().parent.parent / "scripts"))

import check_smoke
from isolated_git import ISOLATED


def result(code: int, out: str = "", err: str = "") -> subprocess.CompletedProcess[str]:
    return subprocess.CompletedProcess([], code, out, err)


class CheckSmokeTest(unittest.TestCase):
    def test_windows_binaries_end_in_exe(self) -> None:
        self.assertEqual(check_smoke.binary_name("win32"), "release-me.exe")
        self.assertEqual(check_smoke.binary_name("linux"), "release-me")
        self.assertEqual(check_smoke.binary_name("darwin"), "release-me")

    def test_token_variables_are_removed_whatever_their_case(self) -> None:
        environment = {"GITHUB_TOKEN": "x", "github_token": "y", "PATH": "/bin"}
        self.assertEqual(
            check_smoke.clean_environment(environment), {"PATH": "/bin"} | ISOLATED
        )

    def test_version_must_print_the_built_version(self) -> None:
        self.assertEqual(
            check_smoke.judge_version(result(0, "release-me 0.0.0-smoke\n")), ""
        )
        self.assertNotEqual(check_smoke.judge_version(result(0, "0.0.0-smoke\n")), "")
        self.assertNotEqual(
            check_smoke.judge_version(result(0, "release-me dev\n")), ""
        )
        self.assertNotEqual(check_smoke.judge_version(result(1)), "")

    def test_check_needs_the_forge_line_and_the_missing_token_without_a_config_problem(
        self,
    ) -> None:
        good = (
            "forge: gitlab, resolved from release-me.yaml\n"
            "token: environment variable GITLAB_TOKEN is not set\n"
            "labels: connection refused\n"
        )
        self.assertEqual(check_smoke.judge_check(result(1, good)), "")
        broken = good + "config: unknown key\n"
        self.assertNotEqual(check_smoke.judge_check(result(1, broken)), "")
        self.assertNotEqual(check_smoke.judge_check(result(0, "ok\n")), "")

    def test_next_must_name_the_fix(self) -> None:
        self.assertEqual(check_smoke.judge_next(result(0, "0.1.1 (fix)\n")), "")
        self.assertNotEqual(check_smoke.judge_next(result(0, "0.2.0 (feat)\n")), "")

    def test_the_scratch_repository_has_a_tag_and_a_fix_after_it(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            check_smoke.build_repository(Path(tmp))
            log = subprocess.run(
                ["git", "log", "--format=%s"],
                cwd=tmp,
                check=True,
                capture_output=True,
                text=True,
            ).stdout.splitlines()
        self.assertEqual(log, ["fix: second", "feat: first"])

    def test_the_scratch_repository_ignores_the_global_git_config(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            config = Path(tmp) / "gitconfig"
            config.write_text("[tag]\n\tgpgsign = true\n", encoding="utf-8")
            repository = Path(tmp) / "repository"
            repository.mkdir()
            with mock.patch.dict(os.environ, {"GIT_CONFIG_GLOBAL": str(config)}):
                check_smoke.build_repository(repository)

    def test_main_takes_no_argument(self) -> None:
        self.assertEqual(check_smoke.main(["x"]), 2)


if __name__ == "__main__":
    unittest.main()
