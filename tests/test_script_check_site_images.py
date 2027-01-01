# SPDX-License-Identifier: Apache-2.0
"""Tests of the findings of the image check. They run without a container engine."""

import sys
import unittest
from pathlib import Path
from unittest import mock

ROOT = Path(__file__).resolve().parent.parent
sys.path.insert(0, str(ROOT / "scripts"))

import check_site_images as image_check

GOOD_CONFIG = {
    "User": "65532:65532",
    "Entrypoint": ["/static-server"],
    "Labels": {name: "x" for name in image_check.REQUIRED_LABELS},
}
GOOD_CONTAINER = {
    "HostConfig": {
        "ReadonlyRootfs": True,
        "SecurityOpt": ["no-new-privileges"],
        "NetworkMode": "none",
    },
    "EffectiveCaps": None,
    "BoundingCaps": None,
}
GOOD_HEADERS = {
    "Content-Security-Policy": "default-src 'self'; object-src 'none'; frame-ancestors 'none'",
    "X-Content-Type-Options": "nosniff",
    "Referrer-Policy": "same-origin",
    "Cross-Origin-Opener-Policy": "same-origin",
}


class ImageFindings(unittest.TestCase):
    def test_a_good_image_has_none(self) -> None:
        self.assertEqual(image_check.image_findings(GOOD_CONFIG), [])

    def test_root_is_found(self) -> None:
        findings = image_check.image_findings({**GOOD_CONFIG, "User": ""})
        self.assertEqual(len(findings), 1)
        self.assertIn("runs as", findings[0])

    def test_a_shell_entrypoint_is_found(self) -> None:
        findings = image_check.image_findings(
            {**GOOD_CONFIG, "Entrypoint": ["/bin/sh"]}
        )
        self.assertIn("entrypoint", findings[0])

    def test_a_missing_label_is_found(self) -> None:
        labels = dict(GOOD_CONFIG["Labels"])
        del labels["org.opencontainers.image.licenses"]
        findings = image_check.image_findings({**GOOD_CONFIG, "Labels": labels})
        self.assertEqual(
            findings, ["the label org.opencontainers.image.licenses is missing"]
        )


class ContainerFindings(unittest.TestCase):
    def test_a_hardened_container_has_none(self) -> None:
        self.assertEqual(image_check.container_findings(GOOD_CONTAINER, True), [])

    def test_a_writable_file_system_is_found(self) -> None:
        host = {**GOOD_CONTAINER["HostConfig"], "ReadonlyRootfs": False}
        findings = image_check.container_findings(
            {**GOOD_CONTAINER, "HostConfig": host}, True
        )
        self.assertEqual(findings, ["the root file system is writable"])

    def test_capabilities_are_found(self) -> None:
        findings = image_check.container_findings(
            {**GOOD_CONTAINER, "BoundingCaps": ["CAP_KILL"]}, True
        )
        self.assertEqual(findings, ["the container holds capabilities"])

    def test_privilege_gain_is_found(self) -> None:
        host = {**GOOD_CONTAINER["HostConfig"], "SecurityOpt": []}
        findings = image_check.container_findings(
            {**GOOD_CONTAINER, "HostConfig": host}, True
        )
        self.assertEqual(findings, ["the container may gain privileges"])

    def test_the_network_counts_only_for_an_isolated_run(self) -> None:
        host = {**GOOD_CONTAINER["HostConfig"], "NetworkMode": "bridge"}
        container = {**GOOD_CONTAINER, "HostConfig": host}
        self.assertEqual(len(image_check.container_findings(container, True)), 1)
        self.assertEqual(image_check.container_findings(container, False), [])


class HeaderFindings(unittest.TestCase):
    def test_good_headers_have_none(self) -> None:
        self.assertEqual(image_check.header_findings(GOOD_HEADERS), [])

    def test_header_names_are_case_insensitive(self) -> None:
        lowered = {key.lower(): value for key, value in GOOD_HEADERS.items()}
        self.assertEqual(image_check.header_findings(lowered), [])

    def test_unsafe_code_is_found(self) -> None:
        headers = {
            **GOOD_HEADERS,
            "Content-Security-Policy": GOOD_HEADERS["Content-Security-Policy"]
            + "; script-src 'unsafe-inline'",
        }
        self.assertEqual(
            image_check.header_findings(headers), ["the policy allows unsafe code"]
        )

    def test_webassembly_is_no_unsafe_code(self) -> None:
        policy = (
            GOOD_HEADERS["Content-Security-Policy"]
            + "; script-src 'self' 'wasm-unsafe-eval'"
        )
        headers = {**GOOD_HEADERS, "Content-Security-Policy": policy}
        self.assertEqual(image_check.header_findings(headers), [])

    def test_a_missing_header_is_found(self) -> None:
        headers = {
            key: value
            for key, value in GOOD_HEADERS.items()
            if key != "X-Content-Type-Options"
        }
        self.assertEqual(len(image_check.header_findings(headers)), 1)


