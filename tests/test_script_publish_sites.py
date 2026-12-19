# SPDX-License-Identifier: Apache-2.0
"""Tests of the publish steps of the sites, with every command replaced."""

import json
import subprocess
import sys
import tempfile
import unittest
from collections.abc import Mapping, Sequence
from datetime import UTC, datetime
from pathlib import Path

ROOT = Path(__file__).resolve().parent.parent
sys.path.insert(0, str(ROOT / "scripts"))

import publish_sites as release

DIGEST = "sha256:" + "a" * 64
REVISION = "b" * 40
NOW = datetime(2026, 12, 18, 12, 0, 0, tzinfo=UTC)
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

    def test_publishing_needs_the_publish_workflow(self) -> None:
        with self.assertRaises(ValueError):
            release.require_workflow({})
        with self.assertRaises(ValueError):
            release.require_workflow(
                {"GITHUB_ACTIONS": "true", "GITHUB_WORKFLOW": "checks"}
            )
        release.require_workflow(
            {"GITHUB_ACTIONS": "true", "GITHUB_WORKFLOW": "publish"}
        )

    def test_the_signer_identity_names_the_publish_workflow_at_the_tag(self) -> None:
        self.assertEqual(
            release.signer_identity(REPO, TAG),
            "https://github.com/Owner/release-me/.github/workflows/publish.yaml@refs/tags/v1.2.3",
        )
        with self.assertRaises(ValueError):
            release.signer_identity("not a repository", TAG)
        with self.assertRaises(ValueError):
            release.signer_identity(REPO, "main")


class Build(unittest.TestCase):
    def test_the_image_has_one_tag_and_no_latest(self) -> None:
        command = release.build_command(
            "landing", "1.2.3", REVISION, "Owner", "now", "m.json", True
        )
        tags = [command[i + 1] for i, part in enumerate(command) if part == "--tag"]
        self.assertEqual(tags, ["ghcr.io/owner/release-me-landing:1.2.3"])

    def test_the_docs_image_has_its_own_name_and_containerfile(self) -> None:
        command = release.build_command(
            "docs", "1.2.3", REVISION, "Owner", "now", "m.json", True
        )
        self.assertIn("ghcr.io/owner/release-me-docs:1.2.3", command)
        self.assertIn("build/docs/Containerfile", command)

    def test_the_name_of_the_program_image_is_not_taken(self) -> None:
        for _, image in release.IMAGES.values():
            self.assertNotEqual(image, "release-me")

    def test_the_base_of_the_containerfile_is_not_overridden(self) -> None:
        command = release.build_command(
            "docs", "1.2.3", REVISION, "Owner", "now", "m.json", True
        )
        self.assertFalse(any(part.startswith("BASE=") for part in command))

    def test_a_publish_build_pushes_with_sbom_and_provenance(self) -> None:
        command = release.build_command(
            "landing", "1.2.3", REVISION, "Owner", "now", "m.json", True
        )
        self.assertIn("--push", command)
        self.assertIn("mode=max", command)
        self.assertTrue(
            any(
                part.startswith("generator=docker/buildkit-syft-scanner")
                for part in command
            )
        )
        self.assertIn("linux/amd64,linux/arm64", command)

    def test_a_build_without_publish_pushes_nothing(self) -> None:
        command = release.build_command(
            "landing", "1.2.3", REVISION, "Owner", "now", "", False
        )
        for part in ("--push", "--sbom", "--provenance"):
            self.assertNotIn(part, command)


