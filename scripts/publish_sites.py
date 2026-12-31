# SPDX-License-Identifier: Apache-2.0
"""Build local images and package the Helm chart for a release.

The image build uses QEMU locally and pushes nothing. The release workflow
publishes the images through the shared native build workflow.

The chart must match RELEASE_TAG. GitHub Actions publishes the chart in the
publish workflow on the release tag. A chart already in GHCR is reused if signed by that workflow.
An unsigned chart is signed only if it matches the package built in this run
apart from file timestamps.

Usage:
    python scripts/publish_sites.py image docs|landing|release-me
    python scripts/publish_sites.py [--publish] chart
    python scripts/publish_sites.py verify
"""

from __future__ import annotations

import argparse
import gzip
import hashlib
import io
import json
import os
import re
import subprocess
import sys
import tarfile
import tempfile
import time
import zlib
from collections.abc import Callable, Mapping, Sequence
from datetime import UTC, datetime
from pathlib import Path
from urllib.parse import quote

REGISTRY = "ghcr.io"
CHART_NAME = "release-me"
CHART_FILE = (
    Path(__file__).resolve().parent.parent / "charts" / CHART_NAME / "Chart.yaml"
)
# The images: the Containerfile and the name in the registry.
IMAGES = {
    "release-me": ("build/release-me/Containerfile", "release-me"),
    "docs": ("build/docs/Containerfile", "release-me-docs"),
    "landing": ("build/landing/Containerfile", "release-me-landing"),
}
IMAGE_PLATFORMS = ("linux/amd64", "linux/arm64")
WORKFLOW = "publish"
OIDC_ISSUER = "https://token.actions.githubusercontent.com"
TAG_PATTERN = re.compile(r"v(\d+\.\d+\.\d+(?:-[0-9A-Za-z.-]+)?)")
DIGEST_PATTERN = re.compile(r"sha256:[0-9a-f]{64}\b")
# What a registry or a tool says about something that is not there. Any other error stops the run.
# buildx and helm print the reference with its tag before "not found", gh prints "HTTP 404". A bare
# "not found" or 404 is not enough: a missing program or the tag 1.2.404 would match.
NOT_FOUND = re.compile(
    rf"{re.escape(REGISTRY)}/[\w./-]+:[\w.-]+: not found"
    r"|manifest unknown|name unknown|no such manifest|\bHTTP 404\b",
    re.IGNORECASE,
)
# ghcr answers like this for a package that does not exist yet, and for one it refuses.
DENIED = re.compile(r"\bdenied\b|\bunauthorized\b|\b40[13]\b", re.IGNORECASE)
NO_SIGNATURE = re.compile(r"no signatures found|no matching signatures", re.IGNORECASE)
# The first push of a chart creates its package, and the registry can answer "not found" for the
# manifest it has just received. The next try finds the package. Every try starts with a lookup,
# so a chart that arrived is never pushed again.
CHART_PUSH_ATTEMPTS = 3
CHART_PUSH_WAIT_SECONDS = 15

Runner = Callable[[Sequence[str], Mapping[str, str] | None, str | None], str]


class Missing(Exception):
    """A lookup found nothing."""


def version_from_tag(tag: str) -> str:
    """Returns the version of a release tag, without the v. Refuses anything else."""
    match = TAG_PATTERN.fullmatch(tag)
    if not match:
        raise ValueError(f"{tag!r} is not a release tag like v1.2.3")
    return match.group(1)


def registry_path(owner: str, *parts: str) -> str:
    """The lower case registry path below an owner."""
    if not owner:
        raise ValueError("the registry owner is empty")
    return "/".join([REGISTRY, owner.lower(), *parts]).lower()


def require_workflow(env: Mapping[str, str]) -> None:
    """Publishing happens in the publish workflow of GitHub Actions and nowhere else."""
    if env.get("GITHUB_ACTIONS") != "true" or env.get("GITHUB_WORKFLOW") != WORKFLOW:
        raise ValueError(
            f"this step runs only in the workflow {WORKFLOW!r} of GitHub Actions"
        )


