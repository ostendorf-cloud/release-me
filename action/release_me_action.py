# Copyright 2026 Simon Ostendorf
# SPDX-License-Identifier: Apache-2.0
"""Steps of the composite action in action.yaml.

Each step is one subcommand and reads its input from environment variables, the
way the shell scripts it replaces did:

    resolve-version   INPUT_VERSION, ACTION_REF, GITHUB_ACTION_PATH
    resolve-platform  RUNNER_OS, RUNNER_ARCH
    build-source      VERSION, GITHUB_ACTION_PATH, RUNNER_TEMP
    download          DOWNLOAD_TOKEN, WORKFLOW_TOKEN, GITHUB_SERVER_URL, VERSION, OS, ARCH,
                      RUNNER_TEMP
    verify-checksum   VERSION, OS, ARCH, RUNNER_TEMP
    extract           OS, ARCH, RUNNER_TEMP
    run               GITHUB_TOKEN, COMPONENT, DRY_RUN, VERBOSE, RUNNER_TEMP

A step writes its outputs to the file GITHUB_OUTPUT names, prints workflow
commands such as ::error:: to standard error, and exits 0, 1 for a failure or 2
for wrong usage. Standard library only, so it runs on a bare runner.
"""

from __future__ import annotations

import hashlib
import http.client
import os
import re
import secrets
import subprocess
import sys
import tarfile
import time
import urllib.error
import urllib.parse
import urllib.request
from collections.abc import Callable, Mapping, Sequence
from pathlib import Path
from typing import IO

MIN_PYTHON = (3, 9)

TAG_PATTERN = re.compile(r"v?[0-9]+\.[0-9]+\.[0-9]+(?:[-+][0-9A-Za-z.-]+)?")
RELEASE_BASE = "https://github.com/ostendorf-cloud/release-me/releases/download"
DOWNLOAD_TIMEOUT_SECONDS = 300
DOWNLOAD_ATTEMPTS = 3
DOWNLOAD_BACKOFF_SECONDS = 1.0


class StepError(Exception):
    """A step failed. The message is printed as a workflow error."""


def append_output(path: str, lines: Sequence[str]) -> None:
    """Appends lines to the file GITHUB_OUTPUT names."""
    with open(path, "a", encoding="utf-8") as handle:
        handle.writelines(line + "\n" for line in lines)


def new_delimiter() -> str:
    return f"RELEASE_ME_{secrets.token_hex(16)}_EOF"


def append_multiline(
    path: str,
    name: str,
    value: str,
    make_delimiter: Callable[[], str] = new_delimiter,
) -> None:
    """Appends a multi-line output with a delimiter the value does not hold.

    A value that held a fixed delimiter would end the output early and could
    write further outputs of its own, so every write draws a fresh one.
    """
    delimiter = make_delimiter()
    while delimiter in value:
        delimiter = make_delimiter()
    body = value + "\n" if value else ""
    with open(path, "a", encoding="utf-8") as handle:
        handle.write(f"{name}<<{delimiter}\n{body}{delimiter}\n")


def resolve_version(input_version: str, action_ref: str, action_path: str) -> str:
    """Returns the version to run, without a leading v, or "source".

    The order is the "version" input, then the ref the action was invoked at
    when that is a release tag, then the VERSION file shipped next to the
    action, which holds the version released from this same commit. That
    last step serves a consumer pinned by commit digest or by branch.
    """
    version_file = Path(action_path) / ".." / "VERSION"
    if input_version:
        version = input_version
    elif TAG_PATTERN.fullmatch(action_ref):
        version = action_ref
    elif version_file.is_file() and version_file.stat().st_size > 0:
        try:
            text = version_file.read_text(encoding="utf-8")
        except (OSError, UnicodeDecodeError) as error:
            raise StepError(f"read {version_file.name}: {error}") from error
        fields = text.split("\n", 1)[0].split()
        version = fields[0] if fields else ""
    else:
        version = action_ref

    if not version:
        raise StepError("no version input and no action ref to fall back to")
    if version == "source":
        return "source"
    # A branch has no release to download: say so instead of turning "main"
    # into the tag "vmain".
    if not TAG_PATTERN.fullmatch(version):
        raise StepError(
            f"'{version}' is not a release tag; set version explicitly, "
            "tag a release, or use version: source"
        )
    return version.removeprefix("v")


