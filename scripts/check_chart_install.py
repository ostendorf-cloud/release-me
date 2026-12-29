# SPDX-License-Identifier: Apache-2.0
"""Installs the chart into a throwaway k3s cluster with the images built from this tree.

It builds the docs image and the landing image, starts k3s in one container, imports the images,
and installs the chart once for each layout of its values (every site at its own host, and one
host with paths). It waits until the pods are ready, runs `helm test`, and requests the pages of
both sites through their Services. The cluster has no ingress controller, so a request goes to
the Service with the path that the host would send. The pages must carry the public address of
the layout.

k3s enforces NetworkPolicy through kube-router, as production does, and kube-router lets a new
pod through a policy only after a gap of about two seconds. kind runs kindnet, which enforces
nothing, so a policy would never be tested there. In the layout with one host a probe pod of
another namespace must reach the site port and must not reach the metrics port. Then the chart is
upgraded with the hardening off, and `helm test` runs again. The cluster is removed at the end,
also after a failure. The engine must be allowed to run a privileged container.

Usage:
    python scripts/check_chart_install.py [--engine podman]
"""

from __future__ import annotations

import argparse
import contextlib
import json
import os
import platform
import re
import socket
import subprocess
import sys
import tempfile
import time
import urllib.error
import urllib.request
from collections.abc import Iterator, Sequence
from dataclasses import dataclass
from pathlib import Path

ROOT = Path(__file__).resolve().parent.parent
CHART = ROOT / "charts" / "release-me"
# The cluster image, by tag and digest. The tag is the Kubernetes version of `kubectl` in mise.toml.
K3S_IMAGE = (
    "rancher/k3s:v1.37.4-k3s1@sha256:"
    "df13d70f3ae9f8b4fc60516ef6c78d6f7da7367e41016611ed9a7f2e9b804f9a"
)
NAMESPACE = "release-me"
RELEASE = "site"
DOCS = "localhost/release-me-docs:local"
LANDING = "localhost/release-me-landing:local"


@dataclass(frozen=True)
class Expectation:
    """A request to a Service and the text that the answer must hold."""

    component: str
    path: str
    contains: str


# The first column is the component, the second the path below the Service (the path the host
# would send), the third text that proves the page carries the address of the layout.
LAYOUTS: dict[str, tuple[str, list[Expectation]]] = {
    "hosts": (
        "hosts-values.yaml",
        [
            Expectation("landing", "/en-US", "https://example.com/en-US"),
            Expectation(
                "landing", "/robots.txt", "Sitemap: https://example.com/sitemap.xml"
            ),
            Expectation(
                "docs",
                "/getting-started/what-is-release-me",
                "https://docs.example.com/getting-started",
            ),
            Expectation(
                "docs",
                "/robots.txt",
                "Sitemap: https://docs.example.com/sitemap_index.xml",
            ),
        ],
    ),
    "one-host": (
        "one-host-values.yaml",
        [
            Expectation("landing", "/en-US", "https://example.com/en-US"),
            Expectation(
                "landing",
                "/robots.txt",
                "Sitemap: https://example.com/docs/sitemap_index.xml",
            ),
            Expectation(
                "docs",
                "/docs/getting-started/what-is-release-me",
                "https://example.com/docs/getting-started",
            ),
            Expectation(
                "docs",
                "/docs/robots.txt",
                "Sitemap: https://example.com/docs/sitemap_index.xml",
            ),
            Expectation("docs", "/docs/", "/docs/getting-started/what-is-release-me"),
        ],
    ),
}


def build_commands(engine: str) -> list[list[str]]:
    """The builds of the two images, on the base image that their Containerfiles pin."""
    return [
        [engine, "build", "-f", "build/docs/Containerfile", "-t", DOCS, "."],
        [engine, "build", "-f", "build/landing/Containerfile", "-t", LANDING, "."],
    ]


