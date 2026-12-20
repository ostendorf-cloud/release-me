# Copyright 2026 Simon Ostendorf
# SPDX-License-Identifier: Apache-2.0
"""Tests of scripts/publish_release_assets.py.

A fake runner stands in for git, goreleaser and gh. It logs every call and, like
the real tools, creates the worktree directory and the files goreleaser writes, so
the tests run offline and never touch a real repository or release.
"""

from __future__ import annotations

import contextlib
import io
import subprocess
import sys
import tempfile
import unittest
from collections.abc import Mapping, Sequence
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parent.parent / "scripts"))

import publish_release_assets as publish


class FakeTools:
    """Logs the calls of the script and answers them from the name of the tag."""

    def __init__(self) -> None:
        self.calls: list[list[str]] = []
        self.worktrees: list[str] = []

    def __call__(
        self,
        args: Sequence[str],
        *,
        cwd: str | None = None,
        env: Mapping[str, str] | None = None,
        capture: bool = False,
    ) -> subprocess.CompletedProcess[str]:
        args = list(args)
        self.calls.append(args)
        tool, rest = args[0], args[1:]
        if tool == "git" and rest[:2] == ["worktree", "add"]:
            directory = Path(rest[-2])
            directory.mkdir(parents=True, exist_ok=True)
            self.worktrees.append(str(directory))
        elif tool == "git" and rest[:2] == ["worktree", "remove"]:
            assert set(rest[2:-1]) <= {"--force"}, f"unknown flag in {rest}"
        elif tool == "goreleaser":
            tag = (env or {})["GORELEASER_CURRENT_TAG"]
            assert cwd is not None
            if "goreleaser-fails" in tag:
                raise subprocess.CalledProcessError(1, args)
            dist = Path(cwd) / "dist"
            dist.mkdir(exist_ok=True)
            (dist / "release-me_linux_amd64.tar.gz").write_text("a")
            (dist / "release-me_windows_amd64.zip").write_text("z")
            (dist / "release-me_1.0.0_checksums.txt").write_text("c")
            if "unsigned" not in tag:
                (dist / "release-me_1.0.0_checksums.txt.sigstore.json").write_text("s")
        elif tool == "gh" and rest[:2] == ["release", "view"]:
            tag = rest[2]
            if "view-fails" in tag:
                raise subprocess.CalledProcessError(1, args)
            answer = (
                "true" if "draft" in tag else "false" if "published" in tag else "maybe"
            )
            return subprocess.CompletedProcess(args, 0, stdout=answer + "\n")
        elif tool == "gh" and rest[:2] in (["release", "upload"], ["release", "edit"]):
            pass
        return subprocess.CompletedProcess(args, 0, stdout="")

    def names(self) -> list[str]:
        return [" ".join(call[:3]) for call in self.calls]


def run_script(
    tags: str, keep: Path | None = None, step: str = "attach"
) -> tuple[int, str, str, FakeTools]:
    tools = FakeTools()
    out, err = io.StringIO(), io.StringIO()
    original = publish.run
    publish.run = tools  # type: ignore[assignment]
    # The steps take their runner as a default argument, so call them with the fake.
    try:
        with contextlib.redirect_stdout(out), contextlib.redirect_stderr(err):
            try:
                if step == "attach":
                    publish.attach_all(tags, tools, keep)
                else:
                    publish.publish_all(tags, tools)
                status = 0
            except publish.PublishError as error:
                print(str(error), file=sys.stderr)
                status = 1
            except subprocess.CalledProcessError:
                status = 1
    finally:
        publish.run = original
    return status, out.getvalue(), err.getvalue(), tools


