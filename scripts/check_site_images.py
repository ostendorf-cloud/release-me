# SPDX-License-Identifier: Apache-2.0
"""Builds the docs image and the landing image, and runs them as hardened as a user can.

The check fails when an image has a shell, runs as root, lacks a label, does not start
with a read-only file system, all capabilities dropped and no network, does not answer
its health check, or does not stop with exit code 0 on SIGTERM. A second run publishes
the port on the loopback address and reads real answers: the start page, the values that the
environment of the container sets, the links to the legal pages, the imprint of the landing page
in both languages with the note on consumer dispute resolution, the security headers and
`/healthz`.

The images start from the base image that their Containerfiles pin. The check builds from the
root of the repository.

Usage:
    python scripts/check_site_images.py [--engine podman]
"""

from __future__ import annotations

import argparse
import json
import re
import subprocess
import sys
import time
import urllib.error
import urllib.request
from collections.abc import Mapping, Sequence
from pathlib import Path

ROOT = Path(__file__).resolve().parent.parent
SITE_IMAGES = ("docs", "landing")
# The page that the published run of each image is asked for, and the path the site lives below.
PAGES = {
    "docs": "/docs/getting-started/what-is-release-me",
    "landing": "/en-US",
}
PREFIXES = {"docs": "/docs", "landing": ""}
LEGAL_ENV: Mapping[str, str] = {
    "STATIC_SERVER_VAR_IMPRINT_URL": "https://example.com/imprint",
    "STATIC_SERVER_VAR_PRIVACY_URL": "https://example.com/privacy",
}
# An invented operator. The legal pages of the landing page show their text with it.
OPERATOR_ENV: Mapping[str, str] = {
    "STATIC_SERVER_VAR_OPERATOR_NAME": "Erika Beispiel",
    "STATIC_SERVER_VAR_OPERATOR_STREET": "Beispielweg 1",
    "STATIC_SERVER_VAR_OPERATOR_POSTAL_CODE": "12345",
    "STATIC_SERVER_VAR_OPERATOR_CITY": "Beispielstadt",
    "STATIC_SERVER_VAR_OPERATOR_EMAIL": "erika@example.com",
}
EXAMPLE_ENV: Mapping[str, Mapping[str, str]] = {
    "docs": {"STATIC_SERVER_PUBLIC_URL": "https://example.com/docs", **LEGAL_ENV},
    "landing": {
        "STATIC_SERVER_PUBLIC_URL": "https://example.com",
        "STATIC_SERVER_VAR_DOCS_URL": "https://docs.example.com",
        **LEGAL_ENV,
        **OPERATOR_ENV,
    },
}
# A term that the note on consumer dispute resolution holds, for each language of the imprint.
IMPRINT_TERMS: Mapping[str, str] = {
    "de-DE": "Streitbeilegungsverfahren",
    "en-US": "dispute resolution proceedings",
}
REQUIRED_LABELS = (
    "org.opencontainers.image.title",
    "org.opencontainers.image.source",
    "org.opencontainers.image.licenses",
    "org.opencontainers.image.version",
    "org.opencontainers.image.revision",
)
HEALTH_WAIT_SECONDS = 20


def build_site_command(engine: str, name: str, image: str) -> list[str]:
    """The build of the docs or the landing image, from the root of the repository."""
    return [
        engine,
        "build",
        "--file",
        f"build/{name}/Containerfile",
        "--tag",
        image,
        ".",
    ]


def hardened_run_command(
    engine: str, container: str, image: str, env: Mapping[str, str], publish: bool
) -> list[str]:
    """Runs an image detached, read-only, without capabilities; without network unless published."""
    command = [
        engine, "run", "--detach", "--name", container, "--read-only", "--read-only-tmpfs=false",
        "--cap-drop=ALL", "--security-opt=no-new-privileges",
    ]  # fmt: skip
    command += ["--publish", "127.0.0.1::3000"] if publish else ["--network=none"]
    for key, value in sorted(env.items()):
        command += ["--env", f"{key}={value}"]
    return [*command, image]


def image_findings(config: Mapping[str, object]) -> list[str]:
    """Findings in the configuration of an image, as `podman image inspect` shows it."""
    findings = []
    if config.get("User") != "65532:65532":
        findings.append(f"the image runs as {config.get('User')!r}, want '65532:65532'")
    if config.get("Entrypoint") != ["/static-server"]:
        findings.append(
            f"the entrypoint is {config.get('Entrypoint')!r}, want ['/static-server']"
        )
    labels = config.get("Labels") or {}
    assert isinstance(labels, dict)
    findings += [
        f"the label {name} is missing"
        for name in REQUIRED_LABELS
        if not labels.get(name)
    ]
    return findings