class Publish(unittest.TestCase):
    def test_without_publish_only_a_build_runs(self) -> None:
        run = Recorder()
        release.release_image(run, "landing", TAG, "Owner", REPO, REVISION, False, NOW)
        self.assertEqual(len(run.commands), 1)
        self.assertEqual(run.commands[0][:3], ["docker", "buildx", "build"])

    def test_a_new_version_is_built_pushed_and_signed(self) -> None:
        metadata = json.dumps({"containerimage.digest": DIGEST})

        def run(
            command: Sequence[str], env: Mapping[str, str] | None, stdin: str | None
        ) -> str:
            recorder.commands.append(list(command))
            text = " ".join(command)
            if text.startswith("docker buildx imagetools inspect"):
                raise subprocess.CalledProcessError(
                    1, list(command), output="manifest unknown"
                )
            if text.startswith("cosign verify"):
                raise subprocess.CalledProcessError(
                    1, list(command), output="no signatures found"
                )
            if text.startswith("docker buildx build"):
                Path(command[command.index("--metadata-file") + 1]).write_text(metadata)
            return ""

        recorder = Recorder()
        release.release_image(run, "landing", TAG, "Owner", REPO, REVISION, True, NOW)
        self.assertEqual(len(recorder.started("docker buildx build")), 1)
        self.assertEqual(
            recorder.started("cosign sign")[0],
            ["cosign", "sign", "--yes", f"ghcr.io/owner/release-me-landing@{DIGEST}"],
        )

    def test_a_published_version_is_never_built_again(self) -> None:
        run = Recorder(answers={"docker buildx imagetools inspect": DIGEST})
        release.release_image(run, "landing", TAG, "Owner", REPO, REVISION, True, NOW)
        self.assertEqual(run.started("docker buildx build"), [])
        self.assertEqual(len(run.started("cosign verify")), 1)
        self.assertEqual(run.started("cosign sign"), [])

    def test_the_signature_is_verified_against_the_publish_workflow_at_the_tag(
        self,
    ) -> None:
        run = Recorder(answers={"docker buildx imagetools inspect": DIGEST})
        release.release_image(run, "docs", TAG, "Owner", REPO, REVISION, True, NOW)
        verify = run.started("cosign verify")[0]
        self.assertEqual(
            verify[verify.index("--certificate-identity") + 1],
            "https://github.com/Owner/release-me/.github/workflows/publish.yaml@refs/tags/v1.2.3",
        )

    def test_an_unsigned_published_version_is_signed(self) -> None:
        run = Recorder(
            answers={"docker buildx imagetools inspect": DIGEST},
            fail={"cosign verify": "no signatures found"},
        )
        release.release_image(run, "docs", TAG, "Owner", REPO, REVISION, True, NOW)
        self.assertEqual(len(run.started("cosign sign")), 1)

    def test_a_denied_answer_for_an_existing_package_is_an_error(self) -> None:
        run = Recorder(fail={"docker buildx imagetools inspect": "denied"})
        with self.assertRaises(subprocess.CalledProcessError):
            release.published_digest(run, "Owner", "release-me-docs", "1.2.3")

    def test_a_denied_answer_for_a_package_that_does_not_exist_is_absent(self) -> None:
        run = Recorder(
            fail={
                "docker buildx imagetools inspect": "denied",
                "gh api": "HTTP 404: Not Found",
            }
        )
        self.assertIsNone(
            release.published_digest(run, "Owner", "release-me-docs", "1.2.3")
        )

    def test_another_signature_error_stops_the_run(self) -> None:
        run = Recorder(fail={"cosign verify": "the transparency log is down"})
        with self.assertRaises(subprocess.CalledProcessError):
            release.sign_if_missing(
                run, "ghcr.io/owner/release-me-docs", DIGEST, REPO, TAG
            )

    def test_the_metadata_needs_a_digest(self) -> None:
        self.assertEqual(
            release.digest_from_metadata(json.dumps({"containerimage.digest": DIGEST})),
            DIGEST,
        )
        with self.assertRaises(ValueError):
            release.digest_from_metadata("{}")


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
            fail={"helm pull": "not found", "cosign verify": "no signatures found"},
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
            {"helm pull": "not found", "cosign verify": "no signatures found"},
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
        run = FailingPushes(99, {}, {"helm pull": "not found"})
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

    def test_a_published_chart_is_never_pushed_again(self) -> None:
        run = Recorder(answers={"helm pull": f"Digest: {DIGEST}"})
        release.release_chart(
            run, TAG, "Owner", REPO, True, chart_file=self.chart_file(CHART)
        )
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


if __name__ == "__main__":
    unittest.main()
