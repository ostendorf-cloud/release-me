# Copyright 2026 Simon Ostendorf
# SPDX-License-Identifier: Apache-2.0
"""Tests of action/release_me_action.py.

They run offline. Archives are real tar.gz files, a checksums line always holds
the real digest of its archive, the release server is a local one, and a fake
release-me stands in for the binary.
"""

from __future__ import annotations

import contextlib
import hashlib
import io
import os
import re
import stat
import sys
import tarfile
import tempfile
import threading
import unittest
import urllib.request
from http.server import BaseHTTPRequestHandler, HTTPServer
from pathlib import Path
from typing import ClassVar
from unittest import mock

sys.path.insert(0, str(Path(__file__).resolve().parent.parent / "action"))

import release_me_action as action

SHA = "d0d0d0d0d0d0d0d0d0d0d0d0d0d0d0d0d0d0d0d0"
COMPONENTS_JSON = (
    '{"duxt":{"released":true,"version":"0.9.0","tag":"duxt@v0.9.0",'
    '"body":"## v0.9.0\\n\\n- add the search page","draft":true,"pr":null}}'
)


class TempDirCase(unittest.TestCase):
    def setUp(self) -> None:
        holder = tempfile.TemporaryDirectory()
        self.addCleanup(holder.cleanup)
        self.work = Path(holder.name)


def parse_outputs(text: str) -> list[tuple[str, str]]:
    """Reads a GITHUB_OUTPUT file: name=value lines and name<<delimiter blocks."""
    outputs = []
    lines = text.split("\n")
    index = 0
    while index < len(lines) - 1:
        line = lines[index]
        heredoc = re.fullmatch(r"([^=<]+)<<(.+)", line)
        if heredoc:
            name, delimiter = heredoc.groups()
            end = lines.index(delimiter, index + 1)
            outputs.append((name, "\n".join(lines[index + 1 : end])))
            index = end + 1
        else:
            name, _, value = line.partition("=")
            outputs.append((name, value))
            index += 1
    return outputs


class ResolveVersionTest(TempDirCase):
    def setUp(self) -> None:
        super().setUp()
        # with-version/action is a sibling of a VERSION file, the shape the
        # action ships in at a tagged commit. no-version/action has none.
        self.with_version = self.work / "with-version" / "action"
        self.no_version = self.work / "no-version" / "action"
        self.with_version.mkdir(parents=True)
        self.no_version.mkdir(parents=True)
        (self.with_version.parent / "VERSION").write_text("0.1.1\n")

    def resolve(self, input_version: str, ref: str, path: Path) -> str:
        return action.resolve_version(input_version, ref, str(path))

    def test_explicit_version_wins_over_everything_else(self) -> None:
        self.assertEqual(self.resolve("0.2.0", SHA, self.with_version), "0.2.0")

    def test_explicit_source_wins_over_everything_else(self) -> None:
        self.assertEqual(self.resolve("source", SHA, self.with_version), "source")

    def test_floating_tag_pin_resolves_from_the_ref(self) -> None:
        self.assertEqual(self.resolve("", "v0.1.1", self.no_version), "0.1.1")

    def test_commit_digest_pin_falls_back_to_the_version_file(self) -> None:
        self.assertEqual(self.resolve("", SHA, self.with_version), "0.1.1")

    def test_branch_pin_without_version_file_fails_with_a_reason(self) -> None:
        with self.assertRaisesRegex(action.StepError, "is not a release tag"):
            self.resolve("", "main", self.no_version)

    def test_no_input_and_no_ref_fails_with_a_reason(self) -> None:
        with self.assertRaisesRegex(
            action.StepError, "no version input and no action ref"
        ):
            self.resolve("", "", self.no_version)

    def test_invalid_explicit_version_fails_instead_of_falling_back(self) -> None:
        with self.assertRaisesRegex(action.StepError, "not-a-version"):
            self.resolve("not-a-version", "v0.1.1", self.with_version)

    def test_prerelease_and_build_suffix_are_release_tags(self) -> None:
        self.assertEqual(self.resolve("", "v1.2.3-rc.1", self.no_version), "1.2.3-rc.1")
        self.assertEqual(
            self.resolve("", "1.2.3+build.5", self.no_version), "1.2.3+build.5"
        )

    def test_version_file_that_is_not_utf8_fails_with_a_reason(self) -> None:
        (self.with_version.parent / "VERSION").write_bytes(b"\xff\xfe0.1.1\n")
        with self.assertRaisesRegex(action.StepError, "VERSION"):
            self.resolve("", SHA, self.with_version)

    def test_version_file_with_crlf_line_ends_is_read(self) -> None:
        (self.with_version.parent / "VERSION").write_bytes(b"0.3.0\r\n")
        self.assertEqual(self.resolve("", SHA, self.with_version), "0.3.0")

    def test_version_file_uses_only_its_first_field(self) -> None:
        (self.with_version.parent / "VERSION").write_text(
            "0.3.0 # release-me: version\n"
        )
        self.assertEqual(self.resolve("", SHA, self.with_version), "0.3.0")


