# SPDX-License-Identifier: Apache-2.0
"""Verify the Cosign policy passed by the image verification task."""

import re
import shlex
import subprocess
import unittest
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]
REPOSITORY = "ostendorf-cloud/release-me"
IMAGE = f"ghcr.io/{REPOSITORY}"
DIGEST = "sha256:" + "0123456789abcdef" * 4
ISSUER = "https://token.actions.githubusercontent.com"


class ReleaseImageVerifyTest(unittest.TestCase):
    def cosign_args(self, *variables: str) -> list[str]:
        output = subprocess.run(
            [
                "task",
                "--color=false",
                "--dry",
                "release:image-verify",
                f"IMAGE={IMAGE}",
                f"DIGEST={DIGEST}",
                f"REPOSITORY={REPOSITORY}",
                *variables,
            ],
            cwd=ROOT,
            check=True,
            capture_output=True,
            text=True,
            timeout=10,
        )
        command = output.stderr.removeprefix("task: [release:image-verify] ")
        return shlex.split(command)

    def test_shared_signer_requires_the_release_caller_and_main(self) -> None:
        release_workflow = (ROOT / ".github/workflows/release.yaml").read_text(
            encoding="utf-8"
        )
        signers = set(
            re.findall(
                r"uses: (ostendorf-cloud/workflows/\.github/workflows/common-image\.yaml@[0-9a-f]{40})",
                release_workflow,
            )
        )
        self.assertEqual(len(signers), 1)
        self.assertEqual(
            self.cosign_args(),
            [
                "cosign",
                "verify",
                "--certificate-identity",
                f"https://github.com/{signers.pop()}",
                "--certificate-github-workflow-repository",
                REPOSITORY,
                "--certificate-github-workflow-ref",
                "refs/heads/main",
                "--certificate-oidc-issuer",
                ISSUER,
                f"{IMAGE}@{DIGEST}",
            ],
        )

    def test_legacy_signer_uses_the_repository_tag_workflow(self) -> None:
        self.assertEqual(
            self.cosign_args("LEGACY=true"),
            [
                "cosign",
                "verify",
                "--certificate-identity-regexp",
                r"^https://github\.com/ostendorf-cloud/release-me/\.github/workflows/publish\.yaml@refs/tags/.+$",
                "--certificate-oidc-issuer",
                ISSUER,
                f"{IMAGE}@{DIGEST}",
            ],
        )
