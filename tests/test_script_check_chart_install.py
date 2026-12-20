# SPDX-License-Identifier: Apache-2.0
"""Tests of the pure parts of the chart install check."""

import re
import sys
import tomllib
import unittest
from pathlib import Path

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


class Probe(unittest.TestCase):
    def test_the_probe_runs_in_another_namespace_against_the_metrics_port(self) -> None:
        command = chart_install.policy_probe_command(chart_install.TEST_IMAGE)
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

    def test_the_test_image_of_the_probe_is_the_test_image_of_the_chart(self) -> None:
        values = (chart_install.CHART / "values.yaml").read_text()
        block = values[values.index("\ntestImage:") :]
        fields = {}
        for key in ("repository", "tag", "digest"):
            match = re.search(rf'^  {key}: "?([^"\n]+)"?$', block, re.MULTILINE)
            assert match is not None, key
            fields[key] = match.group(1)
        self.assertEqual(
            chart_install.TEST_IMAGE,
            f"{fields['repository']}:{fields['tag']}@{fields['digest']}",
        )

    def test_the_probe_output_is_read_from_the_log_of_a_finished_pod(self) -> None:
        command = chart_install.policy_probe_command(chart_install.TEST_IMAGE)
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