def container_findings(inspect: Mapping[str, object], isolated: bool) -> list[str]:
    """Findings in the way a container was started. Dropped capabilities leave none in the sets."""
    host = inspect.get("HostConfig")
    assert isinstance(host, dict)
    findings = []
    if host.get("ReadonlyRootfs") is not True:
        findings.append("the root file system is writable")
    if inspect.get("EffectiveCaps") or inspect.get("BoundingCaps"):
        findings.append("the container holds capabilities")
    if "no-new-privileges" not in [
        str(option).split(":")[0] for option in host.get("SecurityOpt") or []
    ]:
        findings.append("the container may gain privileges")
    if isolated and host.get("NetworkMode") != "none":
        findings.append(f"the network mode is {host.get('NetworkMode')!r}, want 'none'")
    return findings


def header_findings(headers: Mapping[str, str]) -> list[str]:
    """Findings in the headers of an answer."""
    lowered = {key.lower(): value for key, value in headers.items()}
    findings = []
    policy = lowered.get("content-security-policy", "")
    for want in ("default-src 'self'", "object-src 'none'", "frame-ancestors 'none'"):
        if want not in policy:
            findings.append(f"the policy lacks {want}")
    # 'wasm-unsafe-eval' allows WebAssembly and never the evaluation of text.
    checked = policy.replace("wasm-unsafe-eval", "")
    if "unsafe-inline" in checked or "unsafe-eval" in checked:
        findings.append("the policy allows unsafe code")
    for name, want in (
        ("x-content-type-options", "nosniff"),
        ("referrer-policy", "same-origin"),
        ("cross-origin-opener-policy", "same-origin"),
    ):
        if lowered.get(name) != want:
            findings.append(f"{name} is {lowered.get(name)!r}, want {want!r}")
    return findings


def run(command: Sequence[str], check: bool = True) -> subprocess.CompletedProcess[str]:
    """Runs a command in the repository and returns its output."""
    print("+", " ".join(command), flush=True)
    result = subprocess.run(
        list(command), cwd=ROOT, check=False, text=True, capture_output=True
    )
    if check and result.returncode != 0:
        raise RuntimeError(
            f"{command[0]} failed ({result.returncode}): {result.stderr.strip()}"
        )
    return result


def inspect_json(engine: str, kind: str, name: str) -> dict[str, object]:
    out = run([engine, kind, "inspect", name]).stdout
    data = json.loads(out)
    assert isinstance(data, list) and data
    return data[0]


def wait_healthy(engine: str, container: str) -> None:
    """Polls the health command of the binary inside the container."""
    deadline = time.monotonic() + HEALTH_WAIT_SECONDS
    while time.monotonic() < deadline:
        if (
            run(
                [engine, "exec", container, "/static-server", "healthcheck"],
                check=False,
            ).returncode
            == 0
        ):
            return
        time.sleep(0.5)
    logs = run([engine, "logs", container], check=False)
    raise RuntimeError(
        f"{container} is not healthy after {HEALTH_WAIT_SECONDS}s\n{logs.stdout}{logs.stderr}"
    )


def fetch(url: str, method: str = "GET") -> tuple[int, dict[str, str], str]:
    request = urllib.request.Request(url, method=method)
    try:
        with urllib.request.urlopen(request, timeout=5) as response:
            return response.status, dict(response.headers), response.read().decode()
    except urllib.error.HTTPError as error:
        return error.code, dict(error.headers), error.read().decode()


def published_address(engine: str, container: str) -> str:
    return run([engine, "port", container, "3000/tcp"]).stdout.split()[0]


def stop_and_check_exit(engine: str, container: str) -> list[str]:
    run([engine, "stop", "--time", "15", container])
    code = inspect_json(engine, "container", container)["State"]
    assert isinstance(code, dict)
    return (
        []
        if code.get("ExitCode") == 0
        else [f"{container} exited with {code.get('ExitCode')} on SIGTERM"]
    )


def asset_paths(body: str) -> dict[str, str]:
    """The path of the favicon and of the first `_nuxt` asset that a page links, when it has one."""
    found: dict[str, str] = {}
    icon = re.search(r'<link[^>]*rel="icon"[^>]*href="([^"]+)"', body)
    if icon:
        found["favicon"] = icon.group(1)
    asset = re.search(r'(?:href|src)="(/[^"]*_nuxt/[^"]+)"', body)
    if asset:
        found["_nuxt asset"] = asset.group(1)
    return found


def asset_findings(name: str, body: str, prefix: str, base: str) -> list[str]:
    """Findings when the favicon or a `_nuxt` asset is not below the base path and served."""
    found = asset_paths(body)
    findings = []
    for label in ("favicon", "_nuxt asset"):
        path = found.get(label)
        if path is None:
            findings.append(f"{name}: the start page links no {label}")
        elif not path.startswith(prefix + "/") or fetch(base + path)[0] != 200:
            findings.append(
                f"{name}: the {label} {path} is not served below {prefix or '/'}"
            )
    return findings