class Commands(unittest.TestCase):
    def test_the_hardened_run_has_every_flag(self) -> None:
        command = image_check.hardened_run_command(
            "podman", "c", "i", {"A": "1"}, False
        )
        for flag in (
            "--read-only",
            "--cap-drop=ALL",
            "--security-opt=no-new-privileges",
            "--network=none",
        ):
            self.assertIn(flag, command)
        self.assertEqual(command[-1], "i")
        self.assertIn("A=1", command)

    def test_a_published_run_has_a_network_and_a_loopback_port(self) -> None:
        command = image_check.hardened_run_command("podman", "c", "i", {}, True)
        self.assertNotIn("--network=none", command)
        self.assertIn("127.0.0.1::3000", command)

    def test_a_site_image_is_built_from_the_root_on_the_base_of_its_containerfile(
        self,
    ) -> None:
        command = image_check.build_site_command("podman", "docs", "img")
        self.assertEqual(command[-1], ".")
        self.assertNotIn("--build-arg", command)
        self.assertIn("build/docs/Containerfile", command)

    def test_every_image_has_a_page_a_prefix_and_settings(self) -> None:
        for name in image_check.SITE_IMAGES:
            self.assertIn(name, image_check.PAGES)
            self.assertIn(name, image_check.PREFIXES)
            self.assertIn(name, image_check.EXAMPLE_ENV)
            self.assertTrue(
                image_check.PAGES[name].startswith(image_check.PREFIXES[name] or "/")
            )


class LegalPages(unittest.TestCase):
    def test_a_page_with_both_links_has_no_finding(self) -> None:
        body = "".join(
            f'<a href="{url}">x</a>' for url in image_check.LEGAL_ENV.values()
        )
        self.assertEqual(image_check.legal_link_findings("docs", body), [])

    def test_a_missing_legal_link_is_found(self) -> None:
        findings = image_check.legal_link_findings("landing", "<footer></footer>")
        self.assertEqual(len(findings), 2)
        self.assertIn("https://example.com/imprint", findings[0])

    # The parts of an imprint as static-server serves them.
    operator = "<section><p>Erika Beispiel</p></section>"
    contact = (
        '<section><h2>Kontakt</h2><p>E-Mail: <a class="underline" '
        'href="mailto:erika@example.com">erika@example.com</a></p></section>'
    )
    register = "<section><h2>Registereintrag</h2><p>HRB 0000</p></section>"

    @staticmethod
    def note(language: str) -> str:
        return (
            f'<div lang="{language}"><section id="consumer-dispute-resolution" '
            'class="flex"><h2>Note</h2>'
            f"<p>{image_check.IMPRINT_TERMS[language]}</p></section></div>"
        )

    def test_an_imprint_with_the_operator_and_the_note_has_no_finding(self) -> None:
        for language in image_check.IMPRINT_TERMS:
            with self.subTest(language=language):
                body = self.operator + self.contact + self.note(language)
                self.assertEqual(image_check.imprint_findings(language, 200, body), [])

    def test_an_imprint_without_the_operator_is_found(self) -> None:
        findings = image_check.imprint_findings(
            "de-DE", 404, "https://__ss_x__.invalid"
        )
        self.assertEqual(len(findings), 4)

    def test_a_note_that_is_missing_or_misplaced_is_found(self) -> None:
        start = self.operator + self.contact
        for case, body in (
            ("missing", start),
            ("below another section", start + self.register + self.note("en-US")),
            ("above the contact data", self.note("en-US") + start),
            ("in the other language", start + self.note("de-DE")),
        ):
            with self.subTest(case=case):
                findings = image_check.imprint_findings("en-US", 200, body)
                self.assertEqual(len(findings), 1)
                self.assertIn("/en-US/imprint has no note", findings[0])

    def test_a_note_without_its_term_is_found(self) -> None:
        for language, term in image_check.IMPRINT_TERMS.items():
            with self.subTest(language=language):
                note = self.note(language).replace(term, "")
                body = self.operator + self.contact + note
                self.assertEqual(
                    image_check.imprint_findings(language, 200, body),
                    [f'landing: /{language}/imprint does not contain "{term}"'],
                )

    def test_both_images_get_the_legal_addresses_and_only_the_landing_an_operator(
        self,
    ) -> None:
        for name, env in image_check.EXAMPLE_ENV.items():
            with self.subTest(image=name):
                self.assertLessEqual(set(image_check.LEGAL_ENV), set(env))
        self.assertNotIn(
            "STATIC_SERVER_VAR_OPERATOR_NAME", image_check.EXAMPLE_ENV["docs"]
        )


class Assets(unittest.TestCase):
    page = (
        '<link rel="icon" type="image/svg+xml" href="/docs/favicon.svg">'
        '<script src="/docs/_nuxt/a.js">'
    )

    def test_the_paths_of_the_favicon_and_a_nuxt_asset_are_read(self) -> None:
        self.assertEqual(
            image_check.asset_paths(self.page),
            {"favicon": "/docs/favicon.svg", "_nuxt asset": "/docs/_nuxt/a.js"},
        )

    def test_a_favicon_outside_the_base_path_is_found(self) -> None:
        page = self.page.replace('href="/docs/favicon.svg"', 'href="/favicon.svg"')
        with mock.patch.object(image_check, "fetch", return_value=(200, {}, "")):
            findings = image_check.asset_findings(
                "docs", page, "/docs", "http://127.0.0.1:1"
            )
        self.assertEqual(len(findings), 1)
        self.assertIn("favicon /favicon.svg is not served below /docs", findings[0])

    def test_a_page_without_assets_is_found(self) -> None:
        findings = image_check.asset_findings(
            "docs", "<html>", "/docs", "http://127.0.0.1:1"
        )
        self.assertEqual(len(findings), 2)


if __name__ == "__main__":
    unittest.main()
