# Copyright 2026 Simon Ostendorf
# SPDX-License-Identifier: Apache-2.0
"""Checks that every commit of a pull request carries a DCO sign-off.

Writes a Markdown report that names the commits that do not. Exits 0 when every
commit passes, 1 when at least one fails, 2 when the input is unusable.

The commits come from one of two sources. With `--git BASE HEAD` the script reads the
commits of the range BASE..HEAD from the local repository, which is what the CI job and
`task check:dco` do. A commit whose author name or email names a bot (`[bot]`) is skipped
there, since the local history does not know GitHub accounts.

Otherwise the input is the JSON of GitHub's "list commits on a pull request" endpoint, read
from standard input or from the files named as arguments:

    gh api --paginate "repos/${REPO}/pulls/${PR}/commits" | python3 scripts/check_dco.py

That endpoint carries what the rule needs for every commit in one place: the raw
message, the author and committer as recorded, the parent count and whether the
author resolves to a GitHub bot account. It returns at most 250 commits. A caller
that knows the real count sets DCO_EXPECTED_COMMITS, and a mismatch fails closed
with exit 2 instead of reporting success over a truncated prefix. "gh api
--paginate" prints one array per page, so the input is a stream of JSON values
that are flattened one level.

What counts as a valid sign-off follows what the GitHub DCO app treats as a pass,
with one rule tightened:

- A merge commit (more than one parent) is skipped. No sign-off can be added to it.
- A commit whose author resolves to a GitHub bot account is skipped. This trusts
  GitHub's own resolution of the author, as the DCO app does.
- Every other commit needs at least one "Signed-off-by: Name <email>" line whose
  name and email together match the author or the committer, compared without
  regard to case. The DCO app compares the name and the email against two
  separate sets. This script requires both to come from one identity, so a
  trailer that pairs the name of the author with the address of the committer
  fails.

An identity with an empty name or email is ignored, and a trailer address without
an "@" never matches. Remediation commits are not implemented.
"""

from __future__ import annotations

import json
import os
import re
import subprocess
import sys
from collections.abc import Mapping, Sequence
from dataclasses import dataclass
from typing import IO, Any

TRAILER = re.compile(
    r"^signed-off-by:[ \t]+(?P<name>[^<>]+?)[ \t]*<(?P<email>[^<>]+)>[ \t]*$",
    re.IGNORECASE,
)


class InputError(Exception):
    """The input cannot be read as a list of commits."""


@dataclass(frozen=True)
class Outcome:
    sha: str
    kind: str  # "pass", "skip" or "fail"
    detail: str


def clean(value: object) -> str:
    """Tabs and newlines would break the one-line-per-commit report."""
    return re.sub(r"[\t\n\r]", " ", str(value))


def read_commits(streams: Sequence[IO[str]]) -> list[dict[str, Any]]:
    """Reads every JSON value of the streams and flattens one level."""
    decoder = json.JSONDecoder()
    commits: list[dict[str, Any]] = []
    for stream in streams:
        text = stream.read()
        position = 0
        while True:
            while position < len(text) and text[position].isspace():
                position += 1
            if position >= len(text):
                break
            try:
                value, position = decoder.raw_decode(text, position)
            except json.JSONDecodeError as error:
                raise InputError(f"the input is not JSON: {error}") from error
            items = value if isinstance(value, list) else [value]
            for item in items:
                if not isinstance(item, dict):
                    raise InputError("the input holds a value that is no commit object")
                commits.append(item)
    return commits


FIELD = "\x1f"
RECORD = "\x1e"
GIT_FORMAT = RECORD + FIELD.join(["%H", "%P", "%an", "%ae", "%cn", "%ce", "%B"])


def commits_from_git(
    base: str, head: str, cwd: str | None = None
) -> list[dict[str, Any]]:
    """Reads the commits of base..head from a repository, in the shape of the GitHub endpoint."""
    try:
        result = subprocess.run(
            ["git", "log", "--reverse", f"--format={GIT_FORMAT}", f"{base}..{head}"],
            cwd=cwd,
            check=True,
            capture_output=True,
            text=True,
            encoding="utf-8",
            errors="replace",
        )
    except (subprocess.CalledProcessError, OSError) as error:
        raise InputError(
            f"cannot read the commits of {base}..{head}: {error}"
        ) from error
    commits = []
    for record in result.stdout.split(RECORD)[1:]:
        sha, parents, author, author_mail, committer, committer_mail, message = (
            record.split(FIELD, 6)
        )
        is_bot = author.endswith("[bot]") or author_mail.endswith(
            "[bot]@users.noreply.github.com"
        )
        commits.append(
            {
                "sha": sha,
                "parents": [{"sha": parent} for parent in parents.split()],
                "author": {"type": "Bot", "login": author} if is_bot else None,
                "commit": {
                    "message": message.rstrip("\n"),
                    "author": {"name": author, "email": author_mail},
                    "committer": {"name": committer, "email": committer_mail},
                },
            }
        )
    return commits