def install_command(values_file: str) -> list[str]:
    """The helm install of one layout, with the local images and no pull."""
    command = [
        "helm", "upgrade", "--install", RELEASE, str(CHART), "--namespace", NAMESPACE,
        "--create-namespace", "--wait", "--rollback-on-failure", "--timeout", "180s",
        "--values", str(CHART / "ci" / values_file),
    ]  # fmt: skip
    # The cluster has no Gateway API CRDs. The HTTPRoutes are checked by the unit tests and by
    # kubeconform with the schemas of the CRDs.
    command += ["--set", "httpRouteEnabled=false"]
    for component, image in (("landing", LANDING), ("docs", DOCS)):
        repository, _, tag = image.rpartition(":")
        command += [
            "--set", f"{component}.imageRepository={repository}",
            "--set", f"{component}.imageTag={tag}",
            "--set", f"{component}.imagePullPolicy=Never",
        ]  # fmt: skip
    return command


def service_name(component: str) -> str:
    return f"{RELEASE}-release-me-{component}"


def diagnostic_commands(namespace: str) -> list[list[str]]:
    """What to print when `helm test` fails: the pods, their description with the events, the logs
    of every container, the events of the namespace and the policies of the cluster."""
    base = ["kubectl", "--namespace", namespace]
    return [
        [*base, "get", "pods", "--output", "wide"],
        [*base, "describe", "pods"],
        [*base, "logs", "--selector", "app.kubernetes.io/instance=" + RELEASE,
         "--all-containers", "--prefix", "--ignore-errors", "--tail", "100"],
        [*base, "get", "events", "--sort-by", ".lastTimestamp"],
        ["kubectl", "get", "pods,networkpolicies", "--all-namespaces", "--output", "wide"],
    ]  # fmt: skip


def diagnose() -> None:
    """Prints the state of the cluster. A command that fails is skipped."""
    for command in diagnostic_commands(NAMESPACE):
        print("== diagnosis:", " ".join(command), flush=True)
        print(run(command, check=False), flush=True)


def missing(
    expectations: Sequence[Expectation], answers: dict[Expectation, str]
) -> list[str]:
    """The expectations that an answer does not meet."""
    return [
        f"{e.component} {e.path}: the answer does not hold {e.contains!r}"
        for e in expectations
        if e.contains not in answers.get(e, "")
    ]


def run(
    command: Sequence[str], check: bool = True, env: dict[str, str] | None = None
) -> str:
    print("+", " ".join(command), flush=True)
    result = subprocess.run(
        list(command),
        cwd=ROOT,
        check=False,
        text=True,
        capture_output=True,
        env={**os.environ, **(env or {})},
    )
    if check and result.returncode != 0:
        raise RuntimeError(f"{command[0]} failed: {result.stdout}{result.stderr}")
    return result.stdout


def retry(
    command: Sequence[str], attempts: int, delay: float = 2.0, empty: bool = False
) -> str:
    """Runs a command until it exits 0 with output (with `empty`, without output), at most
    `attempts` times, and returns the output. The last failure raises."""
    for attempt in range(attempts):
        result = subprocess.run(
            list(command), cwd=ROOT, check=False, text=True, capture_output=True
        )
        if result.returncode == 0 and bool(result.stdout.strip()) != empty:
            return result.stdout
        if attempt == attempts - 1:
            raise RuntimeError(
                f"{command[0]} did not succeed in {attempts} attempts: "
                f"{result.stdout}{result.stderr}"
            )
        time.sleep(delay)
    raise RuntimeError("no attempts")


def cluster_name(pid: int) -> str:
    return f"release-me-chart-{pid}"


def cluster_command(engine: str, name: str, port: int) -> list[str]:
    """Starts k3s in a privileged container, with the API on a port of the loopback address."""
    return [
        engine, "run", "--detach", "--name", name, "--privileged",
        "--tmpfs", "/run", "--tmpfs", "/var/run",
        "--publish", f"127.0.0.1:{port}:6443", K3S_IMAGE, "server",
        "--disable=traefik", "--disable=servicelb", "--disable=metrics-server",
        "--tls-san=127.0.0.1", "--write-kubeconfig-mode=644",
    ]  # fmt: skip


PLATFORMS = {"x86_64": "amd64", "amd64": "amd64", "arm64": "arm64", "aarch64": "arm64"}