class ResolvePlatformTest(unittest.TestCase):
    def test_supported_runners(self) -> None:
        cases = [
            (("Linux", "X64"), ("linux", "amd64")),
            (("macOS", "ARM64"), ("darwin", "arm64")),
            (("macOS", "X64"), ("darwin", "amd64")),
            (("Linux", "ARM64"), ("linux", "arm64")),
        ]
        for given, want in cases:
            with self.subTest(given=given):
                self.assertEqual(action.resolve_platform(*given), want)

    def test_unsupported_os_fails_with_a_reason(self) -> None:
        with self.assertRaisesRegex(action.StepError, "unsupported runner os Windows"):
            action.resolve_platform("Windows", "X64")

    def test_unsupported_arch_fails_with_a_reason(self) -> None:
        with self.assertRaisesRegex(action.StepError, "unsupported runner arch ARM32"):
            action.resolve_platform("Linux", "ARM32")


def make_archive(path: Path, member: str, content: bytes) -> None:
    with tarfile.open(path, "w:gz") as tar:
        info = tarfile.TarInfo(member)
        info.size = len(content)
        info.mode = 0o644
        tar.addfile(info, io.BytesIO(content))


def sha256(data: bytes) -> str:
    return hashlib.sha256(data).hexdigest()


class ExtractTest(TempDirCase):
    def test_valid_archive_extracts_an_executable_binary(self) -> None:
        make_archive(
            self.work / "release-me_linux_amd64.tar.gz", "release-me", b"binary"
        )
        action.extract("linux", "amd64", str(self.work))
        binary = self.work / "release-me"
        self.assertEqual(binary.read_bytes(), b"binary")
        self.assertTrue(binary.stat().st_mode & stat.S_IXUSR)

    def test_archive_without_a_release_me_member_fails(self) -> None:
        make_archive(self.work / "release-me_linux_amd64.tar.gz", "other", b"x")
        with self.assertRaisesRegex(action.StepError, "no release-me member"):
            action.extract("linux", "amd64", str(self.work))
        self.assertFalse((self.work / "release-me").exists())

    def test_symlink_member_is_refused(self) -> None:
        with tarfile.open(self.work / "release-me_linux_amd64.tar.gz", "w:gz") as tar:
            link = tarfile.TarInfo("release-me")
            link.type = tarfile.SYMTYPE
            link.linkname = "/bin/sh"
            tar.addfile(link)
        with self.assertRaisesRegex(action.StepError, "not a regular file"):
            action.extract("linux", "amd64", str(self.work))
        self.assertFalse((self.work / "release-me").exists())

    def test_member_name_with_a_traversal_is_never_written(self) -> None:
        inner = self.work / "inner"
        inner.mkdir()
        make_archive(inner / "release-me_linux_amd64.tar.gz", "../release-me", b"x")
        with self.assertRaisesRegex(action.StepError, "no release-me member"):
            action.extract("linux", "amd64", str(inner))
        self.assertFalse((self.work / "release-me").exists())
        self.assertFalse((inner / "release-me").exists())

    def test_missing_archive_fails(self) -> None:
        with self.assertRaises(action.StepError):
            action.extract("linux", "amd64", str(self.work))

    def test_archive_that_is_not_gzip_fails(self) -> None:
        (self.work / "release-me_linux_amd64.tar.gz").write_bytes(b"not an archive")
        with self.assertRaises(action.StepError):
            action.extract("linux", "amd64", str(self.work))