def resolve_platform(runner_os: str, runner_arch: str) -> tuple[str, str]:
    """Maps the runner's os and arch to the goos and goarch of an archive."""
    systems = {"Linux": "linux", "macOS": "darwin"}
    architectures = {"X64": "amd64", "ARM64": "arm64"}
    if runner_os not in systems:
        raise StepError(f"unsupported runner os {runner_os}")
    if runner_arch not in architectures:
        raise StepError(f"unsupported runner arch {runner_arch}")
    return systems[runner_os], architectures[runner_arch]


def archive_name(goos: str, goarch: str) -> str:
    return f"release-me_{goos}_{goarch}.tar.gz"


def checksums_name(version: str) -> str:
    return f"release-me_{version}_checksums.txt"


def build_source(action_path: str, version: str, runner_temp: str) -> None:
    """Builds release-me from the checkout next to the action."""
    subprocess.run(
        [
            "go",
            "build",
            "-ldflags",
            f"-X main.Version={version}",
            "-o",
            str(Path(runner_temp) / "release-me"),
            "./cmd/release-me",
        ],
        cwd=Path(action_path) / "..",
        check=True,
    )


def download_token(environment: Mapping[str, str]) -> str:
    """The token of the download, which always goes to github.com.

    An explicit download token is sent as given. The token of the workflow belongs to the server
    of the runner, so it is sent only when that server is github.com.
    """
    if environment.get("DOWNLOAD_TOKEN"):
        return environment["DOWNLOAD_TOKEN"]
    if environment.get("GITHUB_SERVER_URL") == "https://github.com":
        return environment.get("WORKFLOW_TOKEN", "")
    return ""


def origin(url: str) -> tuple[str, str, int | None]:
    parts = urllib.parse.urlsplit(url)
    return parts.scheme, parts.hostname or "", parts.port


class KeepTokenOnOrigin(urllib.request.HTTPRedirectHandler):
    """Drops the Authorization header when a redirect leaves the origin.

    The release download URL redirects to signed storage, which needs no token
    and must not receive one.
    """

    def redirect_request(self, req, fp, code, msg, headers, newurl):  # type: ignore[no-untyped-def]
        new = super().redirect_request(req, fp, code, msg, headers, newurl)
        if new is not None and origin(req.full_url) != origin(newurl):
            new.remove_header("Authorization")
        return new


def build_opener(env: Mapping[str, str]) -> urllib.request.OpenerDirector:
    """An opener that follows redirects without leaking the token.

    It honors the proxy variables urllib reads, and ALL_PROXY for the schemes
    that have no variable of their own, as curl does.
    """
    proxies = urllib.request.getproxies()
    fallback = env.get("ALL_PROXY") or env.get("all_proxy")
    if fallback:
        proxies.setdefault("http", fallback)
        proxies.setdefault("https", fallback)
    return urllib.request.build_opener(
        urllib.request.ProxyHandler(proxies), KeepTokenOnOrigin
    )


def fetch(
    opener: urllib.request.OpenerDirector,
    url: str,
    token: str,
    sleep: Callable[[float], None] = time.sleep,
) -> bytes:
    """Reads a URL, trying up to three times.

    Only a connection error, a timeout, a truncated body and a 5xx answer are
    tried again, after one and two seconds. Every attempt is a new request, so
    the token rule of the redirect handler holds on each.
    """
    for attempt in range(1, DOWNLOAD_ATTEMPTS + 1):
        headers = {"Authorization": f"Bearer {token}"} if token else {}
        request = urllib.request.Request(url, headers=headers)
        try:
            with opener.open(request, timeout=DOWNLOAD_TIMEOUT_SECONDS) as response:
                return response.read()
        except urllib.error.HTTPError as error:
            error.close()
            if error.code < 500:
                raise StepError(f"download {url}: HTTP {error.code}") from error
            failure = f"HTTP {error.code}"
        except (
            urllib.error.URLError,
            http.client.HTTPException,
            TimeoutError,
            OSError,
        ) as error:
            failure = str(error)
        if attempt == DOWNLOAD_ATTEMPTS:
            raise StepError(f"download {url}: {failure} after {attempt} attempts")
        sleep(DOWNLOAD_BACKOFF_SECONDS * attempt)
    raise AssertionError("unreachable")  # pragma: no cover