def save_command(engine: str, image: str, archive: str, machine: str) -> list[str]:
    """Saves an image as an archive. Docker saves all platforms of an image unless told one."""
    command = [engine, "save", "--output", archive]
    if engine == "docker" and machine.lower() in PLATFORMS:
        command += ["--platform", f"linux/{PLATFORMS[machine.lower()]}"]
    return [*command, image]


def import_commands(engine: str, name: str, archive: str, stem: str) -> list[list[str]]:
    """Copies an archive into the cluster container and imports it into containerd."""
    target = f"/tmp/{stem}.tar"
    return [
        [engine, "cp", archive, f"{name}:{target}"],
        [engine, "exec", name, "ctr", "--namespace", "k8s.io", "images", "import", target],
    ]  # fmt: skip


def kubeconfig_text(raw: str, port: int) -> str:
    return raw.replace("https://127.0.0.1:6443", f"https://127.0.0.1:{port}")


def free_port() -> int:
    with socket.socket() as sock:
        sock.bind(("127.0.0.1", 0))
        return int(sock.getsockname()[1])


@contextlib.contextmanager
def port_forward(component: str) -> Iterator[int]:
    port = free_port()
    process = subprocess.Popen(
        [
            "kubectl",
            "--namespace",
            NAMESPACE,
            "port-forward",
            f"service/{service_name(component)}",
            f"{port}:3000",
        ],
        stdout=subprocess.DEVNULL,
    )
    try:
        deadline = time.monotonic() + 30
        while time.monotonic() < deadline:
            with (
                contextlib.suppress(OSError),
                socket.create_connection(("127.0.0.1", port), timeout=1),
            ):
                break
            time.sleep(0.3)
        yield port
    finally:
        process.terminate()
        process.wait(timeout=10)


def get(port: int, path: str) -> str:
    """The body of an answer. A failing answer names the path."""
    deadline = time.monotonic() + 30
    while True:
        try:
            with urllib.request.urlopen(
                f"http://127.0.0.1:{port}{path}", timeout=5
            ) as response:
                return response.read().decode("utf-8", "replace")
        except urllib.error.URLError, OSError:
            if time.monotonic() > deadline:
                raise
            time.sleep(0.5)


def check_layout(name: str) -> list[str]:
    values, expectations = LAYOUTS[name]
    run(install_command(values))
    helm_test()
    answers: dict[Expectation, str] = {}
    for component in ("landing", "docs"):
        with port_forward(component) as port:
            for expectation in expectations:
                if expectation.component == component:
                    answers[expectation] = get(port, expectation.path)
    run(["helm", "uninstall", RELEASE, "--namespace", NAMESPACE, "--wait"])
    return [f"{name}: {finding}" for finding in missing(expectations, answers)]


WRONG_PORT = 3999
PROBE_POD = "policy-probe"


def break_service_command(component: str) -> list[str]:
    """Points the Service of a component at a port where nothing listens."""
    ports = [
        {"name": "http", "port": 3000, "protocol": "TCP", "targetPort": WRONG_PORT}
    ]
    patch = json.dumps({"spec": {"ports": ports}}, separators=(",", ":"))
    return [
        "kubectl", "--namespace", NAMESPACE, "patch", "service", service_name(component),
        "--type", "merge", "--patch", patch,
    ]  # fmt: skip


