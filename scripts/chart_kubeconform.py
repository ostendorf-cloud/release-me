# SPDX-License-Identifier: Apache-2.0
"""Checks that the rendered chart is valid Kubernetes, once with each file in ci/.

kubeconform keeps the schemas in .task/kubeconform. A schema that cannot be
downloaded is requested again after a pause. An invalid resource, a missing schema
and every other error fail at once.

Usage:
    python scripts/chart_kubeconform.py
"""

from __future__ import annotations

import json
import subprocess
import sys
import tempfile
import time
from collections.abc import Callable, Sequence
from pathlib import Path

ROOT = Path(__file__).resolve().parent.parent
CHART = ROOT / "charts" / "release-me"
CACHE = ROOT / ".task" / "kubeconform"
KUBERNETES_VERSION = "1.33.0"
# Both sources are pinned to a commit, because the cache is keyed by URL. It is one
# location, because kubeconform does not cache the 404 of a first one.
SCHEMAS = (
    "https://raw.githubusercontent.com/"
    '{{if eq .Group "gateway.networking.k8s.io"}}'
    "datreeio/CRDs-catalog/3b743852b824013b4c6f16fbe7668882adb3e9af/"
    "{{.Group}}/{{.ResourceKind}}_{{.ResourceAPIVersion}}"
    "{{else}}"
    "yannh/kubernetes-json-schema/d1c4696e4196b30341bd6831f1eaead0585ce936/"
    "{{.NormalizedKubernetesVersion}}-standalone{{.StrictSuffix}}/"
    "{{.ResourceKind}}{{.KindSuffix}}"
    "{{end}}.json"
)
PAUSES = (30, 60, 120, 240, 480)
# Without a connection kubeconform runs for minutes before it gives up.
RUN_LIMIT = 90
REFUSED = "failed downloading schema"

# Runs kubeconform once and returns its exit code, stdout and stderr.
Validate = Callable[[Sequence[Path]], tuple[int, str, str]]


def render(directory: Path) -> list[Path]:
    """Renders the chart once per values file in ci/."""
    rendered = []
    for values in sorted((CHART / "ci").glob("*-values.yaml")):
        result = subprocess.run(
            ["helm", "template", "site", str(CHART), "--values", str(values)],
            check=True,
            stdout=subprocess.PIPE,
            text=True,
        )
        target = directory / values.name
        target.write_text(result.stdout)
        rendered.append(target)
    if not rendered:
        raise ValueError(f"no values file in {CHART / 'ci'}")
    return rendered


def kubeconform(files: Sequence[Path]) -> tuple[int, str, str]:
    CACHE.mkdir(parents=True, exist_ok=True)
    command = [
        "kubeconform", "-strict", "-summary", "-output", "json",
        "-kubernetes-version", KUBERNETES_VERSION,
        "-cache", str(CACHE),
        "-schema-location", SCHEMAS,
        *map(str, files),
    ]  # fmt: skip
    try:
        result = subprocess.run(
            command, check=False, capture_output=True, text=True, timeout=RUN_LIMIT
        )
    except subprocess.TimeoutExpired:
        message = f"{REFUSED}: kubeconform did not finish in {RUN_LIMIT} seconds"
        report = {"resources": [{"status": "statusError", "msg": message}]}
        return 1, json.dumps(report), ""
    return result.returncode, result.stdout, result.stderr


def describe(resource: dict[str, str]) -> str:
    file = Path(resource["filename"]).name
    return f"{file}: {resource['kind']} {resource['name']}: {resource['msg']}"


def refused(resource: dict[str, str]) -> bool:
    return resource["status"] == "statusError" and resource["msg"].startswith(REFUSED)


def check(
    files: Sequence[Path], validate: Validate, sleep: Callable[[float], None]
) -> list[str]:
    """Returns one line per problem, after the pauses when only downloads failed."""
    for pause in (*PAUSES, None):
        code, stdout, stderr = validate(files)
        if code == 0:
            return []
        try:
            resources = json.loads(stdout)["resources"]
        except (ValueError, KeyError):
            resources = []
        if not resources:
            return [f"kubeconform failed: {(stderr or stdout).strip()}"]
        others = [entry for entry in resources if not refused(entry)]
        if others:
            return [describe(entry) for entry in others]
        downloads = sorted({entry["msg"] for entry in resources})
        if pause is None:
            return downloads
        print("\n".join(downloads), file=sys.stderr)
        print(f"next try in {pause} seconds", file=sys.stderr, flush=True)
        sleep(pause)
    raise AssertionError("unreachable")


def main() -> int:
    with tempfile.TemporaryDirectory() as directory:
        try:
            files = render(Path(directory))
        except (OSError, ValueError, subprocess.CalledProcessError) as error:
            print(f"chart_kubeconform: {error}", file=sys.stderr)
            return 1
        problems = check(files, kubeconform, time.sleep)
    for problem in problems:
        print(f"chart_kubeconform: {problem}", file=sys.stderr)
    if problems:
        return 1
    print(f"the chart is valid with {', '.join(file.name for file in files)}")
    return 0


if __name__ == "__main__":
    sys.exit(main())
