# release-me

Go CLI that releases repositories from their first parent history. The baseline rules apply
and are not repeated here.

## Layout

- `cmd/release-me/`: wires only. It sets the build-time version and calls `internal/cli`.
- `internal/cli/`: the commands: flags, dispatch, and the work each command does.
- `internal/config/`: loads `release-me.yaml`, unknown keys rejected.
- `internal/forge/`: the forge interface and its GitHub and GitLab implementations, with a fake
  in `internal/forge/forgetest` for tests.
- `internal/history/`: first parent walk, tags, components by path.
- `internal/conventional/`: pull request titles, commit subjects and override blocks.
- `internal/version/`: bump rules and pre-releases.
- `internal/changelog/`: sections and rendering.
- `internal/updater/`: marker and typed file updaters.
- `internal/workspace/`: package manifests, the local dependencies between components and
  their rewrite.
- `internal/releasepr/`: branch, body, labels and the notes block of a release pull request.
- `internal/release/`: tag, release and major tag.
- `internal/migrate/`: another release tool's configuration translated into `release-me.yaml`.
- `action/`: the composite action. `action.yaml` calls the steps in `release_me_action.py`,
  Python standard library only, tested in `tests/`. `build/release-me/Containerfile`: the image
  for runners with an image cache.
- `scripts/`: CI glue specific to this repository's own workflows, in Python standard library
  only, tested in `tests/test_script_*.py`: `publish_release_assets.py` attaches and publishes
  the release assets after `release.yaml` drafts a release. `check_commits.py` and
  `commit_msg.py` check the subject form and the `Signed-off-by` line of every commit of a pull
  request, as the jobs `commit-subjects` and `commit-signoff`. `check_commit_signatures.py`
  asks the GitHub API whether every commit of a pull request is verified, as the job
  `commit-signatures`. The license checks live here too: `license_files.py`,
  `check_license_headers.py` and `check_license_spdx.py`. `affected_checks.py` lists the macOS
  checks a pull request can affect, from `.github/affected-checks.json`, as the job
  `affected`. `chart_kubeconform.py` checks the rendered chart, keeps the schemas in
  `.task/kubeconform` and retries failed downloads. No shell script is left in the repository.
- `docs/`: the user documentation as Markdown in duxt's numbered layout, English in `docs/` and
  German in `docs/de/`. `apps/docs/`: the duxt site that builds it. `task dev:docs` serves it.
  A change a user sees changes both languages.
- `release-me.yaml`: the tool's own release configuration.
- `.claude-plugin/`: the manifests of the Claude Code plugin and its marketplace. The release
  sets the version in `plugin.json`.
- `skills/`: agent skills for using release-me, one folder each, shipped through skills.sh and
  the plugin. A change of a skill is `feat` or `fix`: plugin users get it only with a new
  version, and `docs` is a hidden type that cuts no release.

## Commands

```sh
task setup           # mise install
task check           # every check, in parallel
task --list          # one task per check: check:<name>
task run -- next     # run the CLI from source
```

- One task per check, named `check:<name>`, and one written-out CI job per task, named like it
  and running exactly that task. No matrix and no aggregate job. `check` has every `check:<name>`
  as a dependency, so they run in parallel, and holds no command of its own. CI calls the small
  tasks, never `check`.

## Constraints

- Standard library plus `go-github` for the forge and `go-git` only where the git CLI is not
  enough. Every other dependency needs a reason in the pull request.
- The core never imports a forge package. Forges implement `internal/forge.Forge`.
- Nothing in the core writes to the repository. Updaters return the new content, the command
  layer writes it.
- Tests: table driven, a fake forge, generated git repositories in a temporary directory, no
  network. Test names state the behavior. Fixtures look like real data. Tests and scripts with
  scratch repositories hide the global and system git config, through `ISOLATED` of
  `scripts/isolated_git.py` in Python and `TestMain` in Go.
- Errors wrap with `%w` and name the component and the pull request where one is involved.
- Logging through `log/slog`, configured in `main`, quiet by default, `--verbose` for debug.
- Secrets never reach a log line or an error message. The token is read from the environment.
- The config surface has one canonical key order: identity (components only), version rules,
  changelog, files, pull request, release commit, tags and releases, labels and comments,
  components, environment. It lives in the `Config` struct in `internal/config/config.go` and
  in `docs/04.reference/1.configuration.md`'s headings. Every config struct, `Load` and `Resolve`'s
  literals,
  the doc headings and a new key follow it.
- License header first in every source file: Go, Python, TypeScript, Vue, CSS and YAML,
  Workflows and the `Containerfile` included. The Go files carry the two lines below, a blank
  line, then the package comment where one exists. The other types carry the SPDX line alone,
  in the comment style of the type, after a shebang or a parser directive. The Go header is:

```text
// Copyright 2026 Simon Ostendorf
// SPDX-License-Identifier: Apache-2.0
```

Two checks enforce it, and neither replaces the other:

- `check:license-headers` runs `scripts/check_license_headers.py`. It fails a file that has no
  SPDX line in its first five lines. It accepts any header that names a license, whatever the
  holder or year. It skips generated files, the ones that say so in their first lines. The task
  `fix:license-headers` adds the missing lines.
