# SPDX-License-Identifier: Apache-2.0
"""Tests of the publish steps of the sites, with every command replaced."""

import json
import os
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


AMD64_DIGEST = "sha256:" + "1" * 64
ARM64_DIGEST = "sha256:" + "2" * 64
ATTEST_AMD64 = "sha256:" + "3" * 64
ATTEST_ARM64 = "sha256:" + "4" * 64
PUBLISH_ENV = {"GITHUB_ACTIONS": "true", "GITHUB_WORKFLOW": "publish"}


def index(*, arm64: bool = True, arm64_attestation: bool = True) -> str:
    """An OCI index as `docker buildx imagetools inspect --raw` prints it."""

    def image(digest: str, architecture: str) -> dict[str, object]:
        return {
            "mediaType": "application/vnd.oci.image.manifest.v1+json",
            "digest": digest,
            "size": 1054,
            "platform": {"architecture": architecture, "os": "linux"},
        }

    def attestation(digest: str, of: str) -> dict[str, object]:
        return {
            "mediaType": "application/vnd.oci.image.manifest.v1+json",
            "digest": digest,
            "size": 840,
            "annotations": {
                "vnd.docker.reference.digest": of,
                "vnd.docker.reference.type": "attestation-manifest",
            },
            "platform": {"architecture": "unknown", "os": "unknown"},
        }

    manifests = [image(AMD64_DIGEST, "amd64"), attestation(ATTEST_AMD64, AMD64_DIGEST)]
    if arm64:
        manifests.append(image(ARM64_DIGEST, "arm64"))
        if arm64_attestation:
            manifests.append(attestation(ATTEST_ARM64, ARM64_DIGEST))
    return json.dumps(
        {
            "schemaVersion": 2,
            "mediaType": "application/vnd.oci.image.index.v1+json",
            "manifests": manifests,
        }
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

    def test_the_name_of_the_program_image_is_not_taken(self) -> None:
        for _, image in release.IMAGES.values():
            self.assertNotEqual(image, "release-me")

    def test_the_base_of_the_containerfile_is_not_overridden(self) -> None:
        for command in (
            release.build_command("docs", "1.2.3", REVISION, "Owner", "now"),
            release.platform_command(
                "docs", "linux/arm64", "1.2.3", REVISION, "Owner", "now", "m.json"
            ),
        ):
            self.assertFalse(any(part.startswith("BASE=") for part in command))

    def test_a_platform_build_has_one_platform_and_pushes_by_digest_without_a_tag(
        self,
    ) -> None:
        command = release.platform_command(
            "landing", "linux/arm64", "1.2.3", REVISION, "Owner", "now", "m.json"
        )
        self.assertEqual(command[command.index("--platform") + 1], "linux/arm64")
        self.assertNotIn("--tag", command)
        self.assertNotIn("--push", command)
        self.assertIn("mode=max", command)
        self.assertTrue(
            any(
                part.startswith("generator=docker/buildkit-syft-scanner")
                for part in command
            )
        )
        output = command[command.index("--output") + 1]
        self.assertEqual(
            output,
            "type=image,name=ghcr.io/owner/release-me-landing,"
            "push-by-digest=true,name-canonical=true,push=true",
        )

    def test_the_manifest_has_one_tag_and_no_latest(self) -> None:
        command = release.manifest_command(
            "ghcr.io/owner/release-me-landing", "1.2.3", [AMD64_DIGEST, ARM64_DIGEST]
        )
        self.assertEqual(
            command,
            [
                "docker", "buildx", "imagetools", "create",
                "--tag", "ghcr.io/owner/release-me-landing:1.2.3",
                f"ghcr.io/owner/release-me-landing@{AMD64_DIGEST}",
                f"ghcr.io/owner/release-me-landing@{ARM64_DIGEST}",
            ],
        )  # fmt: skip

    def test_a_platform_outside_the_list_has_no_digest_file(self) -> None:
        with self.assertRaises(ValueError):
            release.digest_file("landing", "linux/riscv64")
        self.assertEqual(
            release.digest_file("landing", "linux/arm64", Path("d")),
            Path("d/landing-arm64"),
        )


class Publish(unittest.TestCase):
    def setUp(self) -> None:
        self.directory = Path(tempfile.mkdtemp()) / "digests"

    def platform(self, run: Recorder, platform: str = "linux/arm64") -> None:
        release.release_image_platform(
            run, "landing", platform, TAG, "Owner", REVISION, NOW, self.directory
        )

    def manifest(self, run: Recorder, name: str = "landing") -> None:
        release.release_image_manifest(run, name, TAG, "Owner", REPO, self.directory)

    def write_digests(self) -> None:
        self.directory.mkdir(parents=True, exist_ok=True)
        (self.directory / "landing-amd64").write_text(AMD64_DIGEST)
        (self.directory / "landing-arm64").write_text(ARM64_DIGEST)

    def test_the_local_image_step_only_builds(self) -> None:
        run = Recorder()
        release.release_image(run, "landing", TAG, "Owner", REVISION, NOW)
        self.assertEqual(len(run.commands), 1)
        self.assertEqual(run.commands[0][:3], ["docker", "buildx", "build"])

    def test_a_platform_build_writes_the_digest_of_its_platform(self) -> None:
        metadata = json.dumps({"containerimage.digest": ARM64_DIGEST})
        recorder = Recorder()

        def run(
            command: Sequence[str], env: Mapping[str, str] | None, stdin: str | None
        ) -> str:
            recorder.commands.append(list(command))
            text = " ".join(command)
            if text.startswith("docker buildx imagetools inspect"):
                raise subprocess.CalledProcessError(
                    1, list(command), output="manifest unknown"
                )
            if text.startswith("docker buildx build"):
                Path(command[command.index("--metadata-file") + 1]).write_text(metadata)
            return ""

        self.platform(run)  # type: ignore[arg-type]
        self.assertEqual(len(recorder.started("docker buildx build")), 1)
        self.assertEqual((self.directory / "landing-arm64").read_text(), ARM64_DIGEST)
        self.assertEqual(recorder.started("cosign"), [])

    def test_a_platform_build_of_a_published_version_builds_nothing(self) -> None:
        run = Recorder(answers={"docker buildx imagetools inspect": DIGEST})
        self.platform(run)
        self.assertEqual(run.started("docker buildx build"), [])
        self.assertEqual((self.directory / "landing-arm64").read_text(), "")

    def test_the_manifest_joins_both_digests_and_signs_the_index(self) -> None:
        self.write_digests()
        recorder = Recorder()
        published = {"count": 0}

        def run(
            command: Sequence[str], env: Mapping[str, str] | None, stdin: str | None
        ) -> str:
            recorder.commands.append(list(command))
            text = " ".join(command)
            if text.startswith("docker buildx imagetools inspect --raw"):
                return index()
            if text.startswith("docker buildx imagetools inspect"):
                published["count"] += 1
                if published["count"] == 1:
                    raise subprocess.CalledProcessError(
                        1, list(command), output="manifest unknown"
                    )
                return DIGEST
            if text.startswith("cosign verify"):
                raise subprocess.CalledProcessError(
                    1, list(command), output="no signatures found"
                )
            return ""

        self.manifest(run)  # type: ignore[arg-type]
        create = recorder.started("docker buildx imagetools create")
        self.assertEqual(len(create), 1)
        self.assertEqual(
            create[0],
            release.manifest_command(
                "ghcr.io/owner/release-me-landing",
                "1.2.3",
                [AMD64_DIGEST, ARM64_DIGEST],
            ),
        )
        self.assertNotIn("latest", " ".join(create[0]))
        self.assertEqual(
            recorder.started("cosign sign")[0],
            ["cosign", "sign", "--yes", f"ghcr.io/owner/release-me-landing@{DIGEST}"],
        )

    def test_the_manifest_refuses_an_empty_or_missing_digest_file(self) -> None:
        self.write_digests()
        (self.directory / "landing-arm64").write_text("")
        run = Recorder(fail={"docker buildx imagetools inspect": "manifest unknown"})
        with self.assertRaisesRegex(ValueError, "landing-arm64"):
            self.manifest(run)
        (self.directory / "landing-arm64").unlink()
        with self.assertRaisesRegex(ValueError, "landing-arm64"):
            self.manifest(run)
        self.assertEqual(run.started("docker buildx imagetools create"), [])

    def test_the_manifest_refuses_a_malformed_digest_file(self) -> None:
        self.write_digests()
        (self.directory / "landing-amd64").write_text("not a digest")
        run = Recorder(fail={"docker buildx imagetools inspect": "manifest unknown"})
        with self.assertRaisesRegex(ValueError, "landing-amd64"):
            self.manifest(run)

    def test_the_manifest_of_a_published_version_only_checks_and_signs(self) -> None:
        run = Recorder(
            answers={
                "docker buildx imagetools inspect --raw": index(),
                "docker buildx imagetools inspect": DIGEST,
            },
            fail={"cosign verify": "no signatures found"},
        )
        self.manifest(run)
        self.assertEqual(run.started("docker buildx imagetools create"), [])
        self.assertEqual(len(run.started("docker buildx imagetools inspect --raw")), 1)
        self.assertEqual(len(run.started("cosign sign")), 1)

    def test_the_manifest_of_a_signed_published_version_signs_nothing(self) -> None:
        run = Recorder(
            answers={
                "docker buildx imagetools inspect --raw": index(),
                "docker buildx imagetools inspect": DIGEST,
            }
        )
        self.manifest(run)
        self.assertEqual(run.started("cosign sign"), [])

    def test_a_published_index_that_lacks_a_platform_is_not_signed(self) -> None:
        run = Recorder(
            answers={
                "docker buildx imagetools inspect --raw": index(arm64=False),
                "docker buildx imagetools inspect": DIGEST,
            },
            fail={"cosign verify": "no signatures found"},
        )
        with self.assertRaises(ValueError):
            self.manifest(run)
        self.assertEqual(run.started("cosign sign"), [])

    def test_the_signature_is_verified_against_the_publish_workflow_at_the_tag(
        self,
    ) -> None:
        run = Recorder(
            answers={
                "docker buildx imagetools inspect --raw": index(),
                "docker buildx imagetools inspect": DIGEST,
            }
        )
        self.manifest(run, "docs")
        verify = run.started("cosign verify")[0]
        self.assertEqual(
            verify[verify.index("--certificate-identity") + 1],
            "https://github.com/Owner/release-me/.github/workflows/publish.yaml@refs/tags/v1.2.3",
        )

    def test_an_index_with_both_platforms_and_their_attestations_passes(self) -> None:
        run = Recorder(answers={"docker buildx imagetools inspect --raw": index()})
        release.check_index(run, "ghcr.io/owner/release-me-docs", "1.2.3")
        self.assertEqual(
            run.commands[0],
            [
                "docker", "buildx", "imagetools", "inspect", "--raw",
                "ghcr.io/owner/release-me-docs:1.2.3",
            ],
        )  # fmt: skip

    def test_an_index_without_arm64_fails_and_names_it(self) -> None:
        run = Recorder(
            answers={"docker buildx imagetools inspect --raw": index(arm64=False)}
        )
        with self.assertRaisesRegex(
            ValueError, r"release-me-docs:1\.2\.3 is missing linux/arm64"
        ):
            release.check_index(run, "ghcr.io/owner/release-me-docs", "1.2.3")

    def test_an_index_without_an_attestation_fails_and_names_it(self) -> None:
        run = Recorder(
            answers={
                "docker buildx imagetools inspect --raw": index(arm64_attestation=False)
            }
        )
        with self.assertRaisesRegex(ValueError, "attestation of linux/arm64"):
            release.check_index(run, "ghcr.io/owner/release-me-docs", "1.2.3")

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

    def test_the_image_steps_of_the_workflow_refuse_to_run_outside_it(self) -> None:
        for argv in (
            ["image-platform", "docs", "linux/arm64"],
            ["image-manifest", "docs"],
        ):
            with self.subTest(argv=argv):
                self.assertEqual(self.call(argv, {}), 1)
                self.assertEqual(
                    self.call(
                        argv, {"GITHUB_ACTIONS": "true", "GITHUB_WORKFLOW": "checks"}
                    ),
                    1,
                )

    def test_publishing_the_image_is_refused_even_in_the_workflow(self) -> None:
        self.assertEqual(self.call(["--publish", "image", "docs"], PUBLISH_ENV), 1)

    def test_a_platform_outside_the_list_is_refused_by_the_parser(self) -> None:
        with self.assertRaises(SystemExit):
            self.call(["image-platform", "docs", "linux/riscv64"], PUBLISH_ENV)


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
