# Copyright 2026 Simon Ostendorf
# SPDX-License-Identifier: Apache-2.0
"""Tests of scripts/pick_action_version.py, with gh replaced."""

from __future__ import annotations

import subprocess
import sys
import tempfile
import unittest
from collections.abc import Sequence
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parent.parent / "scripts"))

import pick_action_version as pick


class FakeGh:
    """Answers `gh release view` from a dict of tag to isDraft, and `list` with the newest."""

    def __init__(self, releases: dict[str, bool], newest: str = "v0.6.0") -> None:
        self.releases = releases
        self.newest = newest
        self.calls: list[list[str]] = []

    def __call__(self, args: Sequence[str]) -> subprocess.CompletedProcess[str]:
        self.calls.append(list(args))
        if args[:3] == ["gh", "release", "view"]:
            tag = args[3]
            if tag in self.releases:
                answer = "true\n" if self.releases[tag] else "false\n"
                return subprocess.CompletedProcess(args, 0, answer, "")
            return subprocess.CompletedProcess(args, 1, "", "release not found")
        if args[:3] == ["gh", "release", "list"]:
            return subprocess.CompletedProcess(args, 0, self.newest + "\n", "")
        raise AssertionError(f"unexpected call {args}")


def version_file(text: str) -> Path:
    directory = Path(tempfile.mkdtemp())
    path = directory / "VERSION"
    path.write_text(text)
    return path


class PickActionVersionTest(unittest.TestCase):
    def test_a_published_version_is_used_as_it_is(self) -> None:
        gh = FakeGh({"v0.6.0": False})
        got = pick.pick(version_file("0.6.0 # release-me: version\n"), gh)
        self.assertEqual(got, "0.6.0")
        self.assertEqual(len(gh.calls), 1)

    def test_a_version_without_a_release_falls_back_to_the_newest_published(
        self,
    ) -> None:
        gh = FakeGh({}, newest="v0.6.0")
        self.assertEqual(pick.pick(version_file("0.7.0\n"), gh), "0.6.0")

    def test_a_draft_is_not_published(self) -> None:
        gh = FakeGh({"v0.7.0": True}, newest="v0.6.0")
        self.assertEqual(pick.pick(version_file("0.7.0\n"), gh), "0.6.0")

    def test_the_newest_listing_skips_drafts_and_pre_releases(self) -> None:
        gh = FakeGh({})
        pick.pick(version_file("0.7.0\n"), gh)
        listing = next(
            call for call in gh.calls if call[:3] == ["gh", "release", "list"]
        )
        self.assertIn("--exclude-drafts", listing)
        self.assertIn("--exclude-pre-releases", listing)

    def test_another_failure_of_gh_stops_the_job(self) -> None:
        def broken(args: Sequence[str]) -> subprocess.CompletedProcess[str]:
            return subprocess.CompletedProcess(args, 1, "", "HTTP 502")

        with self.assertRaises(pick.PickError):
            pick.pick(version_file("0.7.0\n"), broken)

    def test_an_empty_version_file_is_an_error(self) -> None:
        with self.assertRaises(pick.PickError):
            pick.file_version("  \n")

    def test_main_writes_the_output_line(self) -> None:
        path = version_file("0.7.0\n")
        output = path.parent / "output"
        original = pick.run
        pick.run = FakeGh({}, newest="v0.6.0")  # type: ignore[assignment]
        try:
            status = pick.main([str(path)], {"GITHUB_OUTPUT": str(output)})
        finally:
            pick.run = original
        self.assertEqual(status, 0)
        self.assertEqual(output.read_text(), "version=0.6.0\n")


if __name__ == "__main__":
    unittest.main()
