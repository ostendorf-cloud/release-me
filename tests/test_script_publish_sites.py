# SPDX-License-Identifier: Apache-2.0
"""Tests of the publish steps of the images and the chart, with every command replaced."""

import contextlib
import gzip
import hashlib
import io
import json
import os
import subprocess
import sys
import tarfile
import tempfile
import unittest
from collections.abc import Callable, Mapping, Sequence
from pathlib import Path

ROOT = Path(__file__).resolve().parent.parent
sys.path.insert(0, str(ROOT / "scripts"))

import publish_sites as release

DIGEST = "sha256:" + "a" * 64
OTHER_DIGEST = "sha256:" + "b" * 64
REVISION = "b" * 40
REPO = "Owner/release-me"
TAG = "v1.2.3"


class Recorder:
    """Records commands. A command that starts like a key of `fail` fails with its output.
    A command that starts like a key of `answers` returns that text."""

    def __init__(
        self, answers: dict[str, str] | None = None, fail: dict[str, str] | None = None
    ) -> None:
        self.commands: list[list[str]] = []
        self.answers = answers or {}
        self.fail = fail or {}

    def __call__(
        self, command: Sequence[str], env: Mapping[str, str] | None, stdin: str | None
    ) -> str:
        self.commands.append(list(command))
        text = " ".join(command)
        for prefix, output in self.fail.items():
            if text.startswith(prefix):
                raise subprocess.CalledProcessError(1, list(command), output=output)
        for prefix, output in self.answers.items():
            if text.startswith(prefix):
                return output
        return ""

    def started(self, prefix: str) -> list[list[str]]:
        return [c for c in self.commands if " ".join(c).startswith(prefix)]


class FailingPushes(Recorder):
    """A registry that refuses the first `count` pushes of a chart, as ghcr does for the first
    push of a new package. After a refused push the chart is still not there."""

    def __init__(
        self, count: int, answers: dict[str, str], fail: dict[str, str]
    ) -> None:
        super().__init__(answers, fail)
        self.refusals = count

    def __call__(
        self, command: Sequence[str], env: Mapping[str, str] | None, stdin: str | None
    ) -> str:
        if list(command)[:2] == ["helm", "push"] and self.refusals > 0:
            self.refusals -= 1
            self.commands.append(list(command))
            raise subprocess.CalledProcessError(
                1, list(command), output="Error: not found"
            )
        return super().__call__(command, env, stdin)


class Tags(unittest.TestCase):
    def test_a_release_tag_gives_its_version(self) -> None:
        self.assertEqual(release.version_from_tag("v1.2.3"), "1.2.3")
        self.assertEqual(release.version_from_tag("v1.2.3-rc.1"), "1.2.3-rc.1")

    def test_anything_else_is_refused(self) -> None:
        for tag in ("1.2.3", "v1.2", "latest", "v1.2.3; rm", ""):
            with self.subTest(tag=tag), self.assertRaises(ValueError):
                release.version_from_tag(tag)


CHART_NOT_FOUND = (
    'Error: failed to perform "FetchReference" on source: '
    "ghcr.io/owner/charts/release-me:1.2.3: not found"
)


class Build(unittest.TestCase):
    def test_the_local_build_covers_both_platforms_and_pushes_nothing(self) -> None:
        command = release.build_command("landing", "1.2.3", REVISION, "Owner", "now")
        self.assertIn("linux/amd64,linux/arm64", command)
        self.assertEqual(
            command[command.index("--tag") + 1],
            "ghcr.io/owner/release-me-landing:1.2.3",
        )
        for part in ("--push", "--sbom", "--output", "--provenance"):
            self.assertNotIn(part, command)

    def test_the_docs_image_has_its_own_name_and_containerfile(self) -> None:
        command = release.build_command("docs", "1.2.3", REVISION, "Owner", "now")
        self.assertIn("ghcr.io/owner/release-me-docs:1.2.3", command)
        self.assertIn("build/docs/Containerfile", command)

    def test_the_three_images_have_their_own_names(self) -> None:
        names = [image for _, image in release.IMAGES.values()]
        self.assertEqual(len(set(names)), 3)
        self.assertEqual(
            release.IMAGES["release-me"],
            ("build/release-me/Containerfile", "release-me"),
        )

    def test_the_base_of_the_containerfile_is_not_overridden(self) -> None:
        command = release.build_command("docs", "1.2.3", REVISION, "Owner", "now")
        self.assertFalse(any(part.startswith("BASE=") for part in command))


