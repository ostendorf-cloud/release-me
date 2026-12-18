# Copyright 2026 Simon Ostendorf
# SPDX-License-Identifier: Apache-2.0
"""Tests of scripts/license_files.py and scripts/check_license_spdx.py.

Every case builds a small repository in a temporary folder, so nothing depends on
the real one.
"""

from __future__ import annotations

import contextlib
import io
import sys
import tempfile
import unittest
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parent.parent / "scripts"))

import check_license_headers
import check_license_spdx
import license_files

APACHE = "Apache License\nVersion 2.0, January 2004\nhttp://www.apache.org/licenses/\n"
ELASTIC = (
    "Elastic License 2.0\n\nURL: https://www.elastic.co/licensing/elastic-license\n"
)
MIT_PERMISSION = (
    "Permission is hereby granted, free of charge, to any person obtaining a copy\n"
    "of this software.\n"
)
MIT_CONDITION = "The above copyright notice and this permission notice shall be included in all copies.\n"
MIT = (
    "MIT License\n\nCopyright (c) 2026 Someone\n\n"
    + MIT_PERMISSION
    + "\n"
    + MIT_CONDITION
)
GO_HEADER = "// Copyright 2026 Simon Ostendorf\n// SPDX-License-Identifier: Apache-2.0\n\npackage x\n"
SH_HEADER = "#!/usr/bin/env bash\n# Copyright 2026 Simon Ostendorf\n# SPDX-License-Identifier: Apache-2.0\n"


class TreeCase(unittest.TestCase):
    def setUp(self) -> None:
        holder = tempfile.TemporaryDirectory()
        self.addCleanup(holder.cleanup)
        self.root = Path(holder.name)

    def put(self, path: str, content: str) -> None:
        target = self.root / path
        target.parent.mkdir(parents=True, exist_ok=True)
        target.write_text(content, encoding="utf-8")

    def check(self) -> tuple[int, str, str]:
        out, err = io.StringIO(), io.StringIO()
        with contextlib.redirect_stdout(out), contextlib.redirect_stderr(err):
            status = check_license_spdx.main([], root=self.root)
        return status, out.getvalue(), err.getvalue()

    def good_tree(self, license_text: str = APACHE) -> None:
        self.put("LICENSE", license_text)
        self.put("cmd/main.go", GO_HEADER)
        self.put("scripts/tool.sh", SH_HEADER)


class LicenseFilesTest(TreeCase):
    def test_lists_go_shell_and_python_files_sorted(self) -> None:
        self.put("b.py", "")
        self.put("a/z.go", "")
        self.put("a/y.sh", "")
        self.put("README.md", "")
        self.put("go.mod", "")
        self.assertEqual(
            license_files.covered_files(self.root), ["./a/y.sh", "./a/z.go", "./b.py"]
        )

    def test_worktree_copies_and_node_modules_are_not_covered(self) -> None:
        self.put(".worktrees/x/main.go", "")
        self.put(".claude/worktrees/x/main.go", "")
        self.put("node_modules/p/index.py", "")
        self.put("cmd/main.go", "")
        self.assertEqual(license_files.covered_files(self.root), ["./cmd/main.go"])

    def test_other_files_under_dot_claude_are_covered(self) -> None:
        self.put(".claude/other.go", "")
        self.assertEqual(license_files.covered_files(self.root), ["./.claude/other.go"])

    def test_only_regular_files_are_listed(self) -> None:
        (self.root / "dir.go").mkdir()
        (self.root / "real.go").write_text("")
        (self.root / "link.go").symlink_to(self.root / "real.go")
        self.assertEqual(license_files.covered_files(self.root), ["./real.go"])


