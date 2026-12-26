# SPDX-License-Identifier: Apache-2.0
"""Tests of the chart check with fake kubeconform results and pauses."""

import io
import json
import subprocess
import sys
import tempfile
import unittest
from contextlib import redirect_stderr
from pathlib import Path
from unittest.mock import Mock, patch

ROOT = Path(__file__).resolve().parent.parent
sys.path.insert(0, str(ROOT / "scripts"))

import chart_kubeconform as chart

FILES = [Path("hosts-values.yaml"), Path("minimal-values.yaml")]
URL = "https://schemas.example.org/v1.33.0-standalone-strict/service-v1.json"
DOWNLOAD = {
    "filename": str(FILES[0]),
    "kind": "Service",
    "name": "site-docs",
    "status": "statusError",
    "msg": f"failed downloading schema at {URL}: giving up after 3 attempt(s)",
}
SUCCESS = (0, '{"resources": []}', "")


def failure(*resources: dict[str, str]) -> tuple[int, str, str]:
    return 1, json.dumps({"resources": resources}), ""


class ChartCheck(unittest.TestCase):
    def setUp(self) -> None:
        self.pauses: list[float] = []
        self.enterContext(redirect_stderr(io.StringIO()))

    def test_a_failed_download_is_retried_once_if_the_next_run_passes(self) -> None:
        validate = Mock(side_effect=[failure(DOWNLOAD), SUCCESS])
        self.assertEqual(chart.check(FILES, validate, self.pauses.append), [])
        self.assertEqual(self.pauses, [30])

    def test_the_last_failed_download_names_the_schema(self) -> None:
        validate = Mock(side_effect=[failure(DOWNLOAD)] * 6)
        problems = chart.check(FILES, validate, self.pauses.append)
        self.assertEqual(problems, [DOWNLOAD["msg"]])
        self.assertEqual(self.pauses, [30, 60, 120, 240, 480])
        self.assertEqual(validate.call_count, 6)

    def test_chart_errors_fail_at_once_even_when_a_download_fails(self) -> None:
        for status, message in [
            ("statusInvalid", "replicas: expected integer, but got string"),
            ("statusError", "could not find schema for Deployment"),
        ]:
            resource = {
                "filename": str(FILES[1]),
                "kind": "Deployment",
                "name": "site-landing",
                "status": status,
                "msg": message,
            }
            for resources in [(resource,), (DOWNLOAD, resource)]:
                with self.subTest(status=status, resources=len(resources)):
                    validate = Mock(side_effect=[failure(*resources)])
                    self.assertEqual(
                        chart.check(FILES, validate, self.pauses.append),
                        [f"minimal-values.yaml: Deployment site-landing: {message}"],
                    )
                    self.assertEqual(self.pauses, [])

    def test_a_cache_error_without_json_fails_at_once(self) -> None:
        validate = Mock(side_effect=[(1, "", "failed opening cache folder\n")])
        self.assertEqual(
            chart.check(FILES, validate, self.pauses.append),
            ["kubeconform failed: failed opening cache folder"],
        )
        self.assertEqual(self.pauses, [])

    def test_a_timeout_counts_as_a_failed_download(self) -> None:
        timeout = subprocess.TimeoutExpired("kubeconform", 90)
        success = subprocess.CompletedProcess(["kubeconform"], *SUCCESS)
        with (
            tempfile.TemporaryDirectory() as directory,
            patch.object(chart, "CACHE", Path(directory) / "schemas"),
            patch.object(subprocess, "run", side_effect=[timeout, success]) as run,
        ):
            self.assertEqual(
                chart.check(FILES, chart.kubeconform, self.pauses.append), []
            )
            self.assertTrue(chart.CACHE.is_dir())
            self.assertEqual(run.call_args.kwargs["timeout"], 90)
            self.assertEqual(self.pauses, [30])


if __name__ == "__main__":
    unittest.main()
