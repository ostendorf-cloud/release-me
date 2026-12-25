# SPDX-License-Identifier: Apache-2.0
"""The publish steps of the images and the chart of a release: program, docs, landing and chart.

The publish workflow calls these steps through the tasks `release:image-platform`,
`release:image-manifest`, `release:site-image-platform`, `release:site-image-manifest` and
`release:chart`. The step `image` builds both platforms of an image locally with QEMU and pushes
nothing. The workflow publishes an image in two steps: the step `image-platform` builds one
platform on a native runner, pushes it by digest and writes the digest into a file, and the step
`image-manifest` joins the digests of both platforms into one index, tags it with the version,
checks it and signs it. Both refuse to run outside the workflow `publish` of GitHub Actions, as
does `--publish chart`.

The tag comes from RELEASE_TAG, for example `v1.2.3`. The registry owner comes
from REPO_OWNER and is written in lower case. The revision is the full commit
hash of the checkout. An image gets one tag, the version. The only tag that moves is `latest`
of the program image `release-me`: it is set to the digest of the newest stable release, after
the signature of that digest is verified.

The images of the sites start from the static-server base image that their Containerfiles pin by
digest.

A step completes what is missing and never overwrites a version. An image or a chart that is
already in the registry is reused when it has a signature of this release. Without one it is
signed only when it equals what this run built: an image index the one that the digests of this
run give, a chart the package of this run apart from the file times. Otherwise the step stops and signs
nothing.

Usage:
    python scripts/publish_sites.py image docs|landing|release-me
    python scripts/publish_sites.py image-platform docs|landing|release-me linux/amd64|linux/arm64
    python scripts/publish_sites.py image-manifest docs|landing|release-me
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
# One file per image and platform, like `landing-arm64`. The platform job writes it, the manifest
# job reads it.
DIGEST_DIR = Path(__file__).resolve().parent.parent / "dist" / "digests"
CHART_NAME = "release-me"
CHART_FILE = (
    Path(__file__).resolve().parent.parent / "charts" / CHART_NAME / "Chart.yaml"
)
# The image of the program. Unlike the site images it has the tag `latest`, and the workflow URL
# as the builder of its provenance.
PROGRAM = "release-me"
# The images: the Containerfile and the name in the registry.
IMAGES = {
    PROGRAM: ("build/release-me/Containerfile", "release-me"),
    "docs": ("build/docs/Containerfile", "release-me-docs"),
    "landing": ("build/landing/Containerfile", "release-me-landing"),
}
IMAGE_PLATFORMS = ("linux/amd64", "linux/arm64")
WORKFLOW = "publish"
# The scanner of the build writes one SBOM attestation per platform into the image index. The
# signature of the index covers them. The scanner is pinned like every other image.
SBOM_SCANNER = (
    "docker/buildkit-syft-scanner:1.9.0@sha256:"
    "e930c2697be77cb7271d316ecfa78768b5eac73de3b16018ed38eb0ea0b5a7cb"
)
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


def digest_file(name: str, platform: str, directory: Path = DIGEST_DIR) -> Path:
    """The file that holds the digest of one platform of an image, like `landing-arm64`."""
    if platform not in IMAGE_PLATFORMS:
        raise ValueError(f"{platform!r} is not one of {', '.join(IMAGE_PLATFORMS)}")
    return directory / f"{name}-{platform.split('/')[1]}"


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


def platform_command(
    name: str,
    platform: str,
    version: str,
    revision: str,
    owner: str,
    created: str,
    metadata_file: str,
    builder_id: str = "",
) -> list[str]:
    """The build of one platform. It pushes the image by digest, without a tag, with SBOM and
    provenance. The index that carries the tag is made by `manifest_command`."""
    containerfile, image = IMAGES[name]
    reference = registry_path(owner, image)
    provenance = f"mode=max,builder-id={builder_id}" if builder_id else "mode=max"
    output = (
        f"type=image,name={reference},push-by-digest=true,name-canonical=true,push=true"
    )
    return [
        "docker", "buildx", "build",
        "--platform", platform,
        "--file", containerfile,
        "--build-arg", f"VERSION={version}",
        "--build-arg", f"REVISION={revision}",
        "--label", f"org.opencontainers.image.created={created}",
        "--sbom", f"generator={SBOM_SCANNER}",
        "--provenance", provenance,
        "--metadata-file", metadata_file,
        "--output", output,
        ".",
    ]  # fmt: skip


def manifest_command(reference: str, version: str, digests: Sequence[str]) -> list[str]:
    """Creates the index of the platforms and tags it. The attestations of each platform are
    copied into the index."""
    return [
        "docker", "buildx", "imagetools", "create",
        "--tag", f"{reference}:{version}",
        *[f"{reference}@{digest}" for digest in digests],
    ]  # fmt: skip


def digest_from_metadata(text: str) -> str:
    """Reads the digest of the pushed image from the metadata file of buildx."""
    digest = json.loads(text).get("containerimage.digest", "")
    if not DIGEST_PATTERN.fullmatch(digest):
        raise ValueError("the build metadata has no image digest")
    return digest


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


def published_digest(run: Runner, owner: str, image: str, version: str) -> str | None:
    """The digest of an image version that is already in the registry.

    None only when the registry says that the version is not there. A lookup that succeeds without
    exactly one digest raises ValueError.
    """
    reference = registry_path(owner, image)
    command = ["docker", "buildx", "imagetools", "inspect", f"{reference}:{version}"]
    try:
        output = lookup(
            run,
            [*command, "--format", "{{.Manifest.Digest}}"],
            lambda: package_exists(run, owner, image),
        )
    except Missing:
        return None
    found = DIGEST_PATTERN.findall(output)
    if len(found) != 1:
        raise ValueError(
            f"the lookup of {reference}:{version} did not print exactly one digest"
        )
    return found[0]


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
        "release and is not what this run built. Nothing was signed. Find out who pushed it. "
        "Then delete the version in the registry and re-run all jobs, or cut a new release"
    )


def built_digests(name: str, directory: Path) -> list[str]:
    """The digests of the platforms of an image that the platform jobs of this run wrote."""
    digests = []
    for platform in IMAGE_PLATFORMS:
        target = digest_file(name, platform, directory)
        found = target.read_text().strip() if target.is_file() else ""
        if not DIGEST_PATTERN.fullmatch(found):
            raise ValueError(f"{target} holds no image digest")
        digests.append(found)
    return digests


def is_built_index(
    run: Runner, reference: str, digest: str, digests: Sequence[str]
) -> bool:
    """Whether the published index is the one that buildx would create from the digests of this
    run. The dry run prints it and pushes nothing."""
    sources = [f"{reference}@{found}" for found in digests]
    inspect = ["docker", "buildx", "imagetools", "inspect", "--raw"]
    create = ["docker", "buildx", "imagetools", "create", "--dry-run"]
    published = run([*inspect, f"{reference}@{digest}"], None, None)
    return json.loads(published) == json.loads(run([*create, *sources], None, None))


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


def check_index(
    run: Runner,
    reference: str,
    version: str,
    digest: str,
    require_attestations: bool = True,
) -> None:
    """Fails unless the index has an image and an attestation for every platform. When the
    attestations are not required, a missing one is only a warning."""
    output = lookup(
        run,
        [
            "docker",
            "buildx",
            "imagetools",
            "inspect",
            "--raw",
            f"{reference}@{digest}",
        ],
    )
    try:
        manifests = json.loads(output).get("manifests") or []
    except json.JSONDecodeError as error:
        raise ValueError(f"{reference}:{version} has no readable index") from error
    images: dict[str, str] = {}
    attested: set[str] = set()
    for manifest in manifests:
        platform = manifest.get("platform") or {}
        annotations = manifest.get("annotations") or {}
        if annotations.get("vnd.docker.reference.type") == "attestation-manifest":
            attested.add(annotations.get("vnd.docker.reference.digest", ""))
        elif platform.get("os") and platform.get("architecture"):
            images[f"{platform['os']}/{platform['architecture']}"] = manifest.get(
                "digest", ""
            )
    missing = []
    for platform in IMAGE_PLATFORMS:
        if platform not in images:
            missing.append(platform)
        elif images[platform] not in attested:
            attestation = f"the attestation of {platform}"
            if require_attestations:
                missing.append(attestation)
            else:
                print(f"::warning::{reference}:{version} is missing {attestation}")
    if missing:
        raise ValueError(f"{reference}:{version} is missing {', '.join(missing)}")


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


def release_image_platform(
    run: Runner,
    name: str,
    platform: str,
    tag: str,
    owner: str,
    revision: str,
    now: datetime,
    directory: Path = DIGEST_DIR,
    builder_id: str = "",
) -> None:
    """Builds one platform and pushes it by digest. A version that is in the registry is not
    built again, and its digest file stays empty."""
    version = version_from_tag(tag)
    target = digest_file(name, platform, directory)
    target.parent.mkdir(parents=True, exist_ok=True)
    if published_digest(run, owner, IMAGES[name][1], version) is not None:
        target.write_text("")
        return
    created = now.strftime("%Y-%m-%dT%H:%M:%SZ")
    with tempfile.TemporaryDirectory() as tmp:
        metadata = Path(tmp) / "metadata.json"
        command = platform_command(
            name,
            platform,
            version,
            revision,
            owner,
            created,
            str(metadata),
            builder_id,
        )
        run(command, None, None)
        digest = digest_from_metadata(metadata.read_text())
    target.write_text(digest)


def newest_stable_tag(run: Runner, repository: str) -> str | None:
    """The tag of the highest version among the releases that are neither a draft nor a
    pre-release, or None."""
    output = run(
        [
            "gh",
            "api",
            "--paginate",
            f"repos/{repository}/releases",
            "--jq",
            ".[] | select((.draft or .prerelease) | not) | .tag_name",
        ],
        None,
        None,
    )
    stable: dict[tuple[int, ...], str] = {}
    for line in output.splitlines():
        match = TAG_PATTERN.fullmatch(line.strip())
        if match and "-" not in match.group(1):
            stable[tuple(map(int, match.group(1).split(".")))] = match.group(0)
    return stable[max(stable)] if stable else None


def move_latest(
    run: Runner, owner: str, repository: str, image: str, tag: str, digest: str
) -> None:
    """Sets `latest` to the digest of this release, if it is the newest stable release."""
    reference = registry_path(owner, image)
    newest = newest_stable_tag(run, repository)
    if tag != newest:
        found = f"the newest stable release is {newest}" if newest else "there is none"
        print(
            f"{reference}:latest stays: {tag} is not the newest stable release, {found}"
        )
        return
    if published_digest(run, owner, image, "latest") == digest:
        return
    # A single index is copied unchanged, so its digest and with it the signature stay.
    run(
        [
            "docker", "buildx", "imagetools", "create",
            "--tag", f"{reference}:latest",
            f"{reference}@{digest}",
        ],
        None,
        None,
    )  # fmt: skip
    found = published_digest(run, owner, image, "latest")
    if found != digest:
        raise ValueError(f"{reference}:latest has the digest {found}, not {digest}")


def release_image_manifest(
    run: Runner,
    name: str,
    tag: str,
    owner: str,
    repository: str,
    directory: Path = DIGEST_DIR,
) -> None:
    """Creates the index of an image from the digests of its platforms, tags it, checks it and
    signs it. A version that is in the registry is not created again. With a signature of this
    release it is only checked. Without one it is signed only when it is the index that the
    digests of this run give, otherwise the step stops.

    For the image of the program, a signed, published version may lack an attestation, the
    signature is verified, and then `latest` moves if this is the newest stable release."""
    version = version_from_tag(tag)
    image = IMAGES[name][1]
    reference = registry_path(owner, image)
    digest = published_digest(run, owner, image, version)
    if digest is None:
        digests = built_digests(name, directory)
        run(manifest_command(reference, version, digests), None, None)
        digest = published_digest(run, owner, image, version)
        if digest is None:
            raise ValueError(
                f"the index of {reference}:{version} is not in the registry"
            )
    target = f"{reference}@{digest}"
    signed = is_signed(run, target, repository, tag)
    if not signed:
        # Also covers an index created a moment ago, so a tag moved in between is not signed.
        try:
            digests = built_digests(name, directory)
        except ValueError as error:
            raise not_built_here(reference, version, digest) from error
        if not is_built_index(run, reference, digest, digests):
            raise not_built_here(reference, version, digest)
    check_index(run, reference, version, digest, not signed or name != PROGRAM)
    if not signed:
        run(["cosign", "sign", "--yes", target], None, None)
    if name != PROGRAM:
        return
    if not is_signed(run, target, repository, tag):
        raise ValueError(f"{reference}@{digest} has no signature after signing")
    move_latest(run, owner, repository, image, tag, digest)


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


def workflow_run_url(env: Mapping[str, str]) -> str:
    """The URL of this attempt of the workflow run."""
    return (
        f"{env.get('GITHUB_SERVER_URL', '')}/{env.get('GITHUB_REPOSITORY', '')}"
        f"/actions/runs/{env.get('GITHUB_RUN_ID', '')}"
        f"/attempts/{env.get('GITHUB_RUN_ATTEMPT', '')}"
    )


def main(argv: list[str]) -> int:
    parser = argparse.ArgumentParser(description=(__doc__ or "").splitlines()[0])
    parser.add_argument("--publish", action="store_true", help="push and sign")
    sub = parser.add_subparsers(dest="step", required=True)
    image = sub.add_parser("image")
    image.add_argument("name", choices=sorted(IMAGES))
    platform = sub.add_parser("image-platform")
    platform.add_argument("name", choices=sorted(IMAGES))
    platform.add_argument("platform", choices=IMAGE_PLATFORMS)
    manifest = sub.add_parser("image-manifest")
    manifest.add_argument("name", choices=sorted(IMAGES))
    sub.add_parser("chart")
    sub.add_parser("verify")
    args = parser.parse_args(argv[1:])

    env = os.environ
    tag = env.get("RELEASE_TAG", "")
    run = subprocess_runner
    try:
        if args.publish and args.step == "image":
            raise ValueError(
                "image builds locally and pushes nothing: "
                "the workflow publishes with image-platform and image-manifest"
            )
        if args.publish or args.step in ("image-platform", "image-manifest"):
            require_workflow(env)
        owner = env.get("REPO_OWNER", "")
        if args.step == "image":
            release_image(
                run, args.name, tag, owner, git_revision(run), datetime.now(UTC)
            )
        elif args.step == "image-platform":
            release_image_platform(
                run,
                args.name,
                args.platform,
                tag,
                owner,
                git_revision(run),
                datetime.now(UTC),
                builder_id=workflow_run_url(env) if args.name == PROGRAM else "",
            )
        elif args.step == "image-manifest":
            release_image_manifest(
                run, args.name, tag, owner, env.get("GITHUB_REPOSITORY", "")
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
