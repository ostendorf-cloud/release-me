# Copyright 2026 Simon Ostendorf
# SPDX-License-Identifier: Apache-2.0
"""Tests of scripts/check_dco.py.

A commit is built in the shape of GitHub's "list commits on a pull request"
response: the raw message, the author and committer as recorded, the parent list,
and the account the author resolves to.
"""

from __future__ import annotations

import io
import json
import os
import subprocess
import sys
import tempfile
import unittest
from pathlib import Path
from typing import Any

sys.path.insert(0, str(Path(__file__).resolve().parent.parent / "scripts"))

import check_dco

ADA = ("Ada Lovelace", "ada@example.com")
GRACE = ("Grace Hopper", "grace@example.com")
GITHUB = ("GitHub", "noreply@github.com")


def commit(
    sha: str,
    message: str,
    author: tuple[str, str] = ADA,
    committer: tuple[str, str] | None = None,
    parents: int = 1,
    account: dict[str, str] | None = None,
) -> dict[str, Any]:
    who = committer or author
    return {
        "sha": sha,
        "parents": [{"sha": f"p{i}"} for i in range(parents)],
        "author": account,
        "commit": {
            "message": message,
            "author": {"name": author[0], "email": author[1]},
            "committer": {"name": who[0], "email": who[1]},
        },
    }


def trailer(name: str = ADA[0], email: str = ADA[1]) -> str:
    return f"Signed-off-by: {name} <{email}>"


class Run:
    def __init__(self, status: int, out: str, err: str) -> None:
        self.status, self.out, self.err = status, out, err


def run(
    commits: list[Any], env: dict[str, str] | None = None, raw: str | None = None
) -> Run:
    out, err = io.StringIO(), io.StringIO()
    stdin = io.StringIO(json.dumps(commits) if raw is None else raw)
    status = check_dco.main([], env or {}, stdin, out, err)
    return Run(status, out.getvalue(), err.getvalue())


class JudgeTest(unittest.TestCase):
    def verdict(self, **kwargs: Any) -> Run:
        message = kwargs.pop("message")
        return run([commit("abc123", message, **kwargs)])

    def test_signed_commit_passes(self) -> None:
        self.assertEqual(self.verdict(message=f"fix: x\n\n{trailer()}\n").status, 0)

    def test_missing_trailer_fails_and_names_the_commit(self) -> None:
        result = self.verdict(message="fix: x\n")
        self.assertEqual(result.status, 1)
        self.assertIn("`abc123`: no sign-off trailer", result.out)

    def test_trailer_naming_an_unrelated_person_fails(self) -> None:
        result = self.verdict(
            message=f"x\n\n{trailer('Alan Turing', 'alan@example.com')}\n"
        )
        self.assertEqual(result.status, 1)
        self.assertIn("matches neither the author", result.out)

    def test_case_does_not_matter(self) -> None:
        self.assertEqual(
            self.verdict(
                message="x\n\n" + trailer("ADA LOVELACE", "ADA@EXAMPLE.COM")
            ).status,
            0,
        )

    def test_one_matching_trailer_among_several_passes(self) -> None:
        message = f"x\n\n{trailer('Alan Turing', 'alan@example.com')}\n{trailer()}\n"
        self.assertEqual(self.verdict(message=message).status, 0)

    def test_indented_trailer_fails(self) -> None:
        self.assertEqual(self.verdict(message=f"x\n\n  {trailer()}\n").status, 1)

    def test_trailing_whitespace_and_carriage_return_pass(self) -> None:
        self.assertEqual(self.verdict(message=f"x\n\n{trailer()}  \r\n").status, 0)

    def test_trailer_without_an_address_fails(self) -> None:
        self.assertEqual(
            self.verdict(message="x\n\nSigned-off-by: Ada Lovelace\n").status, 1
        )
        self.assertEqual(
            self.verdict(message="x\n\nSigned-off-by: Ada <not-an-address>\n").status, 1
        )

    def test_trailer_matching_the_author_of_a_commit_committed_by_somebody_else_passes(
        self,
    ) -> None:
        result = self.verdict(message=f"x\n\n{trailer()}\n", committer=GITHUB)
        self.assertEqual(result.status, 0)

    def test_trailer_matching_the_committer_passes(self) -> None:
        message = f"x\n\n{trailer(*GRACE)}\n"
        self.assertEqual(self.verdict(message=message, committer=GRACE).status, 0)

    def test_trailer_pairing_one_identitys_name_with_anothers_address_fails(
        self,
    ) -> None:
        message = f"x\n\n{trailer(ADA[0], GITHUB[1])}\n"
        result = self.verdict(message=message, committer=GITHUB)
        self.assertEqual(result.status, 1)

    def test_unsigned_merge_commit_is_skipped(self) -> None:
        result = run(
            [commit("m1", "Merge pull request #1", parents=2), commit("c1", trailer())]
        )
        self.assertEqual(result.status, 0)
        self.assertIn("1 commit(s) checked, 1 skipped", result.out)

    def test_commit_authored_by_a_bot_account_is_skipped(self) -> None:
        account = {"type": "Bot", "login": "renovate[bot]"}
        self.assertEqual(
            self.verdict(message="chore: bump\n", account=account).status, 0
        )

    def test_empty_trailer_address_does_not_match_an_empty_identity(self) -> None:
        item = commit("e1", "x\n\nSigned-off-by: Ada <>\n", author=("Ada", ""))
        result = run([item])
        self.assertEqual(result.status, 1)
        self.assertIn("no usable author or committer identity", result.out)

    def test_tabs_and_newlines_in_an_identity_keep_one_line_per_commit(self) -> None:
        item = commit("t1", "x\n", author=("Ada\tL\nL", "ada@example.com"))
        result = run([item])
        failing = [
            line for line in result.out.splitlines() if line.startswith("- `t1`")
        ]
        self.assertEqual(len(failing), 1)