class VerifyChecksumTest(TempDirCase):
    archive = "release-me_linux_amd64.tar.gz"

    def write(self, content: bytes, checksums: str | None) -> None:
        if content:
            (self.work / self.archive).write_bytes(content)
        if checksums is not None:
            (self.work / "release-me_0.1.1_checksums.txt").write_text(checksums)

    def verify(self) -> str:
        out = io.StringIO()
        action.verify_checksum("0.1.1", "linux", "amd64", str(self.work), out)
        return out.getvalue()

    def test_matching_checksum_verifies(self) -> None:
        self.write(b"real", f"{sha256(b'real')}  {self.archive}\n")
        self.assertIn(f"{self.archive}: OK", self.verify())

    def test_mismatched_checksum_fails(self) -> None:
        self.write(b"real", f"{sha256(b'other')}  {self.archive}\n")
        with self.assertRaisesRegex(action.StepError, "does not match"):
            self.verify()

    def test_archive_missing_from_the_checksums_fails(self) -> None:
        self.write(b"real", f"{sha256(b'real')}  release-me_darwin_arm64.tar.gz\n")
        with self.assertRaisesRegex(action.StepError, "no line for"):
            self.verify()

    def test_missing_checksums_file_fails(self) -> None:
        self.write(b"real", None)
        with self.assertRaises(action.StepError):
            self.verify()

    def test_archive_missing_on_disk_fails(self) -> None:
        self.write(b"", f"{sha256(b'real')}  {self.archive}\n")
        with self.assertRaises(action.StepError):
            self.verify()

    def test_duplicated_identical_line_verifies(self) -> None:
        line = f"{sha256(b'real')}  {self.archive}\n"
        self.write(b"real", line + line)
        self.assertIn(f"{self.archive}: OK", self.verify())

    def test_duplicated_line_with_another_digest_fails(self) -> None:
        self.write(
            b"real",
            f"{sha256(b'real')}  {self.archive}\n{sha256(b'other')}  {self.archive}\n",
        )
        with self.assertRaisesRegex(action.StepError, "does not match"):
            self.verify()

    def test_several_lines_use_only_the_matching_one(self) -> None:
        # The decoy differs from the real name only by underscores where the
        # real name has dots, and holds a wrong digest. A pattern that read the
        # dots as "any character" would let the decoy through too.
        decoy = "release-me_linux_amd64_tar_gz"
        self.write(
            b"real",
            f"{sha256(b'wrong')}  {decoy}\n"
            f"{sha256(b'real')}  {self.archive}\n"
            f"{sha256(b'other')}  release-me_darwin_arm64.tar.gz\n",
        )
        self.assertIn(f"{self.archive}: OK", self.verify())


class Handler(BaseHTTPRequestHandler):
    """Serves release assets and records the Authorization header it saw."""

    seen: ClassVar[list[tuple[int, str | None]]] = []
    plan: ClassVar[list[str]] = []
    storage_port = 0

    def do_GET(self) -> None:
        port = self.server.server_address[1]
        type(self).seen.append((port, self.headers.get("Authorization")))
        step = type(self).plan.pop(0) if type(self).plan else ""
        if step == "503":
            self.send_error(503)
        elif step == "truncate":
            # Promises 100 bytes, sends 10 and closes the connection.
            self.send_response(200)
            self.send_header("Content-Length", "100")
            self.end_headers()
            self.wfile.write(b"short body")
            self.close_connection = True
        elif self.path.startswith("/release/") and self.storage_port:
            self.send_response(302)
            # A fixed target: the redirect does not repeat the request path.
            self.send_header("Location", f"http://127.0.0.1:{self.storage_port}/blob")
            self.end_headers()
        elif "missing" in self.path:
            self.send_error(404)
        else:
            body = b"content of " + self.path.encode()
            self.send_response(200)
            self.send_header("Content-Length", str(len(body)))
            self.end_headers()
            self.wfile.write(body)

    def log_message(self, format: str, *args: object) -> None:
        pass