def read_inputs(paths: Sequence[str], stdin: IO[str]) -> list[dict[str, Any]]:
    """Reads the commits from the files named, or from standard input when there are none."""
    if not paths:
        return read_commits([stdin])
    streams = [open(path, encoding="utf-8") for path in paths]  # noqa: SIM115
    try:
        return read_commits(streams)
    finally:
        for stream in streams:
            stream.close()


def identities(commit: Mapping[str, Any]) -> list[tuple[str, str]]:
    found = []
    for role in ("author", "committer"):
        who = (commit.get("commit") or {}).get(role)
        if not who:
            continue
        name = (who.get("name") or "").lower()
        email = (who.get("email") or "").lower()
        if name and email:
            found.append((name, email))
    return found


def signoffs(commit: Mapping[str, Any]) -> list[tuple[str, str, str]]:
    found = []
    message = (commit.get("commit") or {}).get("message") or ""
    for line in message.split("\n"):
        match = TRAILER.match(line.removesuffix("\r"))
        if match and "@" in match["email"]:
            name, email = match["name"], match["email"]
            found.append((name.lower(), email.lower(), f"{name} <{email}>"))
    return found


def judge(commit: Mapping[str, Any]) -> Outcome:
    sha = commit.get("sha") or ""
    if len(commit.get("parents") or []) > 1:
        return Outcome(sha, "skip", "merge commit")
    account = commit.get("author") or {}
    if isinstance(account, dict) and account.get("type") == "Bot":
        login = clean(account.get("login") or "a bot")
        return Outcome(sha, "skip", f"authored by {login}, a bot account")

    recorded = commit.get("commit") or {}
    author = recorded.get("author") or {}
    committer = recorded.get("committer") or {}
    author_text = (
        f"{clean(author.get('name') or '')} <{clean(author.get('email') or '')}>"
    )
    known = identities(commit)
    trailers = signoffs(commit)
    if not known:
        return Outcome(
            sha, "fail", "the commit records no usable author or committer identity"
        )
    if not trailers:
        return Outcome(sha, "fail", f"no sign-off trailer, authored by {author_text}")
    if any((name, email) in known for name, email, _ in trailers):
        return Outcome(sha, "pass", f"signed off by {author_text}")
    listed = clean(", ".join(text for _, _, text in trailers))
    committer_text = (
        f"{clean(committer.get('name') or '')} <{clean(committer.get('email') or '')}>"
    )
    return Outcome(
        sha,
        "fail",
        f"sign-off by {listed} matches neither the author {author_text}"
        f" nor the committer {committer_text}",
    )


FIX_INSTRUCTIONS = """\
Every commit needs a `Signed-off-by: Name <email>` trailer whose name and
email match the commit's own author or committer. See CONTRIBUTING.md.

Fix the most recent commit:

```sh
git commit --amend --signoff
git push --force-with-lease
```

Fix several commits, replacing main with this pull request's base branch:

```sh
git rebase --signoff origin/main
git push --force-with-lease
```

Set the sign-off for every future commit with `git commit -s`.
"""


def report(outcomes: Sequence[Outcome]) -> tuple[int, str]:
    """Returns the exit code and the Markdown report."""
    passed = sum(1 for o in outcomes if o.kind == "pass")
    skipped = sum(1 for o in outcomes if o.kind == "skip")
    failures = [o for o in outcomes if o.kind == "fail"]
    if not failures:
        return 0, (
            "Every commit carries a valid DCO sign-off.\n\n"
            f"{passed} commit(s) checked, {skipped} skipped (merge commits and bot commits).\n"
        )
    lines = [
        f"{len(failures)} of {passed + len(failures)} commit(s) lack a valid DCO sign-off.",
        "",
    ]
    lines += [f"- `{failure.sha}`: {failure.detail}" for failure in failures]
    return 1, "\n".join(lines) + "\n\n" + FIX_INSTRUCTIONS


def main(
    argv: Sequence[str],
    env: Mapping[str, str] | None = None,
    stdin: IO[str] | None = None,
    stdout: IO[str] | None = None,
    stderr: IO[str] | None = None,
) -> int:
    environment = os.environ if env is None else env
    out = sys.stdout if stdout is None else stdout
    err = sys.stderr if stderr is None else stderr
    try:
        if argv and argv[0] == "--git":
            if len(argv) != 3:
                print("usage: check_dco.py --git BASE HEAD", file=err)
                return 2
            commits = commits_from_git(argv[1], argv[2])
        else:
            commits = read_inputs(argv, sys.stdin if stdin is None else stdin)
    except (InputError, OSError) as error:
        print(str(error), file=err)
        return 2

    outcomes = [judge(commit) for commit in commits]
    expected = environment.get("DCO_EXPECTED_COMMITS", "")
    if expected and str(len(outcomes)) != expected:
        print(
            f"only {len(outcomes)} of {expected} commit(s) were checked:"
            " the pull request has more commits than this run read",
            file=err,
        )
        return 2
    if not outcomes:
        print("no commits to check: the input holds no commit", file=err)
        return 2

    code, text = report(outcomes)
    out.write(text)
    path = environment.get("DCO_REPORT", "")
    if path:
        with open(path, "w", encoding="utf-8") as handle:
            handle.write(text)
    return code


if __name__ == "__main__":
    sys.exit(main(sys.argv[1:]))