class CheckSpdxTest(TreeCase):
    def test_matching_headers_pass(self) -> None:
        self.good_tree()
        status, out, _ = self.check()
        self.assertEqual(status, 0)
        self.assertIn("SPDX-License-Identifier: Apache-2.0", out)

    def test_go_file_naming_another_license_fails(self) -> None:
        self.good_tree()
        self.put("cmd/main.go", "// SPDX-License-Identifier: Elastic-2.0\n")
        status, _, err = self.check()
        self.assertEqual(status, 1)
        self.assertIn("./cmd/main.go: names 'Elastic-2.0', LICENSE is Apache-2.0", err)

    def test_swapped_license_fails_the_apache_headers(self) -> None:
        for text, name in [(ELASTIC, "Elastic-2.0"), (MIT, "MIT")]:
            with self.subTest(name=name):
                self.good_tree(text)
                status, _, err = self.check()
                self.assertEqual(status, 1)
                self.assertIn(f"LICENSE is {name}", err)

    def test_elastic_headers_pass_under_an_elastic_license(self) -> None:
        self.good_tree(ELASTIC)
        self.put("cmd/main.go", "// SPDX-License-Identifier: Elastic-2.0\n")
        self.put(
            "scripts/tool.sh", "#!/bin/sh\n# SPDX-License-Identifier: Elastic-2.0\n"
        )
        self.assertEqual(self.check()[0], 0)

    def test_unrecognised_license_fails_closed(self) -> None:
        self.good_tree("Some other license\nterms\n")
        status, _, err = self.check()
        self.assertEqual(status, 2)
        self.assertIn("LICENSE is not recognised", err)

    def test_missing_license_fails_closed(self) -> None:
        self.put("cmd/main.go", GO_HEADER)
        status, _, err = self.check()
        self.assertEqual(status, 2)
        self.assertIn("LICENSE not found", err)

    def test_mit_look_alikes_are_not_recognised(self) -> None:
        cases = {
            "a copyright notice alone": "Copyright (c) 2026 Someone\n",
            "a title without the permission sentence": "MIT License\n\nCopyright\n",
            "the permission sentence below line 10": "MIT License\n"
            + "\n" * 11
            + MIT_PERMISSION
            + MIT_CONDITION,
            "another sentence that starts with Permission": "MIT License\n\n"
            "Permission is hereby granted to everyone.\n" + MIT_CONDITION,
            "MIT-0 without the condition": "MIT No Attribution\n\n" + MIT_PERMISSION,
            "the JSON license": MIT
            + "\nThe software shall be used for Good, not Evil.\n",
        }
        for name, text in cases.items():
            with self.subTest(name=name):
                self.good_tree(text)
                self.assertEqual(self.check()[0], 2)

    def test_mit_permission_sentence_on_line_ten_is_recognised(self) -> None:
        text = "MIT License\n" + "\n" * 8 + MIT_PERMISSION + MIT_CONDITION
        self.good_tree(text)
        status, _, err = self.check()
        self.assertEqual(status, 1)
        self.assertIn("LICENSE is MIT", err)

    def test_wrapped_mit_sentences_and_crlf_are_recognised(self) -> None:
        text = (
            "MIT License\r\n\r\nPermission is hereby granted, free of charge, to any person\r\n"
            "obtaining a copy of this software.\r\n\r\nThe above copyright notice and this\r\n"
            "permission notice shall be included.\r\n"
        )
        self.good_tree(text)
        status, _, err = self.check()
        self.assertEqual(status, 1)
        self.assertIn("LICENSE is MIT", err)

    def test_apache_with_another_version_is_not_recognised(self) -> None:
        self.good_tree("Apache License\nVersion 1.1\n")
        self.assertEqual(self.check()[0], 2)

    def test_blank_lines_trailing_blanks_and_crlf_in_the_opening_are_ignored(
        self,
    ) -> None:
        self.good_tree("\n  Apache License  \r\n\r\n  Version 2.0, January 2004  \r\n")
        self.assertEqual(self.check()[0], 0)

    def test_header_position_decides(self) -> None:
        cases = [
            ("no SPDX line", "package x\n", 1),
            ("line 4", "// a\n// b\n// c\n// SPDX-License-Identifier: Apache-2.0\n", 0),
            (
                "line 5",
                "// a\n// b\n// c\n// d\n// SPDX-License-Identifier: Apache-2.0\n",
                0,
            ),
            (
                "line 6",
                "// a\n// b\n// c\n// d\n// e\n// SPDX-License-Identifier: Apache-2.0\n",
                1,
            ),
            ("not at the start", "x // SPDX-License-Identifier: Apache-2.0\n", 1),
            ("trailing space and CR", "// SPDX-License-Identifier: Apache-2.0 \r\n", 0),
        ]
        for name, content, want in cases:
            with self.subTest(name=name):
                self.good_tree()
                self.put("cmd/main.go", content)
                self.assertEqual(self.check()[0], want)

    def test_identifier_is_compared_exactly(self) -> None:
        for found in ("Apache-2.0 OR MIT", "apache-2.0"):
            with self.subTest(found=found):
                self.good_tree()
                self.put("cmd/main.go", f"// SPDX-License-Identifier: {found}\n")
                status, _, err = self.check()
                self.assertEqual(status, 1)
                self.assertIn(f"names '{found}'", err)

    def test_empty_file_set_fails(self) -> None:
        self.put("LICENSE", APACHE)
        self.put("README.md", "x")
        status, _, err = self.check()
        self.assertEqual(status, 1)
        self.assertIn("nothing was checked", err)

    def test_python_files_are_checked_too(self) -> None:
        self.good_tree()
        self.put("tool.py", "# SPDX-License-Identifier: MIT\n")
        status, _, err = self.check()
        self.assertEqual(status, 1)
        self.assertIn("./tool.py: names 'MIT'", err)


class CheckHeadersTest(TreeCase):
    def test_runs_addlicense_over_every_covered_file(self) -> None:
        self.put("a.go", "")
        self.put("b/c.py", "")
        self.put("README.md", "")
        calls: list[list[str]] = []

        def runner(command: list[str]) -> int:
            calls.append(command)
            return 0

        self.assertEqual(check_license_headers.main([], self.root, runner), 0)
        self.assertEqual(calls[0][0:2], ["addlicense", "-check"])
        self.assertEqual(calls[0][-2:], ["./a.go", "./b/c.py"])

    def test_returns_the_status_of_addlicense(self) -> None:
        self.put("a.go", "")
        self.assertEqual(check_license_headers.main([], self.root, lambda _: 1), 1)

    def test_an_empty_file_set_fails_without_running_addlicense(self) -> None:
        self.put("README.md", "")
        called: list[bool] = []
        err = io.StringIO()
        with contextlib.redirect_stderr(err):
            status = check_license_headers.main(
                [], self.root, lambda _: called.append(True) or 0
            )
        self.assertEqual(status, 1)
        self.assertEqual(called, [])
        self.assertIn("nothing was checked", err.getvalue())


if __name__ == "__main__":
    unittest.main()