class DownloadTest(TempDirCase):
    def serve(self) -> HTTPServer:
        server = HTTPServer(("127.0.0.1", 0), Handler)
        thread = threading.Thread(target=server.serve_forever, daemon=True)
        thread.start()
        self.addCleanup(server.server_close)
        self.addCleanup(server.shutdown)
        return server

    def setUp(self) -> None:
        super().setUp()
        Handler.seen = []
        Handler.plan = []
        Handler.storage_port = 0

    def test_token_goes_to_the_release_url_and_not_to_the_redirect_target(self) -> None:
        storage = self.serve()
        release = self.serve()
        Handler.storage_port = storage.server_address[1]
        base = f"http://127.0.0.1:{release.server_address[1]}/release"
        action.download("0.1.1", "linux", "amd64", "secret", str(self.work), base=base)

        self.assertTrue((self.work / "release-me_linux_amd64.tar.gz").exists())
        self.assertTrue((self.work / "release-me_0.1.1_checksums.txt").exists())
        by_port = {}
        for port, header in Handler.seen:
            by_port.setdefault(port, set()).add(header)
        self.assertEqual(by_port[release.server_address[1]], {"Bearer secret"})
        self.assertEqual(by_port[storage.server_address[1]], {None})

    def download(self, base: str, sleeps: list[float] | None = None) -> None:
        recorded = [] if sleeps is None else sleeps
        action.download(
            "0.1.1",
            "linux",
            "amd64",
            "secret",
            str(self.work),
            base=base,
            sleep=recorded.append,
        )

    def test_no_token_sends_no_authorization_header(self) -> None:
        server = self.serve()
        base = f"http://127.0.0.1:{server.server_address[1]}/x"
        action.download("0.1.1", "linux", "amd64", "", str(self.work), base=base)
        self.assertEqual({header for _, header in Handler.seen}, {None})

    def test_http_error_fails_with_the_status_and_writes_nothing(self) -> None:
        server = self.serve()
        base = f"http://127.0.0.1:{server.server_address[1]}/missing"
        with self.assertRaisesRegex(action.StepError, "HTTP 404"):
            self.download(base)
        self.assertEqual(list(self.work.iterdir()), [])
        self.assertEqual(len(Handler.seen), 1, "a 404 is not tried again")

    def test_truncated_body_is_reported_after_three_attempts(self) -> None:
        server = self.serve()
        Handler.plan = ["truncate"] * 3
        base = f"http://127.0.0.1:{server.server_address[1]}/x"
        sleeps: list[float] = []
        with self.assertRaisesRegex(action.StepError, "after 3 attempts"):
            self.download(base, sleeps)
        self.assertEqual(len(Handler.seen), 3)
        self.assertEqual(sleeps, [1.0, 2.0])
        self.assertEqual(list(self.work.iterdir()), [])

    def test_a_5xx_answer_is_tried_again_and_the_download_succeeds(self) -> None:
        server = self.serve()
        Handler.plan = ["503", "truncate"]
        base = f"http://127.0.0.1:{server.server_address[1]}/x"
        self.download(base)
        self.assertEqual(
            len(Handler.seen), 4, "two failures, then one request per asset"
        )
        self.assertTrue((self.work / "release-me_linux_amd64.tar.gz").exists())

    def test_token_rule_holds_on_every_attempt(self) -> None:
        storage = self.serve()
        release = self.serve()
        Handler.storage_port = storage.server_address[1]
        Handler.plan = ["503", "503"]
        base = f"http://127.0.0.1:{release.server_address[1]}/release"
        self.download(base)
        by_port: dict[int, list[str | None]] = {}
        for port, header in Handler.seen:
            by_port.setdefault(port, []).append(header)
        self.assertEqual(set(by_port[release.server_address[1]]), {"Bearer secret"})
        self.assertGreaterEqual(len(by_port[release.server_address[1]]), 3)
        self.assertEqual(set(by_port[storage.server_address[1]]), {None})

    def test_connection_error_is_tried_again_then_reported(self) -> None:
        server = HTTPServer(("127.0.0.1", 0), Handler)
        port = server.server_address[1]
        server.server_close()
        sleeps: list[float] = []
        with self.assertRaisesRegex(action.StepError, "after 3 attempts"):
            self.download(f"http://127.0.0.1:{port}/x", sleeps)
        self.assertEqual(len(sleeps), 2)

    def test_all_proxy_is_used_for_http_and_https(self) -> None:
        keys = [k for k in os.environ if k.lower().endswith("_proxy")]
        with mock.patch.dict(os.environ):
            for key in keys:
                del os.environ[key]
            opener = action.build_opener({"ALL_PROXY": "http://proxy.example:3128"})
        handlers = [
            h for h in opener.handlers if isinstance(h, urllib.request.ProxyHandler)
        ]
        self.assertEqual(handlers[0].proxies["https"], "http://proxy.example:3128")
        self.assertEqual(handlers[0].proxies["http"], "http://proxy.example:3128")