def download(
    version: str,
    goos: str,
    goarch: str,
    token: str,
    runner_temp: str,
    base: str = RELEASE_BASE,
    env: Mapping[str, str] | None = None,
    sleep: Callable[[float], None] = time.sleep,
) -> None:
    """Downloads the archive and the checksums file into runner_temp.

    The token goes to the release URL only, never to the storage URL it
    redirects to. A public release does not need it.
    """
    opener = build_opener(os.environ if env is None else env)
    for asset in (archive_name(goos, goarch), checksums_name(version)):
        url = f"{base}/v{version}/{asset}"
        data = fetch(opener, url, token, sleep)
        (Path(runner_temp) / asset).write_bytes(data)


def sha256_of(path: Path) -> str:
    digest = hashlib.sha256()
    with path.open("rb") as handle:
        for chunk in iter(lambda: handle.read(1 << 20), b""):
            digest.update(chunk)
    return digest.hexdigest()


def verify_checksum(
    version: str, goos: str, goarch: str, runner_temp: str, out: IO[str]
) -> None:
    """Checks the archive against the checksums file, before anything runs it.

    Only the lines that end in the archive name count. The name is compared as
    text, so a "." in it is never a pattern.
    """
    directory = Path(runner_temp)
    archive = archive_name(goos, goarch)
    checksums = directory / checksums_name(version)
    try:
        text = checksums.read_text(encoding="utf-8")
    except (OSError, UnicodeDecodeError) as error:
        raise StepError(f"read {checksums}: {error}") from error

    wanted = [line for line in text.splitlines() if line.endswith(" " + archive)]
    if not wanted:
        raise StepError(f"{checksums.name} has no line for {archive}")
    for line in wanted:
        expected = line.split()[0].lower()
        try:
            actual = sha256_of(directory / archive)
        except OSError as error:
            raise StepError(f"read {archive}: {error}") from error
        if actual != expected:
            raise StepError(f"{archive}: checksum does not match")
        print(f"{archive}: OK", file=out)


def extract(goos: str, goarch: str, runner_temp: str) -> None:
    """Writes the binary out of the verified archive, in runner_temp."""
    directory = Path(runner_temp)
    archive = directory / archive_name(goos, goarch)
    try:
        with tarfile.open(archive, "r:gz") as tar:
            member = tar.getmember("release-me")
            source = tar.extractfile(member) if member.isreg() else None
            if source is None:
                raise StepError(f"{archive.name}: release-me is not a regular file")
            data = source.read()
    except KeyError as error:
        raise StepError(f"{archive.name} has no release-me member") from error
    except (OSError, tarfile.TarError) as error:
        raise StepError(f"read {archive.name}: {error}") from error
    binary = directory / "release-me"
    binary.write_bytes(data)
    binary.chmod(0o755)


def exit_status(returncode: int) -> int:
    """The status a shell reports: 128 plus the signal for a killed child."""
    return 128 - returncode if returncode < 0 else returncode


