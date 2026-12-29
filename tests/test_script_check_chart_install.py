# SPDX-License-Identifier: Apache-2.0
"""Tests of the pure parts of the chart install check."""

import io
import os
import sys
import tempfile
import tomllib
import unittest
from contextlib import redirect_stderr, redirect_stdout
from pathlib import Path
from unittest.mock import patch

ROOT = Path(__file__).resolve().parent.parent
sys.path.insert(0, str(ROOT / "scripts"))

import check_chart_install as chart_install


class Layouts(unittest.TestCase):
    def test_both_layouts_have_a_values_file_that_exists(self) -> None:
        for values, _ in chart_install.LAYOUTS.values():
            self.assertTrue((chart_install.CHART / "ci" / values).is_file(), values)

    def test_every_layout_asks_both_sites(self) -> None:
        for _, expectations in chart_install.LAYOUTS.values():
            self.assertEqual({e.component for e in expectations}, {"landing", "docs"})


class NegativeCase(unittest.TestCase):
    def test_the_patch_points_the_service_at_a_port_without_a_listener(self) -> None:
        command = chart_install.break_service_command("landing")
        self.assertIn(chart_install.service_name("landing"), command)
        self.assertIn(f'"targetPort":{chart_install.WRONG_PORT}', command[-1])
        self.assertNotEqual(chart_install.WRONG_PORT, 3000)


class Diagnosis(unittest.TestCase):
    def test_a_failed_test_prints_the_pods_their_description_and_their_logs(
        self,
    ) -> None:
        commands = [" ".join(c) for c in chart_install.diagnostic_commands("ns")]
        self.assertTrue(any(c.endswith("get pods --output wide") for c in commands))
        self.assertTrue(any("describe pods" in c for c in commands))
        self.assertTrue(any("logs" in c and "--all-containers" in c for c in commands))
        self.assertTrue(any("get events" in c for c in commands))
        self.assertTrue(
            any("get pods,networkpolicies --all-namespaces" in c for c in commands)
        )
        self.assertTrue(
            all("--namespace ns" in c or "--all-namespaces" in c for c in commands)
        )


class Commands(unittest.TestCase):
    def test_the_install_uses_the_local_images_and_never_pulls(self) -> None:
        command = chart_install.install_command("hosts-values.yaml")
        self.assertIn("landing.imagePullPolicy=Never", command)
        self.assertIn("docs.imageTag=local", command)
        self.assertIn("landing.imageRepository=localhost/release-me-landing", command)

    def test_the_install_leaves_out_the_httproutes_that_the_cluster_cannot_hold(
        self,
    ) -> None:
        self.assertIn(
            "httpRouteEnabled=false", chart_install.install_command("hosts-values.yaml")
        )

    def test_the_site_images_are_built_on_the_base_of_their_containerfiles(
        self,
    ) -> None:
        commands = chart_install.build_commands("podman")
        self.assertEqual(len(commands), 2)
        for command in commands:
            self.assertNotIn("--build-arg", command)
            self.assertEqual(command[-1], ".")


class Cluster(unittest.TestCase):
    def test_k3s_is_pinned_by_tag_and_digest(self) -> None:
        self.assertRegex(
            chart_install.K3S_IMAGE, r"^rancher/k3s:v[\d.]+-k3s\d@sha256:[0-9a-f]{64}$"
        )

    def test_the_k3s_version_is_the_kubectl_version_of_mise(self) -> None:
        mise = tomllib.loads((ROOT / "mise.toml").read_text())
        kubectl = mise["tools"]["kubectl"]
        version = kubectl["version"] if isinstance(kubectl, dict) else kubectl
        tag = chart_install.K3S_IMAGE.split(":")[1].split("-")[0]
        self.assertEqual(tag, f"v{version}")

    def test_the_cluster_is_privileged_on_localhost_without_traefik_servicelb_and_metrics_server(
        self,
    ) -> None:
        command = chart_install.cluster_command("docker", "c1", 40000)
        self.assertIn("--privileged", command)
        self.assertIn("127.0.0.1:40000:6443", command)
        for flag in ("traefik", "servicelb", "metrics-server"):
            self.assertIn(f"--disable={flag}", command)

    def test_the_cluster_name_carries_the_pid(self) -> None:
        self.assertEqual(chart_install.cluster_name(42), "release-me-chart-42")

    def test_the_save_names_one_platform_for_docker_only(self) -> None:
        cases = [
            ("docker", "x86_64", ["--platform", "linux/amd64"]),
            ("docker", "aarch64", ["--platform", "linux/arm64"]),
            ("docker", "arm64", ["--platform", "linux/arm64"]),
            ("podman", "x86_64", None),
        ]
        for engine, machine, platform_flag in cases:
            with self.subTest(engine=engine, machine=machine):
                command = chart_install.save_command(
                    engine, "img:1", "/t/a.tar", machine
                )
                self.assertEqual(command[-1], "img:1")
                self.assertEqual(command[:4], [engine, "save", "--output", "/t/a.tar"])
                if platform_flag is None:
                    self.assertNotIn("--platform", command)
                else:
                    self.assertEqual(command[4:6], platform_flag)

    def test_the_images_are_imported_into_the_k8s_io_namespace_of_containerd(
        self,
    ) -> None:
        copy, load = chart_install.import_commands("docker", "c1", "/t/a.tar", "a")
        self.assertEqual(copy, ["docker", "cp", "/t/a.tar", "c1:/tmp/a.tar"])
        self.assertEqual(
            load,
            [
                "docker",
                "exec",
                "c1",
                "ctr",
                "--namespace",
                "k8s.io",
                "images",
                "import",
                "/tmp/a.tar",
            ],
        )

    def test_the_kubeconfig_points_at_the_published_port(self) -> None:
        raw = "server: https://127.0.0.1:6443\n"
        self.assertEqual(
            chart_install.kubeconfig_text(raw, 41234),
            "server: https://127.0.0.1:41234\n",
        )