class DownloadTokenTest(TempDirCase):
    """The download goes to github.com, the workflow's token belongs to the runner's server."""

    def token_sent(self, **env: str) -> str:
        environment = {
            "VERSION": "0.1.1",
            "OS": "linux",
            "ARCH": "amd64",
            "RUNNER_TEMP": str(self.work),
            "DOWNLOAD_TOKEN": "",
            "WORKFLOW_TOKEN": "workflow",
            **env,
        }
        with mock.patch.object(action, "download") as download:
            self.assertEqual(action.main(["download"], environment), 0)
        return download.call_args.args[3]

    def test_an_enterprise_server_gets_no_token_sent_to_github(self) -> None:
        for server in ("https://ghe.example.com", "https://octo.ghe.com", ""):
            with self.subTest(server=server):
                self.assertEqual(self.token_sent(GITHUB_SERVER_URL=server), "")

    def test_on_github_com_the_workflow_token_is_sent(self) -> None:
        self.assertEqual(
            self.token_sent(GITHUB_SERVER_URL="https://github.com"), "workflow"
        )

    def test_an_explicit_download_token_is_always_sent(self) -> None:
        for server in ("https://github.com", "https://ghe.example.com"):
            with self.subTest(server=server):
                self.assertEqual(
                    self.token_sent(
                        GITHUB_SERVER_URL=server, DOWNLOAD_TOKEN="explicit"
                    ),
                    "explicit",
                )

    def test_the_action_has_no_fallback_to_the_workflow_token(self) -> None:
        action_yaml = Path(__file__).resolve().parent.parent / "action" / "action.yaml"
        self.assertNotIn("|| github.token", action_yaml.read_text(encoding="utf-8"))


FAKE_CURRENT = f"""#!/usr/bin/env python3
import os, sys
with open(os.path.join(os.environ["RUNNER_TEMP"], "args"), "w") as handle:
    handle.write(" ".join(sys.argv[1:]))
print("created chore: release duxt v0.9.0, duxt-ui v0.4.1")
print("released-tag: duxt@v0.9.0")
print("released-tag: duxt-ui@v0.4.1")
path = os.environ.get("RELEASE_ME_GITHUB_OUTPUT")
if path:
    with open(path, "a") as out:
        out.write("released=true\\n")
        out.write("components=" + {COMPONENTS_JSON!r} + "\\n")
"""

