# Copyright 2026 Simon Ostendorf
# SPDX-License-Identifier: Apache-2.0
"""Tests of scripts/affected_checks.py, and of the map and the workflow of this repository."""

import ast
import contextlib
import io
import json
import os
import re
import subprocess
import sys
import tempfile
import unittest
import unittest.mock
from pathlib import Path

ROOT = Path(__file__).resolve().parent.parent
sys.path.insert(0, str(ROOT / "scripts"))

import affected_checks
from isolated_git import ISOLATED


def setUpModule() -> None:
    unittest.enterModuleContext(unittest.mock.patch.dict(os.environ, ISOLATED))


CHECKS = {
    "always": ["Taskfile.yaml"],
    "lint": ["**/*.py"],
    "docs": ["docs/**"],
    "site": ["**", "!docs/**", "!*.md"],
}


class Glob(unittest.TestCase):
    def test_a_double_star_crosses_directories(self):
        self.assertTrue(affected_checks.matches("a/b/c.py", ["**/*.py"]))
        self.assertTrue(affected_checks.matches("c.py", ["**/*.py"]))

    def test_a_single_star_stays_in_one_directory(self):
        self.assertTrue(affected_checks.matches("docs/a.md", ["docs/*.md"]))
        self.assertFalse(affected_checks.matches("docs/x/a.md", ["docs/*.md"]))

    def test_a_negative_glob_takes_a_file_out(self):
        self.assertFalse(affected_checks.matches("docs/a.md", ["**", "!docs/**"]))
        self.assertTrue(affected_checks.matches("src/a.go", ["**", "!docs/**"]))

    def test_a_dot_is_not_a_wildcard(self):
        self.assertFalse(affected_checks.matches("aXpy", ["a.py"]))


class Affected(unittest.TestCase):
    def test_no_changed_list_means_every_check(self):
        self.assertEqual(
            affected_checks.affected(CHECKS, None), ["docs", "lint", "site"]
        )

    def test_only_the_matching_checks(self):
        self.assertEqual(
            affected_checks.affected(CHECKS, ["scripts/a.py"]), ["lint", "site"]
        )
        self.assertEqual(affected_checks.affected(CHECKS, ["docs/a.md"]), ["docs"])

    def test_an_always_path_means_every_check(self):
        self.assertEqual(
            affected_checks.affected(CHECKS, ["Taskfile.yaml"]),
            ["docs", "lint", "site"],
        )

    def test_no_changed_file_means_no_check(self):
        self.assertEqual(affected_checks.affected(CHECKS, []), [])