class ProbeImage(unittest.TestCase):
    def setUp(self) -> None:
        chart = Path(self.enterContext(tempfile.TemporaryDirectory()))
        self.values = chart / "values.yaml"
        self.enterContext(patch.object(chart_install, "CHART", chart))
        self.enterContext(patch.dict(os.environ))
        self.enterContext(patch.object(chart_install, "free_port", return_value=6443))
        self.enterContext(patch.object(chart_install, "retry", return_value=""))
        self.enterContext(patch.object(chart_install, "check_layout", return_value=[]))
        self.enterContext(
            patch.object(chart_install, "check_negative", return_value=[])
        )
        self.enterContext(patch.object(chart_install, "settle_after_upgrade"))
        self.run_command = self.enterContext(
            patch.object(chart_install, "run", return_value="open\nblocked")
        )
        self.enterContext(redirect_stdout(io.StringIO()))

    def test_tag_and_digest_edits_reach_both_requests_in_one_pod(self) -> None:
        for engine in ("docker", "podman"):
            for tag, digest in (
                ("8.1", "a" * 64),
                ("8.1", "b" * 64),
                ("8.2", "a" * 64),
            ):
                with self.subTest(engine=engine, tag=tag, digest=digest):
                    self.values.write_text(
                        "testImage: # Helm test pod\n"
                        "  repository: registry.example.org/tools/curl\n"
                        "  # The release tag\n"
                        f"  tag: '{tag}' # pinned below\n"
                        f'  digest: "sha256:{digest}"\n'
                        "image:\n  tag: latest\n",
                        encoding="utf-8",
                    )
                    self.run_command.reset_mock()
                    self.assertEqual(chart_install.main(["--engine", engine]), 0)
                    [pod] = [
                        call.args[0]
                        for call in self.run_command.call_args_list
                        if call.args[0][:2] == ["kubectl", "run"]
                    ]
                    self.assertEqual(
                        pod[pod.index("--image") + 1],
                        f"registry.example.org/tools/curl:{tag}@sha256:{digest}",
                    )
                    self.assertIn(":3000/healthz", pod[-1])
                    self.assertIn(":9091/metrics", pod[-1])

    def test_quoted_nulls_remain_literal_image_parts(self) -> None:
        digest = "sha256:" + "a" * 64
        values = (
            f'testImage:\n  repository: "null"\n  tag: "null"\n  digest: {digest}\n'
        )
        self.assertEqual(chart_install.test_image_of(values), f"null:null@{digest}")

    def test_invalid_pins_stop_before_build(self) -> None:
        digest = "sha256:" + "a" * 64
        fields = {"repository": "curlimages/curl", "tag": "8.1", "digest": digest}
        cases = {
            "repository": ["bad path", "curl//curl", "curl@sha256:abc", "curl:old"],
            "tag": ["8.1 extra", "8.1\n    extra", "'8.1'junk", "8.1@other", '"8.1'],
            "digest": [
                digest[:-1],
                digest + "a",
                digest[:-1] + "g",
                digest[7:],
                "sha256:" + digest,
                f'"{digest}" extra',
                digest + "#junk",
            ],
        }
        self.assert_invalid("image:\n  tag: latest\n", "testImage")
        nulls = ("~", "null", "Null", "NULL")
        for field, invalid in cases.items():
            for value in (None, "", '""', *nulls, *invalid):
                with self.subTest(field=field, value=value):
                    lines = ["image:", f"  {field}: {fields[field]}", "testImage:"]
                    for key, valid in fields.items():
                        if key != field:
                            lines.append(f"  {key}: {valid}")
                        elif value is not None:
                            lines.append(f"  {field}: {value}")
                    lines.extend(["other:", f"  {field}: {fields[field]}"])
                    diagnostic = field
                    if value in nulls:
                        line = 4 + list(fields).index(field)
                        diagnostic = f"{line}: invalid testImage.{field}"
                    self.assert_invalid("\n".join(lines), diagnostic)
        self.assert_invalid(
            f"testImage:\n  repository: curl\n  tag: latest\n  nested:\n    digest: {digest}",
            "digest",
        )

    def assert_invalid(self, values: str, field: str) -> None:
        self.values.write_text(values, encoding="utf-8")
        self.assert_failure(field)

    def test_missing_values_stop_before_build(self) -> None:
        self.assert_failure("cannot read testImage")

    def test_invalid_utf8_stops_before_build(self) -> None:
        self.values.write_bytes(b"testImage:\n  repository: curl\xff\n")
        self.assert_failure("cannot read testImage")

    def assert_failure(self, field: str) -> None:
        self.run_command.reset_mock()
        with redirect_stderr(io.StringIO()) as errors:
            self.assertEqual(chart_install.main([]), 1)
        [message] = errors.getvalue().splitlines()
        self.assertIn(str(self.values), message)
        self.assertIn(field, message)
        self.run_command.assert_not_called()