class Lookup(unittest.TestCase):
    def test_only_the_answer_of_the_registry_counts_as_absent(self) -> None:
        for output in (
            "ERROR: ghcr.io/owner/release-me-docs:1.2.3: not found",
            "ERROR: ghcr.io/owner/release-me:1.2.3-rc.1: not found",
            "ERROR: ghcr.io/owner/release-me:latest: not found",
            CHART_NOT_FOUND,
            "gh: Package not found. (HTTP 404)",
            "MANIFEST_UNKNOWN: manifest unknown",
            "name unknown",
        ):
            with self.subTest(output=output), self.assertRaises(release.Missing):
                release.lookup(Recorder(fail={"x": output}), ["x"])

    def test_any_other_error_stops_the_run(self) -> None:
        for output in (
            "connection refused",
            "sh: docker: not found",
            'exec: "docker-credential-x": executable file not found in $PATH',
            "ERROR: ghcr.io/owner/release-me:1.2.404: connection reset by peer",
            f"ERROR: ghcr.io/owner/release-me@{DIGEST}: not found",
        ):
            with (
                self.subTest(output=output),
                self.assertRaises(subprocess.CalledProcessError),
            ):
                release.lookup(Recorder(fail={"x": output}), ["x"])


class Main(unittest.TestCase):
    """The steps as the command line calls them, outside and inside the workflow."""

    def call(self, argv: list[str], env: dict[str, str]) -> int:
        previous = dict(os.environ)
        os.environ.clear()
        os.environ.update({"RELEASE_TAG": TAG, "REPO_OWNER": "Owner", **env})
        try:
            return release.main(["publish_sites.py", *argv])
        finally:
            os.environ.clear()
            os.environ.update(previous)

    def test_chart_publish_requires_the_original_protected_main_event(self) -> None:
        env = {
            "GITHUB_ACTIONS": "true",
            "GITHUB_EVENT_NAME": "push",
            "GITHUB_REPOSITORY": REPO,
            "GITHUB_WORKFLOW_REF": f"{REPO}/.github/workflows/release.yaml@refs/heads/main",
            "GITHUB_REF_PROTECTED": "true",
        }
        release.require_workflow(env)
        for key, value in (
            ("GITHUB_EVENT_NAME", "workflow_dispatch"),
            ("GITHUB_EVENT_NAME", "release"),
            ("GITHUB_REF_PROTECTED", "false"),
            (
                "GITHUB_WORKFLOW_REF",
                f"{REPO}/.github/workflows/release.yaml@refs/tags/{TAG}",
            ),
        ):
            with self.subTest(key=key, value=value):
                self.assertEqual(
                    self.call(["--publish", "chart"], {**env, key: value}), 1
                )


class SubprocessRunner(unittest.TestCase):
    def test_the_next_line_of_the_log_starts_on_its_own(self) -> None:
        for written in ("{}", "{}\n", ""):
            with self.subTest(written=written):
                command = [
                    sys.executable,
                    "-c",
                    f"import sys; sys.stdout.write({written!r})",
                ]
                log = io.StringIO()
                with contextlib.redirect_stdout(log):
                    returned = release.subprocess_runner(command)
                    print("::warning::next")
                self.assertEqual(returned, written)
                self.assertEqual(log.getvalue().splitlines()[-1], "::warning::next")


CHART = 'version: 1.2.3\nappVersion: "1.2.3"\n'