def signer_identity(repository: str, tag: str) -> str:
    """The identity in the certificate of a signature made by the publish workflow.

    The workflow runs on the event `release`, so its ref is the tag.
    """
    if not re.fullmatch(r"[\w.-]+/[\w.-]+", repository):
        raise ValueError(f"{repository!r} is not a repository like owner/name")
    version_from_tag(tag)
    return f"https://github.com/{repository}/.github/workflows/{WORKFLOW}.yaml@refs/tags/{tag}"


def build_command(
    name: str, version: str, revision: str, owner: str, created: str
) -> list[str]:
    """The local build of one image for all platforms. It pushes nothing."""
    containerfile, image = IMAGES[name]
    reference = registry_path(owner, image)
    return [
        "docker", "buildx", "build",
        "--platform", ",".join(IMAGE_PLATFORMS),
        "--file", containerfile,
        "--build-arg", f"VERSION={version}",
        "--build-arg", f"REVISION={revision}",
        "--label", f"org.opencontainers.image.created={created}",
        "--tag", f"{reference}:{version}",
        ".",
    ]  # fmt: skip


def package_exists(run: Runner, owner: str, package: str) -> bool:
    """Whether the registry has this package at all, asked of the GitHub API."""
    path = f"orgs/{owner.lower()}/packages/container/{quote(package, safe='')}"
    try:
        run(["gh", "api", path, "--silent"], None, None)
    except subprocess.CalledProcessError as error:
        if NOT_FOUND.search(error.output or ""):
            return False
        raise
    return True


def lookup(
    run: Runner,
    command: Sequence[str],
    package_exists_check: Callable[[], bool] | None = None,
    env: Mapping[str, str] | None = None,
) -> str:
    """Runs a lookup. Only "not found" raises Missing. Any other error stops the run.

    The registry answers "denied" for a package that does not exist yet. That counts as absent
    only when the GitHub API confirms that the package does not exist. A denied answer for a
    package that exists is an error. A push cannot tell: the registry overwrites a tag silently,
    so trying the push first could replace a published version.
    """
    try:
        return run(command, env, None)
    except subprocess.CalledProcessError as error:
        output = error.output or ""
        if NOT_FOUND.search(output):
            raise Missing from error
        if (
            DENIED.search(output)
            and package_exists_check
            and not package_exists_check()
        ):
            raise Missing from error
        raise


def is_signed(run: Runner, target: str, repository: str, tag: str) -> bool:
    """Whether the publish workflow already signed this digest."""
    command = [
        "cosign", "verify",
        "--certificate-identity", signer_identity(repository, tag),
        "--certificate-oidc-issuer", OIDC_ISSUER,
        target,
    ]  # fmt: skip
    try:
        run(command, None, None)
    except subprocess.CalledProcessError as error:
        if NO_SIGNATURE.search(error.output or ""):
            return False
        raise
    return True


def not_built_here(reference: str, version: str, digest: str) -> ValueError:
    """The stop for a published version that nothing proves to be of this release."""
    return ValueError(
        f"{reference}:{version} is in the registry as {digest}, has no signature of this "
        "release and differs from this run's build. Cut a new patch release"
    )


def tar_stream(package: bytes) -> bytes:
    """The decompressed tar stream of a chart package."""
    try:
        return gzip.decompress(package)
    except (EOFError, OSError, zlib.error) as error:
        raise ValueError(f"the chart package cannot be read: {error}") from error


def header_offsets(stream: bytes) -> list[int]:
    """Where the headers of the tar stream of the package of this run start. Refuses a name
    that occurs twice and anything that is not a regular file."""
    names: set[str] = set()
    offsets: list[int] = []
    try:
        with tarfile.open(fileobj=io.BytesIO(stream), mode="r:") as tar:
            for member in tar.getmembers():
                if not member.isreg() or member.name in names:
                    raise ValueError(
                        f"the chart package holds {member.name!r} twice or not as a file"
                    )
                names.add(member.name)
                # A long name has an extended header before the header of the file.
                offsets += {member.offset, member.offset_data - tarfile.BLOCKSIZE}
    except tarfile.TarError as error:
        raise ValueError(f"the chart package cannot be read: {error}") from error
    return offsets