class Probe(unittest.TestCase):
    def test_the_probe_runs_in_another_namespace_against_the_metrics_port(self) -> None:
        command = chart_install.policy_probe_command("curlimages/curl:latest")
        self.assertEqual(command[command.index("--namespace") + 1], "default")
        script = command[-1]
        self.assertIn(chart_install.service_name("landing") + "-metrics", script)
        self.assertIn(":9091/", script)
        self.assertIn("echo open", script)
        self.assertIn("echo blocked", script)
        # Only a timeout (28) or a refusal (7) is the policy. Any other exit is reported.
        # `--fail` stays off the metrics request, so an HTTP answer is never "blocked".
        self.assertIn('[ "$rc" -eq 28 ] || [ "$rc" -eq 7 ]', script)
        self.assertIn("metrics curl exit $rc", script)
        metrics_request = script.split("; ")[1]
        self.assertNotIn("--fail", metrics_request)

    def test_the_probe_output_is_read_from_the_log_of_a_finished_pod(self) -> None:
        command = chart_install.policy_probe_command("curlimages/curl:latest")
        self.assertNotIn("--rm", command)
        self.assertNotIn("--stdin", command)
        wait, logs, delete = chart_install.probe_output_commands()
        self.assertIn("--for=jsonpath={.status.phase}=Succeeded", wait)
        self.assertEqual(logs[-2:], ["logs", chart_install.PROBE_POD])
        self.assertIn("--ignore-not-found", delete)


class Upgrade(unittest.TestCase):
    def test_the_upgrade_switches_the_hardening_off_and_rolls_back_on_failure(
        self,
    ) -> None:
        command = chart_install.upgrade_command("hardening-off-values.yaml")
        self.assertEqual(command[:2], ["helm", "upgrade"])
        self.assertIn("--reuse-values", command)
        self.assertIn("--rollback-on-failure", command)
        self.assertTrue(command[-1].endswith("ci/hardening-off-values.yaml"))

    def test_the_test_waits_for_the_old_pods_of_the_upgrade_to_be_gone(self) -> None:
        command = chart_install.terminating_pods_command()
        self.assertIn(f"app.kubernetes.io/instance={chart_install.RELEASE}", command)
        self.assertIn("deletionTimestamp", command[-1])
        self.assertIn("--namespace", command)

    def test_the_install_rolls_back_on_failure(self) -> None:
        command = chart_install.install_command("hosts-values.yaml")
        self.assertIn("--rollback-on-failure", command)
        self.assertIn("--wait", command)


class Retry(unittest.TestCase):
    def test_a_command_is_retried_until_its_output_has_the_wanted_form(self) -> None:
        cases = [
            ("echo ready", False, "ready\n"),
            ("true", True, ""),
        ]
        for script, empty, expected in cases:
            with self.subTest(script=script, empty=empty):
                result = chart_install.retry(
                    ["sh", "-c", script], 1, delay=0, empty=empty
                )
                self.assertEqual(result, expected)

    def test_a_command_with_the_wrong_form_of_output_raises_after_the_attempts(
        self,
    ) -> None:
        for script, empty in (("true", False), ("echo busy", True)):
            with (
                self.subTest(script=script, empty=empty),
                self.assertRaises(RuntimeError),
            ):
                chart_install.retry(["sh", "-c", script], 2, delay=0, empty=empty)


class Missing(unittest.TestCase):
    def test_an_answer_without_the_text_is_reported(self) -> None:
        expectation = chart_install.Expectation("docs", "/x", "https://example.com/x")
        self.assertEqual(
            len(chart_install.missing([expectation], {expectation: "nothing"})), 1
        )
        self.assertEqual(
            chart_install.missing(
                [expectation], {expectation: "see https://example.com/x"}
            ),
            [],
        )
        self.assertEqual(len(chart_install.missing([expectation], {})), 1)


if __name__ == "__main__":
    unittest.main()