- `check:license-spdx` runs `scripts/check_license_spdx.py`. It reads the license from the
  opening lines of `LICENSE` and compares it with the `SPDX-License-Identifier` line in the
  first 5 lines of every covered file. It fails a wrong or missing identifier. It also fails
  when `LICENSE` is swapped and the headers are not. It does not read the copyright holder or
  the year. It cannot catch a `LICENSE` that is itself wrong, or a license text edited below
  its opening lines.

The script recognizes three `LICENSE` texts. Any other text exits 2.

- Apache-2.0: opens with `Apache License` and `Version 2.0, January 2004`.
- Elastic-2.0: opens with `Elastic License 2.0`.
- MIT: the script does not check the title. It checks two phrases and two exclusions.
  - The sentence `Permission is hereby granted, free of charge, to any person obtaining a
    copy` must be in the first 10 lines. Letter case matters here, line wrapping does not.
  - The clause `The above copyright notice and this permission notice shall be included` must
    be somewhere in the file. Letter case and line wrapping do not matter.
  - A first line of `MIT No Attribution` (MIT-0) is refused, and so is a `Good, not Evil`
    clause (the JSON license).

ISC and texts that lack either phrase exit 2. A look-alike that carries both phrases is read
as MIT. The X11 license and a proprietary text that quotes both phrases are such cases. The
check is a guard against a wrong header, not a license classifier.

A new license needs a new row in the script and a test case.

Both checks read the covered files from `scripts/license_files.py`. It lists the files git
knows, of the types that take a comment. A symlink to a source file is covered by neither check.

- JSON, lockfiles, Markdown, plain text, SVG, images, golden files, `go.mod`, `go.sum`,
  `LICENSE`, `VERSION` and the `.yml` files of the documentation content carry no header.
  Generated files that name themselves, empty files and `testdata` directories carry none.
  `apps/landing/content/` carries none, because the page shows these files as they are.
  `apps/landing/app/legal/` carries none, because it is content, all rights reserved (`NOTICE`).
- A new file type that should carry a header is added in `scripts/license_files.py` only, so
  the file set cannot drift between the checks.
- `tests/test_script_check_license.py` and `tests/test_script_license_files.py` run both
  directions on scratch repositories. A wrong header fails. A swapped `LICENSE` fails.

## German terms

German texts use these terms. A literal value such as `github-release-draft` or `release-me-notes`
never changes. Where a term is missing, follow the German landing page of windkraft, then the
German files of the skill `writing`, then the landing page of this repository, then the docs.

- pull request: der Pull Request, der Release-Pull-Request, der Pull-Request-Titel (not
  "Pull-Request" on its own)
- default branch: der Standard-Branch (not "Standardbranch", "Default-Branch")
- base branch: der Basis-Branch
- history: die Historie, die Commit-Historie (not "Verlauf")
- token: das Token (not "der Token")
- binary: die Binärdatei (not "das Binary")
- dry run: der Probelauf, "zur Probe laufen lassen" (not "Trockenlauf")
- bump: der Versionssprung, "die Version erhöhen" (not "der Bump")
- pre-release: das Pre-Release (not "Pre-release")
- release notes: die Release-Notizen, the block stays der Notes-Block (not "Release-Notes")
- commit message: die Commit-Nachricht (not "Commit-Message")
- body of a pull request: die Beschreibung des Pull Requests (not "der Body")
- repository root: das Wurzelverzeichnis (not "Stammverzeichnis")
- source code: der Quellcode (not "Quelltext")
- create a tag or a release: anlegen
- to log: "ins Log schreiben", "im Log steht" (not "loggen")
- theme (switch): die Darstellung (not "Design")
- draft: der Draft (not "Entwurf")
- forge: die Forge
- component: die Komponente
- family: die Familie
- changelog: der Changelog (not "das Changelog")
- footer: der Footer
- label: das Label
- check: der Check
- landing page: die Landingpage
- site: die Website
- coding agent: der Coding-Agent, die Coding-Agenten (not "Coding-Agents")
- checksum file: die Prüfsummendatei (not "Checksummen-Datei")

## Git

- A pull request lands in the default branch as one squash commit. Its subject is the pull
  request title, a Conventional Commit, and its body ends with the `Signed-off-by:` trailer of
  the author. The history of the default branch is linear.
- Every commit is signed and signed off, `git commit -s`. After a rebase or any history edit,
  check both again.
- Update a branch with a rebase, never a merge from the default branch.

## Deviations

- The jobs `action-run-release` and `action-run-source` run `uses: ./action` in dry-run mode, not a
  task: they test the action the way a consumer calls it.
- The job `affected` runs no task and is no check. It only decides which macOS jobs run.
- `check:renovate-config` reads `renovate.json` as JSON and compiles its patterns. It does not
  know the schema of Renovate, because the npm package of Renovate fails the trust policy of
  mise at the moment.
- The image is not `FROM scratch`. `release-me run` starts the git program for the history walk,
  the release branch and the push, and `docker run ... run` is the documented use of the image.
  The final stage is `alpine` with `git` and `ca-certificates`, pinned by digest, running as
  user 65532.
- There is no Renovate workflow. Running Renovate needs a token secret and, for a rebase on
  demand, `pull_request_target`, so Renovate runs outside this repository.