def without_times(stream: bytes, offsets: Sequence[int]) -> bytes:
    """The tar stream with the file time and the checksum of each header set to zero."""
    masked = bytearray(stream)
    for offset in offsets:
        masked[offset + 136 : offset + 156] = bytes(20)
    return bytes(masked)


def is_built_chart(
    run: Runner, reference: str, digest: str, pulled: Path, package: Path
) -> bool:
    """Whether the published chart is the package of this run. The manifest must have the
    pulled file as its only layer. Two packages of one chart differ in the file times, so the
    tar streams are compared byte for byte without them. The published archive is never
    parsed: Helm reads tar with other code, which can find files where `tarfile` sees none."""
    inspect = ["docker", "buildx", "imagetools", "inspect", "--raw"]
    manifest = json.loads(run([*inspect, f"{reference}@{digest}"], None, None))
    published = pulled.read_bytes()
    layer = f"sha256:{hashlib.sha256(published).hexdigest()}"
    if [entry.get("digest") for entry in manifest.get("layers") or []] != [layer]:
        return False
    built = tar_stream(package.read_bytes())
    offsets = header_offsets(built)
    found = tar_stream(published)
    return len(found) == len(built) and without_times(found, offsets) == without_times(
        built, offsets
    )


def last_digest(output: str) -> str:
    """The last digest a command printed."""
    found = DIGEST_PATTERN.findall(output)
    if not found:
        raise ValueError("the command printed no digest")
    return found[-1]


def release_image(
    run: Runner,
    name: str,
    tag: str,
    owner: str,
    revision: str,
    now: datetime,
) -> None:
    """The local build of all platforms. It pushes and signs nothing."""
    version = version_from_tag(tag)
    created = now.strftime("%Y-%m-%dT%H:%M:%SZ")
    run(build_command(name, version, revision, owner, created), None, None)


def chart_versions(text: str) -> tuple[str, str]:
    """The `version` and the `appVersion` of a Chart.yaml."""
    version = re.search(r"^version:\s*[\"']?([^\s\"']+)", text, re.MULTILINE)
    app_version = re.search(r"^appVersion:\s*[\"']?([^\s\"']+)", text, re.MULTILINE)
    if not version or not app_version:
        raise ValueError("Chart.yaml has no version or no appVersion")
    return version.group(1), app_version.group(1)


def check_chart_versions(text: str, version: str) -> None:
    """The tag and both versions of the chart must agree. Nothing is overwritten to make them."""
    chart_version, app_version = chart_versions(text)
    if chart_version != version or app_version != version:
        raise ValueError(
            f"the tag is {version}, Chart.yaml has version {chart_version} "
            f"and appVersion {app_version}"
        )


def verify_chart(tag: str, chart_file: Path = CHART_FILE) -> None:
    """Before anything is pushed: the version and the appVersion of the chart are the tag's."""
    check_chart_versions(chart_file.read_text(), version_from_tag(tag))