def test_image_of(values: str) -> str:
    """Read the chart's flat testImage mapping, including its required default pin."""
    part = r"[a-z0-9]+(?:(?:[.]|__?|-+)[a-z0-9]+)*"
    patterns = {
        "repository": rf"(?:{part}:[0-9]+/)?{part}(?:/{part})*",
        "tag": r"[a-zA-Z0-9_][a-zA-Z0-9_.-]{0,127}",
        "digest": r"sha256:[0-9a-f]{64}",
    }
    fields: dict[str, str] = {}
    start = 0
    previous = ""
    for number, line in enumerate(values.splitlines(), 1):
        line = re.sub(r"\s+#.*$", "", line).rstrip()
        if not line or line.startswith("#"):
            continue
        if not start:
            if line == "testImage:":
                start = number
            continue
        if not line.startswith(" "):
            break
        if line.startswith("   ") and previous in patterns:
            raise ValueError(
                f"{number}: unexpected continuation of testImage.{previous}"
            )
        key, _, raw = line[2:].partition(":")
        previous = key
        if not line.startswith("  ") or key not in patterns:
            continue
        if key in fields:
            raise ValueError(f"{number}: duplicate testImage.{key}")
        value = raw.strip()
        if value in ("~", "null", "Null", "NULL"):
            raise ValueError(f"{number}: invalid testImage.{key}")
        if value.startswith(("'", '"')) and value.endswith(value[0]):
            value = value[1:-1]
        if not raw.startswith((" ", "\t")) or not re.fullmatch(patterns[key], value):
            raise ValueError(f"{number}: invalid testImage.{key}")
        fields[key] = value
    if not start:
        raise ValueError("missing testImage block")
    for key in patterns:
        if key not in fields:
            raise ValueError(f"{start}: missing testImage.{key}")
    return f"{fields['repository']}:{fields['tag']}@{fields['digest']}"


def policy_probe_command(image: str) -> list[str]:
    """A pod of the namespace `default` that requests the site port, which the policy allows,
    and the metrics port, which only the namespace `monitoring` may reach."""
    site = f"http://{service_name('landing')}.{NAMESPACE}:3000/healthz"
    metrics = f"http://{service_name('landing')}-metrics.{NAMESPACE}:9091/metrics"
    # The site request retries because kube-router lets a new pod through only after a gap. The
    # metrics request counts as blocked only on a timeout (28) or a refusal (7): a DNS error or
    # any HTTP answer is not the policy at work.
    script = (
        "curl --silent --output /dev/null --max-time 5 --retry 15 --retry-delay 2 "
        f"--retry-all-errors --fail {site} && echo open; "
        f"curl --silent --output /dev/null --max-time 5 {metrics}; rc=$?; "
        'if [ "$rc" -eq 28 ] || [ "$rc" -eq 7 ]; then echo blocked; '
        'else echo "metrics curl exit $rc"; fi'
    )
    return [
        "kubectl", "run", PROBE_POD, "--namespace", "default", "--restart=Never",
        "--image", image, "--command", "--", "sh", "-c", script,
    ]  # fmt: skip


def probe_output_commands() -> list[list[str]]:
    """Waits until the probe pod has finished, reads its log and deletes it. The output is read
    from the log: `kubectl run --rm --stdin` attaches to the pod and loses the lines that the pod
    prints after the first one."""
    base = ["kubectl", "--namespace", "default"]
    return [
        [*base, "wait", "--for=jsonpath={.status.phase}=Succeeded",
         f"pod/{PROBE_POD}", "--timeout", "120s"],
        [*base, "logs", PROBE_POD],
        [*base, "delete", "pod", PROBE_POD, "--ignore-not-found", "--wait"],
    ]  # fmt: skip


def upgrade_command(values_file: str) -> list[str]:
    """The upgrade of the installed release with the hardening off."""
    return [
        "helm", "upgrade", RELEASE, str(CHART), "--namespace", NAMESPACE, "--reuse-values",
        "--wait", "--rollback-on-failure", "--timeout", "180s",
        "--values", str(CHART / "ci" / values_file),
    ]  # fmt: skip


def terminating_pods_command() -> list[str]:
    """Lists the pods of the release that are being deleted. It prints nothing when none is."""
    return [
        "kubectl", "--namespace", NAMESPACE, "get", "pods",
        "--selector", f"app.kubernetes.io/instance={RELEASE}",
        "--output", "jsonpath={.items[?(@.metadata.deletionTimestamp)].metadata.name}",
    ]  # fmt: skip


def settle_after_upgrade() -> None:
    """Waits until the old pods of the upgrade are gone. `helm upgrade --wait` returns when the
    new pods are ready, and a request to the Service may still reach a pod that is terminating
    and hang. Then it pauses, because kube-router lets new endpoints through a policy only after
    a gap of about two seconds."""
    retry(terminating_pods_command(), 60, empty=True)
    time.sleep(5)