class Chart(unittest.TestCase):
    def chart_file(self, text: str) -> Path:
        directory = Path(tempfile.mkdtemp())
        path = directory / "charts" / "release-me" / "Chart.yaml"
        path.parent.mkdir(parents=True)
        path.write_text(text)
        return path

    def test_the_versions_of_the_chart_must_match_the_tag(self) -> None:
        release.check_chart_versions(CHART, "1.2.3")
        with self.assertRaises(ValueError):
            release.check_chart_versions(CHART, "1.2.4")

    def test_verify_passes_for_a_matching_chart_and_fails_for_another(self) -> None:
        release.verify_chart(TAG, self.chart_file(CHART))
        with self.assertRaises(ValueError):
            release.verify_chart(
                TAG, self.chart_file('version: 1.2.3\nappVersion: "1.2.2"\n')
            )
        with self.assertRaises(ValueError):
            release.verify_chart("main", self.chart_file(CHART))

    def test_without_publish_the_chart_is_only_packaged(self) -> None:
        run = Recorder()
        release.release_chart(
            run, TAG, "Owner", REPO, False, chart_file=self.chart_file(CHART)
        )
        self.assertEqual(len(run.commands), 1)
        self.assertEqual(run.commands[0][:2], ["helm", "package"])

    def test_a_new_chart_is_pushed_and_signed(self) -> None:
        run = Recorder(
            fail={"helm pull": CHART_NOT_FOUND, "cosign verify": "no signatures found"},
            answers={"helm push": f"Digest: {DIGEST}"},
        )
        release.release_chart(
            run, TAG, "Owner", REPO, True, chart_file=self.chart_file(CHART)
        )
        self.assertEqual(len(run.started("helm push")), 1)
        self.assertEqual(
            run.started("cosign sign")[0],
            ["cosign", "sign", "--yes", f"ghcr.io/owner/charts/release-me@{DIGEST}"],
        )

    def test_a_refused_first_push_is_tried_again_after_a_wait(self) -> None:
        run = FailingPushes(
            1,
            {"helm push": f"Digest: {DIGEST}"},
            {"helm pull": CHART_NOT_FOUND, "cosign verify": "no signatures found"},
        )
        sleeps: list[float] = []
        release.release_chart(
            run,
            TAG,
            "Owner",
            REPO,
            True,
            chart_file=self.chart_file(CHART),
            sleep=sleeps.append,
        )
        self.assertEqual(len(run.started("helm push")), 2)
        self.assertEqual(sleeps, [release.CHART_PUSH_WAIT_SECONDS])
        self.assertEqual(len(run.started("cosign sign")), 1)

    def test_a_push_that_is_refused_every_time_fails_the_run(self) -> None:
        run = FailingPushes(99, {}, {"helm pull": CHART_NOT_FOUND})
        with self.assertRaises(subprocess.CalledProcessError):
            release.release_chart(
                run,
                TAG,
                "Owner",
                REPO,
                True,
                chart_file=self.chart_file(CHART),
                sleep=lambda _seconds: None,
            )
        self.assertEqual(len(run.started("helm push")), release.CHART_PUSH_ATTEMPTS)
        self.assertEqual(run.started("cosign sign"), [])

    def test_a_chart_signed_on_main_is_reused_on_retry(self) -> None:
        run = Recorder(answers={"helm pull": f"Digest: {DIGEST}"})
        release.release_chart(
            run, TAG, "Owner", REPO, True, chart_file=self.chart_file(CHART)
        )
        verify = run.started("cosign verify")[0]
        self.assertIn(
            f"https://github.com/{REPO}/.github/workflows/release.yaml@refs/heads/main",
            verify,
        )
        self.assertEqual(run.started("cosign sign"), [])
        self.assertEqual(run.started("helm push"), [])

    def test_a_chart_that_does_not_match_the_tag_is_refused(self) -> None:
        with self.assertRaises(ValueError):
            release.release_chart(
                Recorder(),
                TAG,
                "Owner",
                REPO,
                False,
                chart_file=self.chart_file('version: 0.0.0\nappVersion: "0.0.0"\n'),
            )


CHART_FILES = (
    ("release-me/Chart.yaml", CHART.encode()),
    ("release-me/values.yaml", b"replicas: 1\n"),
)
CHART_REFERENCE = "ghcr.io/owner/charts/release-me"


def archive(
    files: Sequence[tuple[str, bytes]] = CHART_FILES,
    mtime: int = 0,
    link: str = "",
) -> bytes:
    """A chart package. `link` adds a symbolic link of that name."""
    buffer = io.BytesIO()
    with tarfile.open(fileobj=buffer, mode="w:gz") as tar:
        for name, data in files:
            member = tarfile.TarInfo(name)
            member.size = len(data)
            member.mtime = mtime
            tar.addfile(member, io.BytesIO(data))
        if link:
            member = tarfile.TarInfo(link)
            member.type = tarfile.SYMTYPE
            member.linkname = "/etc/passwd"
            tar.addfile(member)
    return buffer.getvalue()


def rewrite(package: bytes, change: Callable[[bytearray], None]) -> bytes:
    """The package with its tar stream changed."""
    stream = bytearray(gzip.decompress(package))
    change(stream)
    return gzip.compress(bytes(stream), mtime=0)


def hidden_file(package: bytes) -> bytes:
    """The package with one more file, behind an old style header with letters in `devmajor`.
    Python's tarfile ends its listing there without an error, Go's archive/tar reads on."""
    member = tarfile.TarInfo("release-me/templates/extra.yaml")
    data = b"kind: ConfigMap\n"
    member.size = len(data)
    header = bytearray(member.tobuf(tarfile.USTAR_FORMAT))
    header[257:265] = bytes(8)  # no ustar magic
    header[329:337] = b"letters\0"  # devmajor
    header[148:156] = b" " * 8
    header[148:156] = b"%06o\0 " % sum(header)
    with tarfile.open(fileobj=io.BytesIO(package), mode="r:gz") as tar:
        last = tar.getmembers()[-1]
    end = last.offset_data + (last.size + 511) // 512 * 512

    def insert(stream: bytearray) -> None:
        stream[end:end] = bytes(header) + data.ljust(512, b"\0")

    return rewrite(package, insert)