def run_release_me(
    env: Mapping[str, str], runner_temp: str, github_output: str, out: IO[bytes]
) -> int:
    """Runs release-me with the inputs mapped to flags.

    The "tags" output is filled from every "released-tag: <tag>" line the run
    prints, also when the run fails after it tagged something. Every other
    output release-me writes itself, to the file RELEASE_ME_GITHUB_OUTPUT
    names, which points at the output file of the step. The output is read as
    bytes and split on a line feed only, so a lone carriage return, as a
    progress line prints, does not split a line.
    """
    args = ["run"]
    if env.get("COMPONENT"):
        args += ["--component", env["COMPONENT"]]
    if env.get("DRY_RUN") == "true":
        args.append("--dry-run")
    if env.get("VERBOSE") == "true":
        args.append("--verbose")

    child_env = dict(os.environ)
    child_env.update(env)
    child_env["RELEASE_ME_GITHUB_OUTPUT"] = github_output
    tags: list[str] = []
    prefix = b"released-tag: "
    binary = str(Path(runner_temp) / "release-me")
    try:
        process = subprocess.Popen(
            [binary, *args], stdout=subprocess.PIPE, env=child_env
        )
    except OSError as error:
        append_multiline(github_output, "tags", "")
        raise StepError(f"start {binary}: {error}") from error
    with process:
        assert process.stdout is not None
        for line in process.stdout:
            out.write(line)
            out.flush()
            if line.startswith(prefix):
                text = line[len(prefix) :].removesuffix(b"\n")
                tags.append(text.decode("utf-8", errors="replace"))
        status = process.wait()

    append_multiline(github_output, "tags", "\n".join(tags))
    return exit_status(status)


def main(argv: Sequence[str], env: Mapping[str, str] | None = None) -> int:
    environment = os.environ if env is None else env
    if sys.version_info < MIN_PYTHON:
        found = ".".join(str(part) for part in sys.version_info[:3])
        wanted = ".".join(str(part) for part in MIN_PYTHON)
        print(
            f"::error::the release-me action needs Python {wanted} or newer, "
            f"found {found}",
            file=sys.stderr,
        )
        return 1
    if len(argv) != 1:
        print("usage: release_me_action.py <step>", file=sys.stderr)
        return 2
    step = argv[0]
    try:
        if step == "resolve-version":
            version = resolve_version(
                environment.get("INPUT_VERSION", ""),
                environment.get("ACTION_REF", ""),
                environment["GITHUB_ACTION_PATH"],
            )
            append_output(environment["GITHUB_OUTPUT"], [f"version={version}"])
        elif step == "resolve-platform":
            goos, goarch = resolve_platform(
                environment["RUNNER_OS"], environment["RUNNER_ARCH"]
            )
            append_output(
                environment["GITHUB_OUTPUT"], [f"os={goos}", f"arch={goarch}"]
            )
        elif step == "build-source":
            build_source(
                environment["GITHUB_ACTION_PATH"],
                environment["VERSION"],
                environment["RUNNER_TEMP"],
            )
        elif step == "download":
            download(
                environment["VERSION"],
                environment["OS"],
                environment["ARCH"],
                download_token(environment),
                environment["RUNNER_TEMP"],
                env=environment,
            )
        elif step == "verify-checksum":
            verify_checksum(
                environment["VERSION"],
                environment["OS"],
                environment["ARCH"],
                environment["RUNNER_TEMP"],
                sys.stdout,
            )
        elif step == "extract":
            extract(environment["OS"], environment["ARCH"], environment["RUNNER_TEMP"])
        elif step == "run":
            return run_release_me(
                environment,
                environment["RUNNER_TEMP"],
                environment["GITHUB_OUTPUT"],
                sys.stdout.buffer,
            )
        else:
            print(f"release_me_action.py: unknown step {step!r}", file=sys.stderr)
            return 2
    except StepError as error:
        print(f"::error::{error}", file=sys.stderr)
        return 1
    except KeyError as error:
        print(f"::error::missing environment variable {error}", file=sys.stderr)
        return 2
    except OSError as error:
        print(f"::error::{error}", file=sys.stderr)
        return 1
    except subprocess.CalledProcessError as error:
        print(
            f"::error::{error.cmd[0]} failed with status {error.returncode}",
            file=sys.stderr,
        )
        return 1
    return 0


if __name__ == "__main__":
    sys.exit(main(sys.argv[1:]))