class PublishTest(unittest.TestCase):
    def test_nothing_released_makes_no_call_at_all(self) -> None:
        for tags in ("", "\n", "  \n"):
            with self.subTest(tags=tags):
                status, out, _, tools = run_script(tags)
                self.assertEqual(status, 0)
                self.assertEqual(tools.calls, [])
                self.assertIn("nothing released", out)

    def test_a_draft_release_is_built_and_attached_and_stays_a_draft(self) -> None:
        status, _, _, tools = run_script("v1.0.0-draft")
        self.assertEqual(status, 0)
        self.assertEqual(
            tools.names(),
            [
                "git fetch origin",
                "gh release view",
                "git worktree add",
                "goreleaser release --clean",
                "gh release upload",
                "git worktree remove",
            ],
        )
        upload = next(
            call for call in tools.calls if call[:3] == ["gh", "release", "upload"]
        )
        self.assertEqual(
            [Path(item).name for item in upload[4:-1]],
            [
                "release-me_linux_amd64.tar.gz",
                "release-me_windows_amd64.zip",
                "release-me_1.0.0_checksums.txt",
                "release-me_1.0.0_checksums.txt.sigstore.json",
            ],
        )
        self.assertEqual(upload[-1], "--clobber")
        self.assertNotIn("gh release edit", tools.names())
        self.assertFalse(any("--draft=false" in call for call in tools.calls))

    def test_a_release_without_a_signature_is_not_attached_or_published(self) -> None:
        status, _, err, tools = run_script("v1.0.0-draft-unsigned")
        self.assertEqual(status, 1)
        self.assertIn("no signature of the checksums", err)
        self.assertNotIn("gh release upload", tools.names())
        self.assertNotIn("gh release edit", tools.names())

    def test_the_archives_and_checksums_are_kept_for_the_attestation(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            status, _, _, _ = run_script("v1.0.0-draft", Path(tmp))
            kept = sorted(path.name for path in (Path(tmp) / "v1.0.0-draft").iterdir())
        self.assertEqual(status, 0)
        self.assertEqual(
            kept,
            [
                "release-me_1.0.0_checksums.txt",
                "release-me_linux_amd64.tar.gz",
                "release-me_windows_amd64.zip",
            ],
        )

    def test_a_tag_with_a_slash_keeps_its_files_in_one_directory(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            run_script("api/v1.0.0-draft", Path(tmp))
            self.assertEqual(
                [p.name for p in Path(tmp).iterdir()], ["api_v1.0.0-draft"]
            )

    def test_the_output_says_whether_files_are_left_to_attest(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            keep = Path(tmp) / "kept"
            output = Path(tmp) / "output"
            env = {"GITHUB_OUTPUT": str(output)}
            publish.write_attest_output(keep, env)
            run_script("v1.0.0-draft", keep)
            publish.write_attest_output(keep, env)
            publish.write_attest_output(None, env)
            lines = output.read_text().splitlines()
        self.assertEqual(lines, ["attest=false", "attest=true"])

    def test_an_already_published_release_is_left_alone(self) -> None:
        status, out, _, tools = run_script("v1.0.0-published")
        self.assertEqual(status, 0)
        self.assertEqual(tools.names(), ["git fetch origin", "gh release view"])
        self.assertIn("already published", out)

    def test_every_tag_of_a_multi_line_tags_is_handled_in_its_own_worktree(
        self,
    ) -> None:
        status, _, _, tools = run_script(
            "v1.0.0-draft\nv2.0.0-published\nv3.0.0-draft\n"
        )
        self.assertEqual(status, 0)
        self.assertEqual(len(tools.worktrees), 2)
        self.assertEqual(len(set(tools.worktrees)), 2)
        for directory in tools.worktrees:
            self.assertFalse(
                Path(directory).exists(), "the worktree directory is removed"
            )

    def test_a_release_that_cannot_be_read_stops_before_anything_is_built(self) -> None:
        status, _, err, tools = run_script("v1.0.0-view-fails")
        self.assertEqual(status, 1)
        self.assertIn("cannot read the release for v1.0.0-view-fails", err)
        self.assertEqual(tools.worktrees, [])
        self.assertNotIn("goreleaser", [call[0] for call in tools.calls])

    def test_an_unexpected_draft_value_stops_the_run(self) -> None:
        status, _, err, _ = run_script("v1.0.0")
        self.assertEqual(status, 1)
        self.assertIn("unexpected isDraft value for v1.0.0: maybe", err)

    def test_a_failed_build_still_removes_its_worktree_and_publishes_nothing(
        self,
    ) -> None:
        status, _, _, tools = run_script("v1.0.0-draft-goreleaser-fails")
        self.assertEqual(status, 1)
        self.assertEqual(len(tools.worktrees), 1)
        self.assertFalse(Path(tools.worktrees[0]).exists())
        self.assertEqual(tools.names()[-1], "git worktree remove")
        self.assertNotIn("gh release edit", " ".join(tools.names()))

    def test_a_later_tag_is_not_touched_after_an_earlier_one_failed(self) -> None:
        status, _, _, tools = run_script("v1.0.0-draft-goreleaser-fails\nv2.0.0-draft")
        self.assertEqual(status, 1)
        self.assertEqual(len(tools.worktrees), 1)


class PublishStepTest(unittest.TestCase):
    def test_a_draft_release_is_published(self) -> None:
        status, _, _, tools = run_script("v1.0.0-draft", step="publish")
        self.assertEqual(status, 0)
        self.assertEqual(tools.names(), ["gh release view", "gh release edit"])
        self.assertEqual(
            tools.calls[1], ["gh", "release", "edit", "v1.0.0-draft", "--draft=false"]
        )

    def test_an_already_published_release_is_not_touched(self) -> None:
        status, out, _, tools = run_script("v1.0.0-published", step="publish")
        self.assertEqual(status, 0)
        self.assertEqual(tools.names(), ["gh release view"])
        self.assertIn("already published", out)

    def test_every_tag_of_a_multi_line_tags_is_published(self) -> None:
        status, _, _, tools = run_script(
            "v1.0.0-draft\nv2.0.0-published\nv3.0.0-draft\n", step="publish"
        )
        self.assertEqual(status, 0)
        edited = [
            call[3] for call in tools.calls if call[:3] == ["gh", "release", "edit"]
        ]
        self.assertEqual(edited, ["v1.0.0-draft", "v3.0.0-draft"])

    def test_a_release_that_cannot_be_read_stops_before_any_publish(self) -> None:
        status, _, err, tools = run_script(
            "v1.0.0-draft\nv2.0.0-view-fails", step="publish"
        )
        self.assertEqual(status, 1)
        self.assertIn("cannot read the release for v2.0.0-view-fails", err)
        self.assertNotIn("gh release edit", tools.names())

    def test_nothing_released_makes_no_call_at_all(self) -> None:
        for tags in ("", "\n", "  \n"):
            with self.subTest(tags=tags):
                status, out, _, tools = run_script(tags, step="publish")
                self.assertEqual(status, 0)
                self.assertEqual(tools.calls, [])
                self.assertIn("nothing released", out)


class MainTest(unittest.TestCase):
    def test_a_missing_or_unknown_step_is_a_usage_error(self) -> None:
        for argv in ([], ["bogus"], ["attach", "publish"], ["--help"]):
            with self.subTest(argv=argv):
                err = io.StringIO()
                with contextlib.redirect_stderr(err):
                    self.assertEqual(publish.main(argv, {}), 2)
                self.assertIn("usage:", err.getvalue())

    def test_both_steps_read_tags_from_the_environment(self) -> None:
        for step in ("attach", "publish"):
            with self.subTest(step=step):
                with contextlib.redirect_stdout(io.StringIO()) as out:
                    self.assertEqual(publish.main([step], {"TAGS": ""}), 0)
                self.assertIn("nothing released", out.getvalue())


if __name__ == "__main__":
    unittest.main()
