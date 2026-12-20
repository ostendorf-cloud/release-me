# Copyright 2026 Simon Ostendorf
# SPDX-License-Identifier: Apache-2.0
"""Builds and attaches the release assets, and publishes the draft release.

Two steps, one argument each:

- attach: for each tag in TAGS it builds the archives and checksums goreleaser
  already produces for this project and attaches them to the draft release
  release-me created for the tag. The release stays a draft.
- publish: for each tag in TAGS it publishes the draft release. release.yaml runs
  this step in a job that waits for every other gate of the release (the site
  images and the chart build), so a failed gate leaves the release a draft.

goreleaser never touches the GitHub release here (--skip=publish): its own lookup
of an existing release by tag cannot see a draft ("get a release by tag name"
excludes drafts). Every change to the release goes through gh instead: "gh release
upload" attaches the assets and "gh release edit --draft=false" publishes. See
docs/configuration.md#github-release-draft-until-assets-attach.

TAGS is the "tags" output of release-me in release.yaml: one tag per line, empty
when nothing was released in this run.

Every tag is built in a dedicated git worktree, never by detaching the job's own
checkout: a locked family can tag more than one component from more than one merge
commit in one run, so each tag needs its own exact build, and detaching the
checkout would rewrite this very script under the running process. The worktree is
removed on every exit path.
"""

from __future__ import annotations

import os
import shutil
import subprocess
import sys
import tempfile
from collections.abc import Callable, Mapping, Sequence
from pathlib import Path

Run = Callable[..., "subprocess.CompletedProcess[str]"]


class PublishError(Exception):
    """A step failed. The message says which."""


def run(
    args: Sequence[str],
    *,
    cwd: str | None = None,
    env: Mapping[str, str] | None = None,
    capture: bool = False,
) -> subprocess.CompletedProcess[str]:
    return subprocess.run(
        list(args),
        cwd=cwd,
        env=None if env is None else {**os.environ, **env},
        check=True,
        text=True,
        capture_output=capture,
    )


def read_draft_state(tag: str, runner: Run) -> bool:
    """True for a draft, False for a published release. Anything else is an error."""
    try:
        result = runner(
            ["gh", "release", "view", tag, "--json", "isDraft", "--jq", ".isDraft"],
            capture=True,
        )
    except subprocess.CalledProcessError as error:
        raise PublishError(f"cannot read the release for {tag}") from error
    value = result.stdout.strip()
    if value == "true":
        return True
    if value == "false":
        return False
    raise PublishError(f"unexpected isDraft value for {tag}: {value}")


def keep_for_attestation(tag: str, files: Sequence[Path], keep: Path) -> None:
    """Copies the files the provenance attestation covers to keep/<tag>/."""
    target = keep / tag.replace("/", "_")
    target.mkdir(parents=True, exist_ok=True)
    for file in files:
        shutil.copy2(file, target / file.name)


def build_and_attach(
    tag: str, directory: str, runner: Run, keep: Path | None = None
) -> None:
    """Builds in a worktree of the tag and attaches the assets to the draft.

    goreleaser signs the checksums file keyless with cosign, so the signature
    bundle is among the assets and the run fails without it: a release is never
    published unsigned. With keep, the archives and the checksums file are
    copied there, for the provenance attestation of the workflow.
    """
    runner(["git", "worktree", "add", "--quiet", "--detach", directory, tag])
    print(f"building archives for {tag}")
    runner(
        ["goreleaser", "release", "--clean", "--skip=announce,validate,publish"],
        cwd=directory,
        env={"GORELEASER_CURRENT_TAG": tag},
    )
    dist = Path(directory) / "dist"
    archives = sorted([*dist.glob("*.tar.gz"), *dist.glob("*.zip")])
    checksums = sorted(dist.glob("*checksums.txt"))
    signatures = sorted(dist.glob("*checksums.txt.sigstore.json"))
    if not archives or not checksums:
        raise PublishError(
            f"goreleaser produced no archive or checksums file for {tag}"
        )
    if not signatures:
        raise PublishError(
            f"goreleaser produced no signature of the checksums for {tag}"
        )
    assets = archives + checksums + signatures
    if keep is not None:
        keep_for_attestation(tag, archives + checksums, keep)
    print(f"attaching assets to the draft release {tag}")
    runner(
        [
            "gh",
            "release",
            "upload",
            tag,
            *[str(asset) for asset in assets],
            "--clobber",
        ],
        cwd=directory,
    )


def attach_all(tags: str, runner: Run = run, keep: Path | None = None) -> None:
    lines = [line for line in tags.split("\n") if line.strip()]
    if not lines:
        print("nothing released, nothing to attach")
        return
    runner(["git", "fetch", "origin", "--tags", "--force"])
    for tag in lines:
        if not read_draft_state(tag, runner):
            print(f"{tag} is already published, assets must already be attached")
            continue
        print(f"building {tag} in its own worktree")
        directory = tempfile.mkdtemp(prefix="publish-release-assets.")
        try:
            build_and_attach(tag, directory, runner, keep)
        finally:
            try:
                runner(["git", "worktree", "remove", "--force", directory])
            except (subprocess.CalledProcessError, OSError):
                pass
            shutil.rmtree(directory, ignore_errors=True)


def publish_all(tags: str, runner: Run = run) -> None:
    """Publishes the draft release of every tag.

    Every release is read before the first one is published, so a release that
    cannot be read stops the run with nothing published.
    """
    lines = [line for line in tags.split("\n") if line.strip()]
    if not lines:
        print("nothing released, nothing to publish")
        return
    drafts = [(tag, read_draft_state(tag, runner)) for tag in lines]
    for tag, is_draft in drafts:
        if not is_draft:
            print(f"{tag} is already published")
            continue
        print(f"publishing {tag}")
        runner(["gh", "release", "edit", tag, "--draft=false"])


def write_attest_output(keep: Path | None, env: Mapping[str, str]) -> None:
    """Tells the workflow whether files are left to attest: attest=true or attest=false.

    No file is left when every tag was already published, and the attestation step
    then has nothing to do.
    """
    target = env.get("GITHUB_OUTPUT", "")
    if not target or keep is None:
        return
    present = keep.is_dir() and (
        any(keep.glob("*/*.tar.gz")) or any(keep.glob("*/*.zip"))
    )
    with open(target, "a", encoding="utf-8") as output:
        output.write(f"attest={'true' if present else 'false'}\n")


def main(argv: Sequence[str], env: Mapping[str, str] | None = None) -> int:
    if len(argv) != 1 or argv[0] not in ("attach", "publish"):
        print(
            "usage: publish_release_assets.py attach|publish\n"
            "  attach  reads TAGS, ATTEST_DIR, GITHUB_OUTPUT\n"
            "  publish reads TAGS",
            file=sys.stderr,
        )
        return 2
    environment = os.environ if env is None else env
    keep_dir = environment.get("ATTEST_DIR", "")
    keep = Path(keep_dir) if keep_dir and argv[0] == "attach" else None
    try:
        if argv[0] == "attach":
            attach_all(environment.get("TAGS", ""), keep=keep)
            write_attest_output(keep, environment)
        else:
            publish_all(environment.get("TAGS", ""))
    except PublishError as error:
        print(str(error), file=sys.stderr)
        return 1
    except subprocess.CalledProcessError as error:
        print(
            f"{' '.join(map(str, error.cmd[:3]))} failed with status {error.returncode}",
            file=sys.stderr,
        )
        return 1
    return 0


if __name__ == "__main__":
    sys.exit(main(sys.argv[1:]))