def legal_link_findings(name: str, body: str) -> list[str]:
    """Findings when the start page lacks a link to a legal page."""
    return [
        f"{name}: the start page has no link to {address}"
        for address in LEGAL_ENV.values()
        if f'href="{address}"' not in body
    ]


def imprint_findings(language: str, status: int, body: str) -> list[str]:
    """Findings when an imprint lacks the operator or the note on dispute resolution."""
    page = f"landing: /{language}/imprint"
    name = OPERATOR_ENV["STATIC_SERVER_VAR_OPERATOR_NAME"]
    email = OPERATOR_ENV["STATIC_SERVER_VAR_OPERATOR_EMAIL"]
    findings = []
    if status != 200:
        findings.append(f"{page} answers {status}")
    if name not in body:
        findings.append(f"{page} does not name {name}")
    if "__ss_" in body:
        findings.append(f"{page} still has a placeholder")
    # The UI library owns the text, so one term stands for it here. The mail address ends the
    # contact data, and the note is the next section, in the language of the page.
    note = re.compile(
        rf'href="mailto:{re.escape(email)}"[^>]*>[^<]*</a>\s*</p>\s*</section>\s*'
        rf'<div lang="{re.escape(language)}">\s*<section id="consumer-dispute-resolution"'
    )
    if not note.search(body):
        findings.append(
            f"{page} has no note on consumer dispute resolution below the contact data"
        )
    elif IMPRINT_TERMS[language] not in body:
        findings.append(f'{page} does not contain "{IMPRINT_TERMS[language]}"')
    return findings


def check_published(engine: str, name: str, container: str) -> list[str]:
    """Reads real answers from an image that publishes its port."""
    base = f"http://{published_address(engine, container)}"
    prefix = base + PREFIXES[name]
    findings = []
    status, headers, body = fetch(base + PAGES[name])
    if status != 200:
        findings.append(f"{name}: the start page answers {status}")
    findings += [f"{name}: {finding}" for finding in header_findings(headers)]
    if "__ss_" in body:
        findings.append(f"{name}: the start page still has a placeholder")
    public = EXAMPLE_ENV[name]["STATIC_SERVER_PUBLIC_URL"]
    if f'rel="canonical" href="{public}' not in body:
        findings.append(f"{name}: the canonical link does not carry {public}")
    if (
        name == "landing"
        and EXAMPLE_ENV["landing"]["STATIC_SERVER_VAR_DOCS_URL"] not in body
    ):
        findings.append("landing: the link to the documentation is not in the page")
    # The documentation is asked for one of its pages, which has the same footer as its start.
    findings += legal_link_findings(name, body)
    if name == "landing":
        for language in IMPRINT_TERMS:
            status, _, imprint = fetch(f"{base}/{language}/imprint")
            findings += imprint_findings(language, status, imprint)
    findings += asset_findings(name, body, PREFIXES[name], base)
    if fetch(prefix + "/healthz")[0] != 200:
        findings.append(f"{name}: /healthz does not answer 200")
    if fetch(prefix + "/.env")[0] != 404:
        findings.append(f"{name}: a dot file does not answer 404")
    if fetch(prefix + "/", "POST")[0] != 405:
        findings.append(f"{name}: POST does not answer 405")
    return findings


def check_image(engine: str, name: str, image: str) -> list[str]:
    """Runs one image without network and then with a published port."""
    findings = [
        f"{name}: {finding}"
        for finding in image_findings(inspect_json(engine, "image", image)["Config"])
    ]  # type: ignore[arg-type]
    shell = run(
        [engine, "run", "--rm", "--entrypoint", "/bin/sh", image, "-c", "true"],
        check=False,
    )
    if shell.returncode == 0:
        findings.append(f"{name}: the image has a shell")
    for publish in (False, True):
        container = f"release-me-check-{name}-{'published' if publish else 'isolated'}"
        run([engine, "rm", "--force", container], check=False)
        try:
            run(
                hardened_run_command(
                    engine, container, image, EXAMPLE_ENV[name], publish
                )
            )
            wait_healthy(engine, container)
            findings += [
                f"{name}: {f}"
                for f in container_findings(
                    inspect_json(engine, "container", container), not publish
                )
            ]
            if publish:
                findings += check_published(engine, name, container)
            findings += stop_and_check_exit(engine, container)
        finally:
            run([engine, "rm", "--force", container], check=False)
    return findings


def main(argv: Sequence[str]) -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--engine", default="podman")
    args = parser.parse_args(argv)
    findings: list[str] = []
    for name in SITE_IMAGES:
        image = f"localhost/release-me-{name}:check"
        run(build_site_command(args.engine, name, image))
        findings += check_image(args.engine, name, image)
    for finding in findings:
        print(f"image check: {finding}", file=sys.stderr)
    print("image check:", "failed" if findings else "ok")
    return 1 if findings else 0


if __name__ == "__main__":
    sys.exit(main(sys.argv[1:]))