FAKE_OLDER = """#!/usr/bin/env python3
import os, sys
with open(os.path.join(os.environ["RUNNER_TEMP"], "args"), "w") as handle:
    handle.write(" ".join(sys.argv[1:]))
print("released-tag: v0.2.1")
"""

FAKE_FAILING = """#!/usr/bin/env python3
import os, sys
with open(os.path.join(os.environ["RUNNER_TEMP"], "args"), "w") as handle:
    handle.write(" ".join(sys.argv[1:]))
print("released-tag: duxt@v0.9.0")
with open(os.environ["RELEASE_ME_GITHUB_OUTPUT"], "a") as out:
    out.write("released=true\\n")
print("release-me: component duxt-ui: create release: 502 Bad Gateway", file=sys.stderr)
sys.exit(1)
"""


FAKE_CARRIAGE_RETURN = """#!/usr/bin/env python3
import sys
sys.stdout.buffer.write(b"progress 10%\\rreleased-tag: not-a-tag\\n")
sys.stdout.buffer.write(b"released-tag: duxt@v0.9.0\\r\\n")
"""

FAKE_KILLED = """#!/usr/bin/env python3
import os, signal
os.kill(os.getpid(), signal.SIGKILL)
"""


class RunReleaseMeTest(TempDirCase):
    def run_with(
        self,
        script: str,
        component: str = "",
        dry_run: str = "false",
        verbose: str = "false",
    ) -> tuple[int, str, str, str]:
        runner = self.work / "runner"
        runner.mkdir()
        binary = runner / "release-me"
        binary.write_text(script)
        binary.chmod(0o755)
        output = self.work / "github_output"
        output.write_text("")
        env = {
            "COMPONENT": component,
            "DRY_RUN": dry_run,
            "VERBOSE": verbose,
            "RUNNER_TEMP": str(runner),
        }
        out = io.BytesIO()
        status = action.run_release_me(env, str(runner), str(output), out)
        args = runner / "args"
        return (
            status,
            args.read_text() if args.exists() else "",
            output.read_bytes().decode(),
            out.getvalue().decode(),
        )

    def test_release_me_writes_its_outputs_next_to_the_tags(self) -> None:
        status, args, output, shown = self.run_with(FAKE_CURRENT)
        self.assertEqual(status, 0)
        self.assertEqual(args, "run")
        self.assertEqual(
            parse_outputs(output),
            [
                ("released", "true"),
                ("components", COMPONENTS_JSON),
                ("tags", "duxt@v0.9.0\nduxt-ui@v0.4.1"),
            ],
        )
        self.assertIn("released-tag: duxt@v0.9.0", shown)

    def test_inputs_map_to_flags(self) -> None:
        _, args, _, _ = self.run_with(FAKE_CURRENT, "duxt", "true", "true")
        self.assertEqual(args, "run --component duxt --dry-run --verbose")

    def test_release_me_older_than_the_outputs_still_fills_tags(self) -> None:
        status, _, output, _ = self.run_with(FAKE_OLDER)
        self.assertEqual(status, 0)
        self.assertEqual(parse_outputs(output), [("tags", "v0.2.1")])

    def test_failed_release_me_still_fills_tags_and_fails(self) -> None:
        status, _, output, _ = self.run_with(FAKE_FAILING)
        self.assertEqual(status, 1)
        self.assertEqual(
            parse_outputs(output), [("released", "true"), ("tags", "duxt@v0.9.0")]
        )

    def test_a_lone_carriage_return_does_not_split_a_line(self) -> None:
        status, _, output, shown = self.run_with(FAKE_CARRIAGE_RETURN)
        self.assertEqual(status, 0)
        self.assertEqual(parse_outputs(output), [("tags", "duxt@v0.9.0\r")])
        self.assertIn("progress 10%\rreleased-tag: not-a-tag\n", shown)

    def test_a_killed_release_me_reports_the_status_a_shell_would(self) -> None:
        status, _, output, _ = self.run_with(FAKE_KILLED)
        self.assertEqual(status, 137)
        self.assertEqual(parse_outputs(output), [("tags", "")])

    def test_a_missing_binary_fails_with_a_reason_and_empty_tags(self) -> None:
        runner = self.work / "none"
        runner.mkdir()
        output = self.work / "github_output"
        output.write_text("")
        with self.assertRaisesRegex(action.StepError, "start .*release-me"):
            action.run_release_me({}, str(runner), str(output), io.BytesIO())
        self.assertEqual(parse_outputs(output.read_text()), [("tags", "")])


