# Copyright 2026 Simon Ostendorf
# SPDX-License-Identifier: Apache-2.0
"""Tests of scripts/check_image_run.py, without a container engine."""

from __future__ import annotations

import subprocess
import sys
import tempfile
import unittest
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parent.parent / "scripts"))

import check_image_run


class CheckImageRunTest(unittest.TestCase):
    def test_the_container_runs_as_the_runner_starts_it(self) -> None:
        command = check_image_run.run_command(
            "docker", "release-me:check", Path("/repo")
        )
        self.assertEqual(command[:3], ["docker", "run", "--rm"])
        self.assertIn("--read-only", command)
        self.assertEqual(command[command.index("--user") + 1], "65532:65532")
        self.assertEqual(command[command.index("--volume") + 1], "/repo:/work:ro")
        self.assertEqual(command[-2:], ["release-me:check", "next"])

    def test_the_scratch_repository_has_a_tag_and_a_fix_after_it(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            check_image_run.build_repository(Path(tmp))
            log = subprocess.run(
                ["git", "log", "--format=%s", "--decorate-refs=refs/tags/*"],
                cwd=tmp,
                check=True,
                capture_output=True,
                text=True,
            ).stdout.splitlines()
        self.assertEqual(log, ["fix: second", "feat: first"])

    def test_main_needs_an_image(self) -> None:
        self.assertEqual(check_image_run.main([]), 2)


if __name__ == "__main__":
    unittest.main()
