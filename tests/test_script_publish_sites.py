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
from datetime import UTC, datetime
from pathlib import Path
from unittest import mock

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
CHART_NOT_FOUND = (
    'Error: failed to perform "FetchReference" on source: '
    "ghcr.io/owner/charts/release-me:1.2.3: not found"
)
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

    def test_the_three_images_have_their_own_names(self) -> None:
        names = [image for _, image in release.IMAGES.values()]
        self.assertEqual(len(set(names)), 3)
        self.assertEqual(
            release.IMAGES[release.PROGRAM],
            ("build/release-me/Containerfile", "release-me"),
        )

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


# Lookups that succeed without exactly one digest.
UNCLEAR = {
    "nothing": "",
    "no digest": "WARNING: no digest here\n",
    "two digests": f"{DIGEST}\n{DIGEST}\n",
    "a digest that is too short": DIGEST[:-1] + "\n",
    "a digest that is too long": DIGEST + "a\n",
}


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

    def test_a_lookup_without_exactly_one_digest_is_an_error(self) -> None:
        for case, output in UNCLEAR.items():
            run = Recorder(answers={"docker buildx imagetools inspect": output})
            with (
                self.subTest(case=case),
                self.assertRaisesRegex(ValueError, "exactly one digest"),
            ):
                release.published_digest(run, "Owner", "release-me-docs", "1.2.3")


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

    def test_an_unclear_lookup_of_the_version_builds_and_tags_nothing(self) -> None:
        self.write_digests()
        for step in (self.platform, self.manifest):
            for case, output in UNCLEAR.items():
                run = Recorder(answers={"docker buildx imagetools inspect": output})
                with self.subTest(step=step.__name__, case=case):
                    with self.assertRaisesRegex(ValueError, "exactly one digest"):
                        step(run)
                    self.assertEqual(len(run.commands), 1)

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
            if text.startswith("docker buildx imagetools create --dry-run"):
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
        create = recorder.started("docker buildx imagetools create --tag")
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
        self.write_digests()
        run = Recorder(
            answers={
                "docker buildx imagetools inspect --raw": index(),
                "docker buildx imagetools create --dry-run": index(),
                "docker buildx imagetools inspect": DIGEST,
            },
            fail={"cosign verify": "no signatures found"},
        )
        self.manifest(run)
        self.assertEqual(run.started("docker buildx imagetools create --tag"), [])
        # The comparison with this run's digests and the check of the platforms.
        raw = run.started("docker buildx imagetools inspect --raw")
        self.assertEqual(
            [command[-1] for command in raw],
            [f"ghcr.io/owner/release-me-landing@{DIGEST}"] * 2,
        )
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
        self.write_digests()
        run = Recorder(
            answers={
                "docker buildx imagetools inspect --raw": index(arm64=False),
                "docker buildx imagetools create --dry-run": index(arm64=False),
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
        release.check_index(run, "ghcr.io/owner/release-me-docs", "1.2.3", DIGEST)
        self.assertEqual(
            run.commands[0],
            [
                "docker", "buildx", "imagetools", "inspect", "--raw",
                f"ghcr.io/owner/release-me-docs@{DIGEST}",
            ],
        )  # fmt: skip

    def test_an_index_without_arm64_fails_and_names_it(self) -> None:
        run = Recorder(
            answers={"docker buildx imagetools inspect --raw": index(arm64=False)}
        )
        with self.assertRaisesRegex(
            ValueError, r"release-me-docs:1\.2\.3 is missing linux/arm64"
        ):
            release.check_index(run, "ghcr.io/owner/release-me-docs", "1.2.3", DIGEST)

    def test_an_index_without_an_attestation_fails_and_names_it(self) -> None:
        run = Recorder(
            answers={
                "docker buildx imagetools inspect --raw": index(arm64_attestation=False)
            }
        )
        with self.assertRaisesRegex(ValueError, "attestation of linux/arm64"):
            release.check_index(run, "ghcr.io/owner/release-me-docs", "1.2.3", DIGEST)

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
            release.is_signed(run, f"ghcr.io/owner/release-me-docs@{DIGEST}", REPO, TAG)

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

    def test_the_steps_of_the_program_image_refuse_to_run_outside_the_workflow(
        self,
    ) -> None:
        for argv in (
            ["image-platform", "release-me", "linux/arm64"],
            ["image-manifest", "release-me"],
        ):
            with self.subTest(argv=argv):
                self.assertEqual(self.call(argv, {}), 1)
                self.assertEqual(
                    self.call(
                        argv, {"GITHUB_ACTIONS": "true", "GITHUB_WORKFLOW": "checks"}
                    ),
                    1,
                )

    def test_only_the_program_image_gets_the_run_url_as_builder(self) -> None:
        env = {
            **PUBLISH_ENV,
            "GITHUB_SERVER_URL": "https://github.com",
            "GITHUB_REPOSITORY": "Owner/release-me",
            "GITHUB_RUN_ID": "7",
            "GITHUB_RUN_ATTEMPT": "2",
        }
        for name, builder_id in (("release-me", RUN_URL), ("docs", "")):
            with (
                self.subTest(name=name),
                mock.patch.object(release, "git_revision", return_value=REVISION),
                mock.patch.object(release, "release_image_platform") as step,
            ):
                self.assertEqual(
                    self.call(["image-platform", name, "linux/arm64"], env), 0
                )
                self.assertEqual(step.call_args.kwargs["builder_id"], builder_id)

    def test_publishing_the_image_is_refused_even_in_the_workflow(self) -> None:
        self.assertEqual(self.call(["--publish", "image", "docs"], PUBLISH_ENV), 1)

    def test_a_platform_outside_the_list_is_refused_by_the_parser(self) -> None:
        with self.assertRaises(SystemExit):
            self.call(["image-platform", "docs", "linux/riscv64"], PUBLISH_ENV)


PROGRAM_REFERENCE = "ghcr.io/owner/release-me"
OLD_DIGEST = "sha256:" + "c" * 64
RUN_URL = "https://github.com/Owner/release-me/actions/runs/7/attempts/2"


class Registry(Recorder):
    """A registry and the releases of the repository. `tags` maps a tag to its digest, and
    creating a tag adds it. Signing adds the signature that `cosign verify` asks for.
    `built` is the index that a dry run makes of the digests of this run, by default the one
    in the registry."""

    def __init__(
        self,
        tags: dict[str, str] | None = None,
        releases: Sequence[str] = (TAG,),
        raw: str | None = None,
        signed: bool = False,
        signing_works: bool = True,
        latest_after_create: str = DIGEST,
        built: str | None = None,
    ) -> None:
        super().__init__()
        self.tags = dict(tags or {})
        self.releases = releases
        self.raw = raw or index()
        self.signed = signed
        self.signing_works = signing_works
        self.latest_after_create = latest_after_create
        self.built = built or self.raw

    def __call__(
        self, command: Sequence[str], env: Mapping[str, str] | None, stdin: str | None
    ) -> str:
        self.commands.append(list(command))
        text = " ".join(command)
        if text.startswith("docker buildx imagetools inspect --raw"):
            return self.raw
        if text.startswith("docker buildx imagetools inspect"):
            tag = command[4].rsplit(":", 1)[1]
            if tag not in self.tags:
                raise subprocess.CalledProcessError(
                    1, list(command), output="manifest unknown"
                )
            return self.tags[tag]
        if text.startswith("docker buildx imagetools create --dry-run"):
            return self.built
        if text.startswith("docker buildx imagetools create"):
            tag = command[command.index("--tag") + 1].rsplit(":", 1)[1]
            self.tags[tag] = self.latest_after_create if tag == "latest" else DIGEST
        if text.startswith("gh api --paginate"):
            return "".join(f"{tag}\n" for tag in self.releases)
        if text.startswith("cosign sign"):
            self.signed = self.signing_works
        if text.startswith("cosign verify") and not self.signed:
            raise subprocess.CalledProcessError(
                1, list(command), output="no signatures found"
            )
        return ""

    def steps(self) -> list[str]:
        """The commands that write or check, in their order."""
        names = []
        for command in self.commands:
            text = " ".join(command)
            if text.startswith("docker buildx imagetools create --tag"):
                tag = command[command.index("--tag") + 1].rsplit(":", 1)[1]
                names.append(f"create {tag}")
            elif text.startswith("docker buildx imagetools inspect --raw"):
                names.append("check")
            elif command[0] == "cosign":
                names.append(command[1])
        return names


class ProgramImage(unittest.TestCase):
    def setUp(self) -> None:
        self.directory = Path(tempfile.mkdtemp()) / "digests"
        self.directory.mkdir(parents=True)
        (self.directory / "release-me-amd64").write_text(AMD64_DIGEST)
        (self.directory / "release-me-arm64").write_text(ARM64_DIGEST)

    def manifest(self, run: Recorder, tag: str = TAG) -> str:
        output = io.StringIO()
        with contextlib.redirect_stdout(output):
            release.release_image_manifest(
                run, release.PROGRAM, tag, "Owner", REPO, self.directory
            )
        return output.getvalue()

    def test_a_platform_build_has_the_build_args_the_builder_and_no_tag(self) -> None:
        command = release.platform_command(
            release.PROGRAM,
            "linux/arm64",
            "1.2.3",
            REVISION,
            "Owner",
            "now",
            "m.json",
            RUN_URL,
        )
        self.assertIn("VERSION=1.2.3", command)
        self.assertIn(f"REVISION={REVISION}", command)
        self.assertEqual(
            command[command.index("--provenance") + 1],
            f"mode=max,builder-id={RUN_URL}",
        )
        self.assertNotIn("--tag", command)

    def test_a_platform_build_of_a_site_image_names_no_builder(self) -> None:
        command = release.platform_command(
            "docs", "linux/arm64", "1.2.3", REVISION, "Owner", "now", "m.json"
        )
        self.assertFalse(any("builder-id" in part for part in command))

    def test_a_platform_build_of_a_published_version_builds_nothing(self) -> None:
        run = Registry(tags={"1.2.3": DIGEST})
        release.release_image_platform(
            run,
            release.PROGRAM,
            "linux/amd64",
            TAG,
            "Owner",
            REVISION,
            NOW,
            self.directory,
        )
        self.assertEqual(run.started("docker buildx build"), [])
        self.assertEqual((self.directory / "release-me-amd64").read_text(), "")

    def test_a_new_version_is_created_checked_signed_verified_then_latest(
        self,
    ) -> None:
        run = Registry()
        self.manifest(run)
        # The first verify asks whether a signature is there, the second one proves it. The
        # first check compares the index with this run, the second one looks at its platforms.
        self.assertEqual(
            run.steps(),
            [
                "create 1.2.3",
                "verify",
                "check",
                "check",
                "sign",
                "verify",
                "create latest",
            ],
        )
        self.assertEqual(
            run.started("docker buildx imagetools create --tag")[1],
            [
                "docker", "buildx", "imagetools", "create",
                "--tag", f"{PROGRAM_REFERENCE}:latest",
                f"{PROGRAM_REFERENCE}@{DIGEST}",
            ],
        )  # fmt: skip

    def test_a_published_version_is_signed_only_when_the_signature_is_missing(
        self,
    ) -> None:
        for signed, signs in ((False, 1), (True, 0)):
            with self.subTest(signed=signed):
                run = Registry(tags={"1.2.3": DIGEST}, signed=signed)
                self.manifest(run)
                self.assertEqual(run.started("docker buildx build"), [])
                self.assertNotIn("create 1.2.3", run.steps())
                self.assertEqual(len(run.started("cosign sign")), signs)

    def test_a_signature_that_cannot_be_verified_keeps_latest(self) -> None:
        run = Registry(signing_works=False)
        with self.assertRaisesRegex(ValueError, "no signature after signing"):
            self.manifest(run)
        self.assertNotIn("create latest", run.steps())

    def test_latest_moves_only_to_the_newest_stable_release(self) -> None:
        cases = (
            ("latest is missing", TAG, None, [TAG], True),
            ("latest is on an older digest", TAG, OLD_DIGEST, [TAG, "v1.2.2"], True),
            ("latest is already right", TAG, DIGEST, [TAG], False),
            ("an older release", TAG, OLD_DIGEST, ["v1.3.0", TAG], False),
            ("a pre-release", "v1.3.0-rc.1", OLD_DIGEST, [TAG], False),
        )
        for case, tag, latest, releases, moves in cases:
            with self.subTest(case=case):
                tags = {tag.removeprefix("v"): DIGEST}
                if latest:
                    tags["latest"] = latest
                run = Registry(tags=tags, releases=releases, signed=True)
                self.manifest(run, tag)
                self.assertEqual("create latest" in run.steps(), moves)
                self.assertEqual(run.tags.get("latest"), DIGEST if moves else latest)

    def test_an_unclear_lookup_of_latest_does_not_move_it(self) -> None:
        for case, output in UNCLEAR.items():
            run = Registry(tags={"1.2.3": DIGEST, "latest": output}, signed=True)
            with self.subTest(case=case):
                with self.assertRaisesRegex(ValueError, "exactly one digest"):
                    self.manifest(run)
                self.assertNotIn("create latest", run.steps())

    def test_an_unclear_lookup_of_latest_after_the_create_fails(self) -> None:
        for case, output in UNCLEAR.items():
            run = Registry(latest_after_create=output)
            with (
                self.subTest(case=case),
                self.assertRaisesRegex(ValueError, "exactly one digest"),
            ):
                self.manifest(run)

    def test_latest_with_another_digest_after_the_create_fails(self) -> None:
        run = Registry(latest_after_create=OLD_DIGEST)
        with self.assertRaisesRegex(ValueError, "release-me:latest has the digest"):
            self.manifest(run)

    def test_the_newest_stable_tag_is_the_highest_version(self) -> None:
        cases = (
            (["v0.9.0", "v0.10.0", "v0.2.0"], "v0.10.0"),
            (["v1.0.0", "v2", "nightly", "action/v3.0.0", "v2.0.0-rc.1"], "v1.0.0"),
            (["v2.0.0-rc.1"], None),
            ([], None),
        )
        for tags, newest in cases:
            with self.subTest(tags=tags):
                run = Registry(releases=tags)
                self.assertEqual(release.newest_stable_tag(run, REPO), newest)
                command = run.commands[0]
                self.assertIn("repos/Owner/release-me/releases", command)
                self.assertIn(".draft or .prerelease", command[-1])

    def test_a_failed_request_for_the_releases_is_an_error(self) -> None:
        run = Recorder(fail={"gh api": "HTTP 502"})
        with self.assertRaises(subprocess.CalledProcessError):
            release.newest_stable_tag(run, REPO)

    def test_a_missing_attestation_of_a_published_version_is_a_warning(self) -> None:
        run = Registry(
            tags={"1.2.3": DIGEST}, raw=index(arm64_attestation=False), signed=True
        )
        output = self.manifest(run)
        self.assertIn(
            f"::warning::{PROGRAM_REFERENCE}:1.2.3 is missing "
            "the attestation of linux/arm64",
            output,
        )
        self.assertEqual(run.started("cosign sign"), [])
        self.assertIn("create latest", run.steps())

    def test_a_missing_attestation_of_a_new_index_fails(self) -> None:
        run = Registry(raw=index(arm64_attestation=False))
        with self.assertRaisesRegex(ValueError, "attestation of linux/arm64"):
            self.manifest(run)
        self.assertEqual(run.steps(), ["create 1.2.3", "verify", "check", "check"])

    def test_a_missing_platform_fails_without_a_signature(self) -> None:
        for tags in ({}, {"1.2.3": DIGEST}):
            with self.subTest(tags=tags):
                run = Registry(tags=tags, raw=index(arm64=False))
                with self.assertRaisesRegex(ValueError, "missing linux/arm64"):
                    self.manifest(run)
                self.assertEqual(run.started("cosign sign"), [])
                self.assertNotIn("create latest", run.steps())


# Another index than the one this run would create: it lacks an attestation.
FOREIGN_INDEX = index(arm64_attestation=False)


class UnsignedImage(unittest.TestCase):
    """A version that is in the registry without a signature of this release."""

    NAMES = ("landing", release.PROGRAM)

    def setUp(self) -> None:
        self.directory = Path(tempfile.mkdtemp()) / "digests"
        self.directory.mkdir(parents=True)

    def write_digests(self, name: str, arm64: str = ARM64_DIGEST) -> None:
        (self.directory / f"{name}-amd64").write_text(AMD64_DIGEST)
        (self.directory / f"{name}-arm64").write_text(arm64)

    def manifest(self, run: Recorder, name: str) -> None:
        with contextlib.redirect_stdout(io.StringIO()):
            release.release_image_manifest(
                run, name, TAG, "Owner", REPO, self.directory
            )

    def assert_stops(self, run: Registry, name: str) -> None:
        with self.assertRaisesRegex(ValueError, "Nothing was signed"):
            self.manifest(run, name)
        self.assertEqual(run.started("cosign sign"), [])
        self.assertNotIn("latest", run.tags)

    def test_another_index_than_this_run_builds_stops(self) -> None:
        for name in self.NAMES:
            with self.subTest(name=name):
                self.write_digests(name)
                run = Registry(tags={"1.2.3": DIGEST}, built=FOREIGN_INDEX)
                self.assert_stops(run, name)

    def test_empty_and_missing_digest_files_stop(self) -> None:
        for name in self.NAMES:
            with self.subTest(name=name, files="empty"):
                self.write_digests(name, arm64="")
                self.assert_stops(Registry(tags={"1.2.3": DIGEST}), name)
            with self.subTest(name=name, files="missing"):
                (self.directory / f"{name}-arm64").unlink()
                self.assert_stops(Registry(tags={"1.2.3": DIGEST}), name)

    def test_the_index_of_this_run_is_signed_by_digest_and_latest_moves(self) -> None:
        self.write_digests(release.PROGRAM)
        run = Registry(tags={"1.2.3": DIGEST})
        self.manifest(run, release.PROGRAM)
        self.assertEqual(
            run.started("cosign sign"),
            [["cosign", "sign", "--yes", f"{PROGRAM_REFERENCE}@{DIGEST}"]],
        )
        self.assertEqual(run.tags["latest"], DIGEST)
        self.assertEqual(
            run.started("docker buildx imagetools create --dry-run"),
            [
                [
                    "docker", "buildx", "imagetools", "create", "--dry-run",
                    f"{PROGRAM_REFERENCE}@{AMD64_DIGEST}",
                    f"{PROGRAM_REFERENCE}@{ARM64_DIGEST}",
                ]
            ],
        )  # fmt: skip

    def test_a_signed_version_needs_no_digest_files(self) -> None:
        for name in self.NAMES:
            with self.subTest(name=name):
                run = Registry(tags={"1.2.3": DIGEST}, signed=True)
                self.manifest(run, name)
                self.assertEqual(run.started("cosign sign"), [])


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
            layers.append({"digest": OLD_DIGEST})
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