class MultilineOutputTest(TempDirCase):
    def test_every_write_draws_a_delimiter_of_its_own(self) -> None:
        path = self.work / "out"
        action.append_multiline(str(path), "a", "x")
        action.append_multiline(str(path), "b", "y")
        delimiters = re.findall(r"<<(\S+)", path.read_text())
        self.assertEqual(len(set(delimiters)), 2)
        self.assertNotIn("RELEASE_ME_TAGS_EOF", delimiters)

    def test_a_delimiter_that_occurs_in_the_value_is_not_used(self) -> None:
        path = self.work / "out"
        drawn = iter(["CLASH", "FREE"])
        action.append_multiline(
            str(path), "tags", "one\nCLASH\ntwo", lambda: next(drawn)
        )
        self.assertEqual(path.read_text(), "tags<<FREE\none\nCLASH\ntwo\nFREE\n")

    def test_a_value_with_the_old_fixed_delimiter_round_trips(self) -> None:
        path = self.work / "out"
        value = "a\nRELEASE_ME_TAGS_EOF\nevil=1"
        action.append_multiline(str(path), "tags", value)
        self.assertEqual(parse_outputs(path.read_text()), [("tags", value)])


class MainTest(TempDirCase):
    def test_resolve_platform_writes_its_outputs(self) -> None:
        output = self.work / "out"
        env = {
            "RUNNER_OS": "Linux",
            "RUNNER_ARCH": "ARM64",
            "GITHUB_OUTPUT": str(output),
        }
        self.assertEqual(action.main(["resolve-platform"], env), 0)
        self.assertEqual(output.read_text(), "os=linux\narch=arm64\n")

    def test_resolve_version_writes_its_output(self) -> None:
        output = self.work / "out"
        env = {
            "INPUT_VERSION": "v0.4.0",
            "ACTION_REF": "",
            "GITHUB_ACTION_PATH": str(self.work),
            "GITHUB_OUTPUT": str(output),
        }
        self.assertEqual(action.main(["resolve-version"], env), 0)
        self.assertEqual(output.read_text(), "version=0.4.0\n")

    def test_a_failure_exits_one(self) -> None:
        env = {
            "RUNNER_OS": "Windows",
            "RUNNER_ARCH": "X64",
            "GITHUB_OUTPUT": str(self.work / "o"),
        }
        self.assertEqual(action.main(["resolve-platform"], env), 1)

    def test_python_below_the_minimum_fails_with_a_clear_error(self) -> None:
        stderr = io.StringIO()
        with (
            mock.patch.object(sys, "version_info", (3, 8, 1, "final", 0)),
            contextlib.redirect_stderr(stderr),
        ):
            status = action.main(["resolve-platform"], {})
        self.assertEqual(status, 1)
        self.assertIn(
            "::error::the release-me action needs Python 3.9", stderr.getvalue()
        )

    def test_a_missing_binary_exits_one(self) -> None:
        output = self.work / "out"
        env = {
            "RUNNER_TEMP": str(self.work),
            "GITHUB_OUTPUT": str(output),
            "COMPONENT": "",
            "DRY_RUN": "false",
            "VERBOSE": "false",
        }
        self.assertEqual(action.main(["run"], env), 1)

    def test_wrong_usage_exits_two(self) -> None:
        self.assertEqual(action.main([], {}), 2)
        self.assertEqual(action.main(["nope"], {}), 2)
        self.assertEqual(action.main(["extract"], {}), 2)


if __name__ == "__main__":
    os.environ.setdefault("PYTHONDONTWRITEBYTECODE", "1")
    unittest.main()