def release_chart(
    run: Runner,
    tag: str,
    owner: str,
    repository: str,
    publish: bool,
    dist: Path | None = None,
    chart_file: Path = CHART_FILE,
    sleep: Callable[[float], None] = time.sleep,
) -> None:
    """Packages the chart and with publish pushes it as OCI and signs its digest. A version that
    is in the registry is not pushed again. Without a signature of this release it is signed
    only when it is this package apart from the file times, otherwise the step stops."""
    version = version_from_tag(tag)
    check_chart_versions(chart_file.read_text(), version)
    dist = dist or chart_file.parent.parent.parent / "dist"
    dist.mkdir(parents=True, exist_ok=True)
    run(
        ["helm", "package", str(chart_file.parent), "--destination", str(dist)],
        None,
        None,
    )
    if not publish:
        return
    reference = registry_path(owner, "charts", CHART_NAME)
    env = {"HELM_REGISTRY_CONFIG": str(Path.home() / ".docker" / "config.json")}
    package = str(dist / f"{CHART_NAME}-{version}.tgz")
    for attempt in range(1, CHART_PUSH_ATTEMPTS + 1):
        with tempfile.TemporaryDirectory() as tmp:
            pull = [
                "helm",
                "pull",
                f"oci://{reference}",
                "--version",
                version,
                "--destination",
                tmp,
            ]
            try:
                output = lookup(
                    run,
                    pull,
                    lambda: package_exists(run, owner, f"charts/{CHART_NAME}"),
                    env,
                )
            except Missing:
                pass
            else:
                digest = last_digest(output)
                if is_signed(run, f"{reference}@{digest}", repository, tag):
                    return
                pulled = Path(tmp) / f"{CHART_NAME}-{version}.tgz"
                if not is_built_chart(run, reference, digest, pulled, Path(package)):
                    raise not_built_here(reference, version, digest)
                break
        try:
            output = run(
                ["helm", "push", package, f"oci://{registry_path(owner, 'charts')}"],
                env,
                None,
            )
            digest = last_digest(output)
            break
        except subprocess.CalledProcessError:
            if attempt == CHART_PUSH_ATTEMPTS:
                raise
            sleep(CHART_PUSH_WAIT_SECONDS)
    run(["cosign", "sign", "--yes", f"{reference}@{digest}"], None, None)


def subprocess_runner(
    command: Sequence[str],
    env: Mapping[str, str] | None = None,
    stdin: str | None = None,
) -> str:
    """Runs a command, lets its output through and returns it. A failure keeps the output.

    The log gets a final newline where the output has none, so that the next line, for example a
    `::warning::` annotation, starts on its own. The returned text is unchanged."""
    merged = {**os.environ, **(env or {})}
    result = subprocess.run(
        list(command),
        check=False,
        env=merged,
        input=stdin,
        text=True,
        stdout=subprocess.PIPE,
        stderr=subprocess.STDOUT,
    )
    end = "" if not result.stdout or result.stdout.endswith("\n") else "\n"
    print(result.stdout, end=end)
    if result.returncode != 0:
        raise subprocess.CalledProcessError(
            result.returncode, list(command), output=result.stdout
        )
    return result.stdout


def git_revision(run: Runner) -> str:
    """The full hash of the commit that is checked out."""
    revision = run(["git", "rev-parse", "HEAD"], None, None).strip()
    if not re.fullmatch(r"[0-9a-f]{40}", revision):
        raise ValueError("git gave no commit hash")
    return revision


def main(argv: list[str]) -> int:
    parser = argparse.ArgumentParser(description=(__doc__ or "").splitlines()[0])
    parser.add_argument("--publish", action="store_true", help="push and sign")
    sub = parser.add_subparsers(dest="step", required=True)
    image = sub.add_parser("image")
    image.add_argument("name", choices=sorted(IMAGES))
    sub.add_parser("chart")
    sub.add_parser("verify")
    args = parser.parse_args(argv[1:])

    env = os.environ
    tag = env.get("RELEASE_TAG", "")
    run = subprocess_runner
    try:
        if args.publish:
            if args.step != "chart":
                raise ValueError("--publish requires the chart command")
            require_workflow(env)
        owner = env.get("REPO_OWNER", "")
        if args.step == "image":
            release_image(
                run, args.name, tag, owner, git_revision(run), datetime.now(UTC)
            )
        elif args.step == "verify":
            verify_chart(tag)
        else:
            release_chart(
                run,
                tag,
                env.get("REPO_OWNER", ""),
                env.get("GITHUB_REPOSITORY", ""),
                args.publish,
            )
    except (ValueError, subprocess.CalledProcessError) as error:
        print(f"publish sites: {error}", file=sys.stderr)
        return 1
    return 0


if __name__ == "__main__":
    sys.exit(main(sys.argv))