class ReportTest(unittest.TestCase):
    def test_report_names_every_failure_and_keeps_the_fix(self) -> None:
        result = run(
            [commit("a1", "x\n"), commit("b2", "y\n"), commit("c3", trailer())]
        )
        self.assertEqual(result.status, 1)
        self.assertTrue(
            result.out.startswith("2 of 3 commit(s) lack a valid DCO sign-off.")
        )
        self.assertIn("`a1`", result.out)
        self.assertIn("`b2`", result.out)
        self.assertIn("git commit --amend --signoff", result.out)

    def test_dco_report_writes_the_same_text_to_a_file(self) -> None:
        with tempfile.TemporaryDirectory() as folder:
            path = Path(folder) / "report.md"
            result = run([commit("a1", "x\n")], {"DCO_REPORT": str(path)})
            self.assertEqual(path.read_text(), result.out)

    def test_empty_input_is_an_error_not_a_pass(self) -> None:
        for raw in ("", "[]", "  \n"):
            with self.subTest(raw=raw):
                result = run([], raw=raw)
                self.assertEqual(result.status, 2)
                self.assertIn("no commits to check", result.err)

    def test_paginated_input_reads_like_one_array(self) -> None:
        pages = (
            json.dumps([commit("a1", "x\n")]) + "\n" + json.dumps([commit("b2", "y\n")])
        )
        result = run([], raw=pages)
        self.assertEqual(result.status, 1)
        self.assertIn("2 of 2 commit(s)", result.out)

    def test_plain_stream_of_commit_objects_reads_the_same(self) -> None:
        raw = json.dumps(commit("a1", "x\n")) + json.dumps(commit("b2", "y\n"))
        self.assertIn("2 of 2 commit(s)", run([], raw=raw).out)

    def test_input_that_is_not_json_is_unusable(self) -> None:
        result = run([], raw="not json")
        self.assertEqual(result.status, 2)

    def test_expected_commit_count_fails_closed_on_a_mismatch(self) -> None:
        item = commit("a1", trailer())
        self.assertEqual(run([item], {"DCO_EXPECTED_COMMITS": "1"}).status, 0)
        result = run([item], {"DCO_EXPECTED_COMMITS": "2"})
        self.assertEqual(result.status, 2)
        self.assertIn("only 1 of 2 commit(s) were checked", result.err)

    def test_files_named_as_arguments_are_read(self) -> None:
        with tempfile.TemporaryDirectory() as folder:
            path = Path(folder) / "commits.json"
            path.write_text(json.dumps([commit("a1", trailer())]))
            out, err = io.StringIO(), io.StringIO()
            self.assertEqual(check_dco.main([str(path)], {}, None, out, err), 0)

    def test_missing_file_is_unusable(self) -> None:
        err = io.StringIO()
        self.assertEqual(
            check_dco.main(["/nonexistent.json"], {}, None, io.StringIO(), err), 2
        )


