# Contributing

Thank you for considering a contribution to release-me.

## Proposing a change

Open an issue before starting a non-trivial change. Describe the problem and the proposed
approach, and wait for discussion before opening a pull request.

A trivial fix, such as a typo or a small documentation clarification, can skip straight to a
pull request.

## Commit and pull request conventions

This repository's own release tooling parses commit subjects and pull request titles as
Conventional Commits. A badly formed title breaks changelog generation for the change it
belongs to.

- Commit subjects and pull request titles follow
  [Conventional Commits](https://www.conventionalcommits.org).
- Branch names follow `<type>/<subject>`, for example `fix/123-nil-pointer` or
  `docs/129-community-health`.

## Developer Certificate of Origin

Every commit needs a `Signed-off-by` trailer. Add it with:

```sh
git commit -s
```

The trailer certifies the text below, the Developer Certificate of Origin:

```text
Developer Certificate of Origin
Version 1.1

Copyright (C) 2004, 2006 The Linux Foundation and its contributors.

Everyone is permitted to copy and distribute verbatim copies of this
license document, but changing it is not allowed.


Developer's Certificate of Origin 1.1

By making a contribution to this project, I certify that:

(a) The contribution was created in whole or in part by me and I
    have the right to submit it under the open source license
    indicated in the file; or

(b) The contribution is based upon previous work that, to the best
    of my knowledge, is covered under an appropriate open source
    license and I have the right under that license to submit that
    work with modifications, whether created in whole or in part
    by me, under the same open source license (unless I am
    permitted to submit under a different license), as indicated
    in the file; or

(c) The contribution was provided directly to me by some other
    person who certified (a), (b) or (c) and I have not modified
    it.

(d) I understand and agree that this project and the contribution
    are public and that a record of the contribution (including all
    personal information I submit with it, including my sign-off) is
    maintained indefinitely and may be redistributed consistent with
    this project or the open source license(s) involved.
```

Signing off means the contributor certifies they wrote the change, or otherwise have the
right to submit it under this project's license, Apache-2.0. It is required because it gives
the project a clear chain of provenance for every contribution.

CI enforces this with three jobs, each over every commit of a pull request. `commit-subjects`
fails on a subject that is not a Conventional Commit. `commit-signoff` fails on a missing
`Signed-off-by` line. `commit-signatures` fails on a commit that GitHub does not report as
verified. Merge commits are skipped by the first two. The failing check names every commit it
rejected. Amend the most recent one with `git commit --amend --signoff`, or several with
`git rebase --signoff <base branch>`, then push with `--force-with-lease`.

Commits are also cryptographically signed, and the `commit-signatures` job checks it: sign every
commit and upload the public key to your GitHub account. A pull request is merged with a
squash: its title becomes the commit subject, so the title follows the same Conventional
Commits rules.

## Local development

```sh
task setup   # mise install, the pinned toolchain
task check   # every check this repository runs in CI, in parallel
```

`task --list` shows the individual checks, `check:<name>`, if you want to run just one.

A pull request runs a macOS job in CI only when a changed file matches the paths of that job in
`.github/affected-checks.json`. Otherwise GitHub skips the job. A push to `main` and the release
pull request run all macOS jobs. When a macOS check starts to read another path, add that path to
the map. When in doubt, add it.

## Build from source

```sh
task build            # the binary in bin/release-me
task run -- next      # run the CLI from source, arguments after --
task build:release    # a local snapshot release with goreleaser
```

## Documentation and landing page

```sh
task dev:docs        # serve the documentation with reload on port 3100
task dev:landing     # serve the landing page with reload on port 3200
```

Documentation pages exist in English under `docs/` and in German under `docs/de/`. A change to
a page changes both.

## Integration test

`task test:gitlab` runs release-me against a real GitLab CE in a container: it opens a release
merge request, updates it, and tags and releases after the merge. It needs Podman or Docker with
8 GB of memory and takes about five minutes. `COMPOSE` names the compose command, default
`podman compose`: use `COMPOSE="docker compose" task test:gitlab` with Docker. It is not part of
`task check`. The `gitlab-integration` job runs it on pushes to `main` and on pull requests that
change forge or GitLab code.
