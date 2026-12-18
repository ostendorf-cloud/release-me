# Copyright 2026 Simon Ostendorf
# SPDX-License-Identifier: Apache-2.0
"""Tests of scripts/check_renovate_config.py."""

from __future__ import annotations

import contextlib
import io
import sys
import tempfile
import unittest
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parent.parent / "scripts"))

import check_renovate_config


class ProblemsTest(unittest.TestCase):
    def test_a_good_file_has_no_problem(self) -> None:
        text = '{"extends": ["github>owner/repo#v0"], "gitlabci": {"managerFilePatterns": ["/^ci\\\\.yaml$/"]}}'
        self.assertEqual(check_renovate_config.problems(text), [])

    def test_invalid_json_names_the_line(self) -> None:
        found = check_renovate_config.problems('{\n  "extends": [\n')
        self.assertEqual(len(found), 1)
        self.assertIn("renovate.json:3: not valid JSON", found[0])

    def test_top_level_must_be_an_object(self) -> None:
        self.assertIn("top level", check_renovate_config.problems("[]")[0])

    def test_extends_must_be_a_list_of_strings(self) -> None:
        for text in (
            '{"extends": "config:base"}',
            '{"extends": [1]}',
            '{"extends": [""]}',
        ):
            with self.subTest(text=text):
                self.assertIn("extends", check_renovate_config.problems(text)[0])

    def test_a_pattern_that_does_not_compile_is_named(self) -> None:
        text = '{"x": {"managerFilePatterns": ["/(unclosed/"]}}'
        found = check_renovate_config.problems(text)
        self.assertEqual(len(found), 1)
        self.assertIn("/(unclosed/", found[0])

    def test_a_plain_glob_is_not_compiled(self) -> None:
        self.assertEqual(
            check_renovate_config.problems(
                '{"x": {"managerFilePatterns": ["ci/*.yaml"]}}'
            ),
            [],
        )


class MainTest(unittest.TestCase):
    def run_in(self, content: str | None) -> tuple[int, str]:
        with tempfile.TemporaryDirectory() as folder:
            root = Path(folder)
            if content is not None:
                (root / "renovate.json").write_text(content)
            out, err = io.StringIO(), io.StringIO()
            with contextlib.redirect_stdout(out), contextlib.redirect_stderr(err):
                status = check_renovate_config.main([], root)
            return status, out.getvalue() + err.getvalue()

    def test_valid_file_passes(self) -> None:
        self.assertEqual(self.run_in('{"extends": []}')[0], 0)

    def test_broken_file_fails(self) -> None:
        self.assertEqual(self.run_in("{")[0], 1)

    def test_missing_file_fails_instead_of_passing(self) -> None:
        status, output = self.run_in(None)
        self.assertEqual(status, 1)
        self.assertIn("renovate.json", output)

    def test_arguments_are_a_usage_error(self) -> None:
        with contextlib.redirect_stderr(io.StringIO()):
            self.assertEqual(check_renovate_config.main(["x"]), 2)


if __name__ == "__main__":
    unittest.main()