class Main(unittest.TestCase):
    def setUp(self):
        # The step of the CI job that runs the tests has an output file of its own.
        patcher = unittest.mock.patch.dict(os.environ)
        patcher.start()
        self.addCleanup(patcher.stop)
        os.environ.pop("GITHUB_OUTPUT", None)

    def write_map(self, root: Path, name: str, data: object) -> None:
        directory = root / ".github"
        directory.mkdir(exist_ok=True)
        (directory / name).write_text(json.dumps(data), encoding="utf-8")

    def test_map_files_are_merged(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            self.write_map(root, "affected-checks.json", {"a": ["x"]})
            self.write_map(root, "affected-checks.extra.json", {"a": ["y"], "b": ["z"]})
            merged = affected_checks.load_map(root)
            self.assertEqual(sorted(merged["a"]), ["x", "y"])
            self.assertEqual(merged["b"], ["z"])

    def test_a_broken_map_is_an_error(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            self.write_map(root, "affected-checks.json", ["x"])
            with self.assertRaises(affected_checks.MapError):
                affected_checks.load_map(root)

    def test_a_push_runs_every_check_and_writes_the_output(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            self.write_map(root, "affected-checks.json", {"b": ["x"], "a": ["y"]})
            output = root / "output"
            out = io.StringIO()
            with (
                contextlib.redirect_stdout(out),
                unittest.mock.patch.dict(os.environ, {"GITHUB_OUTPUT": str(output)}),
            ):
                code = affected_checks.main(["--event", "push"], root)
            self.assertEqual(code, 0)
            self.assertEqual(json.loads(out.getvalue()), ["a", "b"])
            self.assertEqual(output.read_text(encoding="utf-8"), 'checks=["a", "b"]\n')

    def test_a_pull_request_reads_the_changed_files_from_git(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            self.write_map(
                root, "affected-checks.json", {"py": ["**/*.py"], "md": ["**/*.md"]}
            )
            git = ["git", "-c", "user.name=a", "-c", "user.email=a@example.com"]
            for command in (
                ["init", "-b", "main"],
                ["add", "-A"],
                ["commit", "-m", "base"],
            ):
                subprocess.run(
                    [*git, *command], cwd=root, check=True, capture_output=True
                )
            (root / "a.py").write_text("x = 1\n", encoding="utf-8")
            for command in (
                ["add", "-A"],
                ["commit", "-m", "change"],
            ):
                subprocess.run(
                    [*git, *command], cwd=root, check=True, capture_output=True
                )
            out = io.StringIO()
            with contextlib.redirect_stdout(out):
                code = affected_checks.main(
                    ["--base", "HEAD~1", "--head", "HEAD"], root
                )
            self.assertEqual(code, 0)
            self.assertEqual(json.loads(out.getvalue()), ["py"])

    def test_a_moved_file_affects_the_checks_of_both_places(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            self.write_map(root, "affected-checks.json", {"a": ["a/**"], "b": ["b/**"]})
            (root / "a").mkdir()
            (root / "b").mkdir()
            (root / "a" / "file").write_text("one\ntwo\nthree\n", encoding="utf-8")
            git = ["git", "-c", "user.name=a", "-c", "user.email=a@example.com"]

            def run(*command: str) -> None:
                subprocess.run(
                    [*git, *command], cwd=root, check=True, capture_output=True
                )

            run("init", "-b", "main")
            run("add", "-A")
            run("commit", "-m", "base")
            run("mv", "a/file", "b/file")
            run("commit", "-m", "move")
            out = io.StringIO()
            with contextlib.redirect_stdout(out):
                code = affected_checks.main(
                    ["--base", "HEAD~1", "--head", "HEAD"], root
                )
            self.assertEqual(code, 0)
            self.assertEqual(json.loads(out.getvalue()), ["a", "b"])

    def test_only_the_release_pull_request_of_this_repository_runs_every_check(self):
        cases = (
            # head branch, head repository, repository, event, every check
            ("release-me/main", "o/r", "o/r", "pull_request", True),
            ("release-me/main", "fork/r", "o/r", "pull_request", False),
            ("release-me/main", "", "o/r", "pull_request", False),
            ("release-me/main", "", "", "pull_request", False),
            ("release-me/other", "o/r", "o/r", "pull_request", False),
            ("feat/x", "o/r", "o/r", "pull_request", False),
        )
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            self.write_map(root, "affected-checks.json", {"a": ["a"], "b": ["b"]})
            for head_ref, head_repository, repository, event, every in cases:
                with (
                    self.subTest(
                        ref=head_ref, head=head_repository, repository=repository
                    ),
                    # git cannot say here, so the changed files come from a fake.
                    unittest.mock.patch.object(
                        affected_checks, "changed_files", return_value=["a"]
                    ),
                    contextlib.redirect_stdout(io.StringIO()) as out,
                    contextlib.redirect_stderr(io.StringIO()),
                ):
                    code = affected_checks.main(
                        [
                            "--event",
                            event,
                            "--base",
                            "abc",
                            "--repository",
                            repository,
                            f"--head-ref={head_ref}",
                            f"--head-repository={head_repository}",
                        ],
                        root,
                    )
                    self.assertEqual(code, 0)
                    self.assertEqual(
                        json.loads(out.getvalue()), ["a", "b"] if every else ["a"]
                    )

    def test_wrong_usage_is_two(self):
        with contextlib.redirect_stderr(io.StringIO()):
            self.assertEqual(affected_checks.main(["--nope"]), 2)


class Repository(unittest.TestCase):
    """The map and the workflow of this repository."""

    @classmethod
    def setUpClass(cls):
        cls.checks = affected_checks.load_map(ROOT)
        cls.names = sorted(
            name for name in cls.checks if name != affected_checks.ALWAYS
        )
        result = subprocess.run(
            ["git", "ls-files", "-z"],
            cwd=ROOT,
            check=True,
            capture_output=True,
            text=True,
        )
        cls.tracked = [path for path in result.stdout.split("\0") if path]

    def affected(self, path: str) -> list[str]:
        return affected_checks.affected(self.checks, [path])

    def missed(self, check: str, paths) -> list[str]:
        """The paths that the check does not run for."""
        return sorted(path for path in paths if check not in self.affected(path))

    def jobs(self) -> dict[str, list[str]]:
        """The lines of every job of the workflow. The standard library has no YAML."""
        text = (ROOT / ".github" / "workflows" / "checks.yaml").read_text(
            encoding="utf-8"
        )
        jobs: dict[str, list[str]] = {}
        lines: list[str] | None = None
        for line in text.split("\njobs:\n", 1)[1].splitlines():
            header = re.match(r"  ([\w-]+):\s*$", line)
            if header:
                lines = jobs.setdefault(header.group(1), [])
            elif lines is not None:
                lines.append(line)
        return jobs

    def test_every_macos_job_has_an_entry_and_every_entry_a_macos_job(self):
        macos = sorted(
            name
            for name, lines in self.jobs().items()
            if any(re.match(r"    runs-on:.*macos", line) for line in lines)
        )
        self.assertEqual(macos, self.names)

    def test_only_the_macos_jobs_wait_and_run_when_listed_or_when_the_list_is_missing(
        self,
    ):
        for name, lines in self.jobs().items():
            with self.subTest(job=name):
                if name not in self.names:
                    waits = [
                        n for n in lines if re.match(r"    needs:.*\baffected\b", n)
                    ]
                    self.assertEqual(waits, [])
                    continue
                condition = [
                    "    needs: affected",
                    "    if: >-",
                    "      ${{ !cancelled() && (needs.affected.result != 'success' ||",
                    f"      contains(fromJSON(needs.affected.outputs.checks), '{name}')) }}}}",
                ]
                keys = [
                    i for i, n in enumerate(lines) if re.match(r"    (needs|if):", n)
                ]
                self.assertEqual(len(keys), 2)
                self.assertEqual(lines[keys[0] : keys[0] + 4], condition)
                # The condition ends there.
                self.assertRegex(lines[keys[0] + 4], r"^    [\w-]+:")

    def test_the_job_affected_passes_the_branch_of_the_pull_request(self):
        # Without it the release pull request would skip checks, seen only at a release.
        lines = [line.strip() for line in self.jobs()["affected"]]
        run = " ".join(lines)
        for argument, variable, value in (
            ("--head-ref", "HEAD_REF", "ref"),
            ("--head-repository", "HEAD_REPOSITORY", "repo.full_name"),
        ):
            with self.subTest(argument=argument):
                self.assertIn(f'{argument}="${variable}"', run)
                expression = f"${{{{ github.event.pull_request.head.{value} }}}}"
                self.assertIn(f"{variable}: {expression}", lines)

    def test_every_glob_matches_a_file(self):
        for name, patterns in self.checks.items():
            for pattern in patterns:
                with self.subTest(check=name, glob=pattern):
                    regex = affected_checks.glob_regex(pattern.removeprefix("!"))
                    self.assertTrue(any(regex.match(path) for path in self.tracked))

    def built(self, *arguments: str) -> list[str]:
        """The tracked files in the folders that `go list` on macOS says a build reads."""
        result = subprocess.run(
            ["go", "list", "-e", "-deps", "-json=Dir", *arguments],
            cwd=ROOT,
            env={**os.environ, "GOOS": "darwin", "GOPROXY": "off"},
            check=True,
            capture_output=True,
            text=True,
        )
        decoder, text, folders = json.JSONDecoder(), result.stdout.strip(), set()
        while text:
            package, end = decoder.raw_decode(text)
            directory = Path(package.get("Dir") or os.devnull)
            if directory.is_relative_to(ROOT):
                folders.add(directory.relative_to(ROOT).as_posix())
            text = text[end:].lstrip()
        return [
            path for path in self.tracked if Path(path).parent.as_posix() in folders
        ]

    def test_the_go_packages_of_the_macos_checks_affect_them(self):
        builds = {
            "go-test-macos": ["-test", "./..."],
            "smoke-macos": ["./cmd/release-me"],
        }
        for check, arguments in builds.items():
            with self.subTest(check=check):
                files = self.built(*arguments)
                self.assertIn("cmd/release-me/main.go", files)
                self.assertEqual(self.missed(check, files), [])

    def test_the_files_go_tests_read_by_relative_path_affect_the_macos_tests(self):
        tracked = set(self.tracked)
        read = set()
        for test in (path for path in self.tracked if path.endswith("_test.go")):
            text = (ROOT / test).read_text(encoding="utf-8")
            for literal in re.findall(r'"(\.\./[^"\\\n]*)"|`(\.\./[^`\n]*)`', text):
                path = os.path.normpath(Path(test).parent / "".join(literal))
                read.update({Path(path).as_posix()} & tracked)
        self.assertIn("ci/gitlab-ci.yaml", read)
        self.assertEqual(self.missed("go-test-macos", read), [])

    def imported(self, script: str) -> set[str]:
        """The script and every script of scripts/ that it imports, directly or not."""
        found: set[str] = set()
        todo = [script]
        while todo:
            path = todo.pop()
            if path in found:
                continue
            found.add(path)
            for node in ast.walk(ast.parse((ROOT / path).read_text(encoding="utf-8"))):
                if isinstance(node, ast.Import):
                    modules = [alias.name for alias in node.names]
                elif isinstance(node, ast.ImportFrom) and node.module:
                    modules = [node.module]
                else:
                    continue
                todo += [
                    f"scripts/{m}.py"
                    for m in modules
                    if f"scripts/{m}.py" in self.tracked
                ]
        return found

    def test_the_python_scripts_of_the_macos_checks_affect_them(self):
        scripts = {
            "smoke-macos": "scripts/check_smoke.py",
            "action-run-release-macos": "scripts/pick_action_version.py",
        }
        self.assertIn(
            "scripts/isolated_git.py", self.imported("scripts/check_smoke.py")
        )
        for check, script in scripts.items():
            with self.subTest(check=check):
                self.assertEqual(self.missed(check, self.imported(script)), [])

    def test_the_files_release_me_writes_affect_the_run_of_the_released_binary(self):
        text = (ROOT / "release-me.yaml").read_text(encoding="utf-8")
        block = re.search(r"^files:\n((?:[ \t]+.*\n)+)", text, re.MULTILINE)
        paths = re.findall(r"^\s*- path:\s*(\S+)", block[1], re.MULTILINE)
        self.assertIn("VERSION", paths)
        self.assertEqual(self.missed("action-run-release-macos", paths), [])

    def test_each_page_read_by_the_cli_tests_runs_only_go_test_on_macos(self) -> None:
        pages = (
            "01.getting-started/3.first-release.md",
            "02.guides/8.release-a-monorepo.md",
            "04.reference/1.configuration.md",
            "04.reference/2.commands.md",
        )
        for root in ("docs", "docs/de"):
            for page in pages:
                path = f"{root}/{page}"
                with self.subTest(path=path):
                    self.assertIn(path, self.tracked)
                    self.assertEqual(self.affected(path), ["go-test-macos"])

    def test_a_changed_file_runs_the_macos_checks_that_can_see_it(self):
        go = ["go-test-macos", "smoke-macos"]
        samples = {
            "README.md": [],
            "docs/02.guides/6.verify-a-release.md": [],
            "action/action.yaml": ["action-run-release-macos"],
            "internal/cli/integration_test.go": go,
            "Taskfile.yaml": go,
            ".github/workflows/checks.yaml": self.names,
        }
        for path, expected in samples.items():
            with self.subTest(path=path):
                self.assertIn(path, self.tracked)
                self.assertEqual(self.affected(path), expected)


if __name__ == "__main__":
    unittest.main()