def helm_test() -> None:
    """Runs `helm test`. A failure prints the state of the cluster first."""
    command = ["helm", "test", RELEASE, "--namespace", NAMESPACE]
    try:
        run([*command, "--timeout", "120s", "--logs"])
    except RuntimeError:
        diagnose()
        raise


def check_policy(image: str) -> list[str]:
    """The policy lets a pod of another namespace reach the site port and not the metrics port.
    Then the chart is upgraded with the hardening off and tested again."""
    values, _ = LAYOUTS["one-host"]
    run(install_command(values))
    findings: list[str] = []
    try:
        run(policy_probe_command(image))
        wait, logs, delete = probe_output_commands()
        try:
            run(wait)
            output = run(logs)
        finally:
            run(delete, check=False)
        print(f"policy probe: {output.strip()}", flush=True)
        if "open" not in output:
            findings.append(
                "policy: a pod of another namespace did not reach the site port"
            )
        if "blocked" not in output:
            findings.append(
                "policy: a pod of another namespace reached the metrics port"
            )
        run(upgrade_command("hardening-off-values.yaml"))
        settle_after_upgrade()
        helm_test()
    finally:
        run(
            ["helm", "uninstall", RELEASE, "--namespace", NAMESPACE, "--wait"],
            check=False,
        )
    return findings


def check_negative() -> list[str]:
    """The test must fail when a Service points nowhere, or it proves nothing."""
    values, _ = LAYOUTS["one-host"]
    run(install_command(values))
    run(break_service_command("landing"))
    findings: list[str] = []
    try:
        run(
            [
                "helm",
                "test",
                RELEASE,
                "--namespace",
                NAMESPACE,
                "--timeout",
                "180s",
                "--logs",
            ]
        )
        findings.append(
            "negative: helm test passed although the Service of the landing page points nowhere"
        )
    except RuntimeError as error:
        print(f"negative: helm test failed as it must:\n{error}")
    run(["helm", "uninstall", RELEASE, "--namespace", NAMESPACE, "--wait"])
    return findings


def main(argv: Sequence[str]) -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--engine", default="podman")
    args = parser.parse_args(argv)
    values = CHART / "values.yaml"
    try:
        probe_image = test_image_of(values.read_text(encoding="utf-8"))
    except (OSError, UnicodeDecodeError) as error:
        reason = error.strerror if isinstance(error, OSError) else str(error)
        print(f"{values}: cannot read testImage: {reason}", file=sys.stderr)
        return 1
    except ValueError as error:
        print(f"{values}: {error}", file=sys.stderr)
        return 1
    engine = args.engine
    for command in build_commands(engine):
        run(command)
    name = cluster_name(os.getpid())
    port = free_port()
    findings: list[str] = []
    try:
        with tempfile.TemporaryDirectory() as tmp:
            run(cluster_command(engine, name, port))
            raw = retry([engine, "exec", name, "cat", "/etc/rancher/k3s/k3s.yaml"], 60)
            kubeconfig = Path(tmp) / "kubeconfig"
            kubeconfig.write_text(kubeconfig_text(raw, port))
            os.environ["KUBECONFIG"] = str(kubeconfig)
            ready = ["kubectl", "wait", "--for=condition=Ready", "node", "--all"]
            retry([*ready, "--timeout=10s"], 30)
            for image in (DOCS, LANDING):
                stem = image.split("/")[-1].replace(":", "_")
                archive = str(Path(tmp) / f"{stem}.tar")
                run(save_command(engine, image, archive, platform.machine()))
                for command in import_commands(engine, name, archive, stem):
                    run(command)
            for layout in LAYOUTS:
                findings += check_layout(layout)
            findings += check_policy(probe_image)
            findings += check_negative()
    except RuntimeError:
        logs = run([engine, "logs", "--tail", "40", name], check=False)
        print(logs, file=sys.stderr)
        raise
    finally:
        run([engine, "rm", "--force", "--volumes", name], check=False)
    for finding in findings:
        print(f"chart install: {finding}", file=sys.stderr)
    print("chart install:", "failed" if findings else "ok")
    return 1 if findings else 0


if __name__ == "__main__":
    sys.exit(main(sys.argv[1:]))