class ChartRegistry(Recorder):
    """A registry that already holds `published` as the unsigned chart. `helm package` writes
    the chart of this run, `helm pull` the published one."""

    def __init__(
        self, published: bytes, packaged: bytes, extra_layer: bool = False
    ) -> None:
        super().__init__(fail={"cosign verify": "no signatures found"})
        self.published = published
        self.packaged = packaged
        layers = [{"digest": "sha256:" + hashlib.sha256(published).hexdigest()}]
        if extra_layer:
            layers.append({"digest": OTHER_DIGEST})
        self.manifest = json.dumps({"schemaVersion": 2, "layers": layers})

    def __call__(
        self, command: Sequence[str], env: Mapping[str, str] | None, stdin: str | None
    ) -> str:
        output = super().__call__(command, env, stdin)
        if list(command)[:2] == ["helm", "package"]:
            target = Path(command[command.index("--destination") + 1])
            (target / "release-me-1.2.3.tgz").write_bytes(self.packaged)
        if list(command)[:2] == ["helm", "pull"]:
            target = Path(command[command.index("--destination") + 1])
            (target / "release-me-1.2.3.tgz").write_bytes(self.published)
            return f"Digest: {DIGEST}"
        if list(command)[:4] == ["docker", "buildx", "imagetools", "inspect"]:
            return self.manifest
        return output


class UnsignedChart(unittest.TestCase):
    def publish(self, run: Recorder) -> None:
        directory = Path(tempfile.mkdtemp())
        chart = directory / "charts" / "release-me" / "Chart.yaml"
        chart.parent.mkdir(parents=True)
        chart.write_text(CHART)
        release.release_chart(run, TAG, "Owner", REPO, True, chart_file=chart)

    def test_a_chart_this_run_did_not_package_stops(self) -> None:
        other = (CHART_FILES[0], ("release-me/values.yaml", b"replicas: 2\n"))
        twice = (*CHART_FILES, CHART_FILES[1])
        cases = (
            ("other content", ChartRegistry(archive(other), archive())),
            ("a second layer", ChartRegistry(archive(), archive(), extra_layer=True)),
            ("a duplicate name", ChartRegistry(archive(twice), archive(twice))),
            (
                "a link",
                ChartRegistry(
                    archive(link="release-me/link"), archive(link="release-me/link")
                ),
            ),
            ("no archive", ChartRegistry(b"not an archive", archive())),
            (
                "a file that tarfile does not list",
                ChartRegistry(hidden_file(archive()), archive()),
            ),
            ("a truncated archive", ChartRegistry(archive()[:-20], archive())),
            (
                "a damaged archive",
                ChartRegistry(archive()[:10] + b"\xff" * 20, archive()),
            ),
            (
                "bytes after the end",
                ChartRegistry(
                    rewrite(archive(), lambda s: s.extend(bytes(512))), archive()
                ),
            ),
        )
        for case, run in cases:
            with self.subTest(case=case):
                with self.assertRaises(ValueError):
                    self.publish(run)
                self.assertEqual(run.started("cosign sign"), [])
                self.assertEqual(run.started("helm push"), [])

    def test_the_same_content_with_other_file_times_is_signed_and_not_pushed(
        self,
    ) -> None:
        published, packaged = archive(mtime=1), archive(mtime=2)
        self.assertNotEqual(published, packaged)
        run = ChartRegistry(published, packaged)
        self.publish(run)
        self.assertEqual(run.started("helm push"), [])
        self.assertEqual(
            run.started("cosign sign"),
            [["cosign", "sign", "--yes", f"{CHART_REFERENCE}@{DIGEST}"]],
        )
        self.assertEqual(
            run.started("docker buildx imagetools inspect")[0][-1],
            f"{CHART_REFERENCE}@{DIGEST}",
        )

    def test_a_signed_chart_is_left_alone(self) -> None:
        run = ChartRegistry(b"not an archive", archive())
        run.fail = {}
        self.publish(run)
        self.assertEqual(run.started("cosign sign"), [])
        self.assertEqual(run.started("helm push"), [])


if __name__ == "__main__":
    unittest.main()