class GitModeTest(unittest.TestCase):
    """Real commits in a throwaway repository, read through --git BASE HEAD."""

    def setUp(self) -> None:
        holder = tempfile.TemporaryDirectory()
        self.addCleanup(holder.cleanup)
        self.repo = Path(holder.name)
        self.git("init", "-q", "-b", "main")
        self.git("config", "user.name", ADA[0])
        self.git("config", "user.email", ADA[1])
        self.git("config", "commit.gpgsign", "false")
        self.git("commit", "-q", "--allow-empty", "-m", "base")
        self.base = self.git("rev-parse", "HEAD").strip()

    def git(self, *args: str) -> str:
        return subprocess.run(
            ["git", *args], cwd=self.repo, check=True, capture_output=True, text=True
        ).stdout

    def check(self) -> Run:
        out, err = io.StringIO(), io.StringIO()
        original = os.getcwd()
        os.chdir(self.repo)
        try:
            status = check_dco.main(["--git", self.base, "HEAD"], {}, None, out, err)
        finally:
            os.chdir(original)
        return Run(status, out.getvalue(), err.getvalue())

    def test_commit_with_git_sign_off_passes(self) -> None:
        self.git("commit", "-q", "--allow-empty", "-s", "-m", "fix: x")
        self.assertEqual(self.check().status, 0)

    def test_unsigned_commit_fails_and_names_it(self) -> None:
        self.git("commit", "-q", "--allow-empty", "-m", "fix: x")
        sha = self.git("rev-parse", "HEAD").strip()
        result = self.check()
        self.assertEqual(result.status, 1)
        self.assertIn(f"`{sha}`: no sign-off trailer", result.out)

    def test_only_the_range_is_read(self) -> None:
        self.git("commit", "-q", "--allow-empty", "-s", "-m", "fix: x")
        self.assertIn("1 commit(s) checked", self.check().out)

    def test_merge_commit_is_skipped(self) -> None:
        self.git("checkout", "-q", "-b", "side")
        self.git("commit", "-q", "--allow-empty", "-s", "-m", "side")
        self.git("checkout", "-q", "main")
        self.git("commit", "-q", "--allow-empty", "-s", "-m", "main")
        self.git("merge", "-q", "--no-ff", "-m", "Merge side", "side")
        result = self.check()
        self.assertEqual(result.status, 0)
        self.assertIn("1 skipped", result.out)

    def test_bot_author_is_skipped(self) -> None:
        self.git(
            "commit",
            "-q",
            "--allow-empty",
            "-m",
            "chore(deps): bump",
            "--author",
            "renovate[bot] <1+renovate[bot]@users.noreply.github.com>",
        )
        result = self.check()
        self.assertEqual(result.status, 0)
        self.assertIn("1 skipped", result.out)

    def test_empty_range_is_an_error(self) -> None:
        result = self.check()
        self.assertEqual(result.status, 2)
        self.assertIn("no commits to check", result.err)

    def test_unknown_revision_is_unusable_and_usage_is_checked(self) -> None:
        err = io.StringIO()
        self.assertEqual(
            check_dco.main(["--git", "nope", "HEAD"], {}, None, io.StringIO(), err), 2
        )
        self.assertEqual(
            check_dco.main(["--git", "x"], {}, None, io.StringIO(), err), 2
        )


if __name__ == "__main__":
    unittest.main()
