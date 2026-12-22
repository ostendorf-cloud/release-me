---
name: setup-release-me
description: >-
  Sets up release-me in a GitHub or GitLab repository with no release tool yet: release-me.yaml
  and the release workflow or pipeline, proven by release-me check and next. Use when the user
  wants to set up, add or adopt release-me, or start releasing a repository with it.
---

# setup-release-me

Give a repository a working **release-me** setup: one `release-me.yaml`, the labels it names,
one release workflow or pipeline, and a `check` and `next` run proving they agree.
Read the references at the pinned release, never `main`, and take them over the README, which
only summarizes them:
`https://github.com/ostendorf-cloud/release-me/blob/v<version>/docs/04.reference/1.configuration.md`
for every
`release-me.yaml` key and `.../docs/04.reference/3.github-action.md` for every action input and
output. For GitLab, read `.../docs/02.guides/2.release-with-gitlab.md`. This skill decides
which of them the repository needs.

## When to use

The repository has no release tool yet, or one other than release-please, and the user wants
to release it with release-me. A repository on release-please goes to the
`migrate-release-please-to-release-me` skill instead.

## Steps

### 1. Survey

Read the repository. Every row below comes from a command or a file, never from a guess.

- Determine the forge from `origin` first. GitHub follows this file. GitLab, also a self-hosted
  instance whose host does not say so, follows [references/gitlab.md](references/gitlab.md)
  wherever that file replaces a rule. Any other forge ends the run, because release-me supports
  GitHub and GitLab only. When the host does not tell, ask the human.
- On GitHub, query the default branch and the allowed merge methods:

  ```sh
  gh api graphql -F owner='{owner}' -F name='{repo}' --jq .data.repository -f query='
    query($owner: String!, $name: String!) { repository(owner: $owner, name: $name) {
      nameWithOwner defaultBranchRef { name } mergeCommitAllowed squashMergeAllowed rebaseMergeAllowed } }'
  ```

  GraphQL, because the REST repository endpoint returns the merge fields only to a token with
  push access.
- A `release-please-config.json` hands the run to the
  `migrate-release-please-to-release-me` skill, an optional call: where it is not installed,
  the run ends here and names the release-please setup as the reason. Any other release tool
  (`.releaserc*`, `.changeset/`, a workflow running semantic-release) is named in the plan and
  removed in the same change, because two tools tagging one history race each other.
- List the existing tags with `git tag --list --sort=-v:refname | head -20`. Their scheme
  becomes the tag prefix, so release-me continues from the last one: `vX.Y.Z` is the implicit
  main component, `name@vX.Y.Z` a component with `tag-prefix: name@v`.
- Find each separately versioned package and the file carrying its version (`package.json`,
  `Chart.yaml`, `Cargo.toml`, `pyproject.toml`, a Go constant). Each is a component. One package
  at the root is the implicit main component and needs no `components` key.
- Find the version to pin with
  `gh api repos/ostendorf-cloud/release-me/releases/latest --jq .tag_name`. Without a release,
  a 404, there is nothing to pin, and the run ends with that finding. Without `gh`, read the
  field `tag_name` of
  `curl -fsSL https://api.github.com/repos/ostendorf-cloud/release-me/releases/latest`.

Done when a survey table lists forge, merge methods, every component with its path, version
file and tag scheme, and the pinned version, each row filled or marked absent.

### 2. Decide

Four choices belong to the human, so ask each once, recommendation first:

- **Versioning**, only with more than one component: `independent` (each its own line),
  `linked` (one shared line, only changed components release) or `locked` (one shared line,
  every component releases together).
- **Release pull requests**, only with more than one component and not `locked`, which always
  shares one: `per-component` (the default, one each) or `shared` (one for every component with
  something to release), written as `release-pull-request: shared`. A shared title names every
  component and version and must fit GitHub's 256 characters, about eight 20-character names.
  `pr` refuses a longer one, so recommend `per-component` for a larger family. A body with
  several components, `shared` or `locked`, gives each a `## <name>` heading by default. Leave
  `release-pull-request-layout` out unless the human asks for `details` or `compact`.
  Every release pull request body opens with a collapsed "How this release works" guide. Leave
  `release-pull-request-guide` out too, and write `release-pull-request-guide: false` only
  when the human asks to drop it.
  Leave
  `release-pull-request-title` and `release-pull-request-shared-title` out unless the human
  asks for another title.
- Pre-releases are wanted, or turned off with `alpha`, `beta` and `rc` set to `false` under
  `labels.prerelease`, so the repository needs only the pending and tagged labels. A type of
  another name, such as `next`, goes under `labels.prerelease` too, with its own label.
- On GitHub (GitLab: see the reference file), use a GitHub App token (recommended: its release
  pull requests trigger checks and the release commit is attributed to its bot) or the token of
  the repository, `secrets.GITHUB_TOKEN`. The permissions follow the choice:
  - App: the App has `contents: write`, `pull-requests: write` and `issues: write`. The job has
    `contents: read` only.
  - `secrets.GITHUB_TOKEN`: the job has `contents: write`, `pull-requests: write` and
    `issues: write`. The release pull requests it opens trigger no checks.

Everything else is derived:

- **`changelog-source`** from the merge methods (GitLab: see the reference file), first match
  wins: merge commits allowed, in any combination, is `first-parent`; otherwise squash allowed,
  alone or beside rebase, is `squash`; rebase only is `all`.
- **`files`** per component from its version file: `package.json` with updater `json` and key
  `version`, `Chart.yaml` with `helm`, `Cargo.toml` with `toml` and key `package.version`,
  `pyproject.toml` with `toml` and key `project.version`, or `tool.poetry.version` where the
  version sits under `[tool.poetry]` instead, a Go constant with `go` and the constant's name
  as key, a `pom.xml` with `xml` and key `project.version`, a `.csproj` with `xml` and key
  `Project.PropertyGroup.Version`, a `version.txt` or `VERSION` file holding only the version
  with `plain`. A language version file takes the updater named after it, no key: `python` for
  `setup.py`, `setup.cfg` or an `__init__.py` holding `__version__`, `ruby` for a
  `version.rb`, `elixir` for `mix.exs`, `ocaml` for an `.opam` file or `dune-project`, `r` for
  `DESCRIPTION`, `bazel` for `MODULE.bazel`, `dart` for `pubspec.yaml`, `sfdx` for
  `sfdx-project.json`, `terraform-module` for a `versions.tf`, `krm-blueprint` for a manifest
  carrying a `cnrm.cloud.google.com/blueprint` annotation. An Expo `app.json` takes `expo` with
  the Expo SDK version as key, beside its `package.json` with `json` and key `version`. A
  `composer.json` takes `json` with key `version`. A lockfile next to it is listed too:
  `package-lock.json` or
  `npm-shrinkwrap.json` with `npm-lock`, `Cargo.lock` with `cargo-lock` and the crate name as
  key, `Gemfile.lock` with `gemfile-lock` and the gem name as key.

Done when every key the plan writes is either answered by the human or derived above.

### 3. Plan, then write

Show the complete `release-me.yaml`, the labels the repository lacks and the workflow or
pipeline, then write after confirmation:

- `release-me.yaml` at the repository root, carrying only keys that differ from the defaults.
- The labels: every one `release-me.yaml` names, compared against
  `gh api repos/{owner}/{repo}/labels --paginate --jq '.[].name'` (GitLab: see the reference
  file). List each missing one in the plan as a label release-me will create: `check` and `pr`
  create it, because `labels.create-missing` defaults to `true`. When the human wants to create
  the labels, write `labels.create-missing: false`, and the human creates them before step 4.
- On GitHub (GitLab: see the reference file), `.github/workflows/release.yaml` from
  `docs/04.reference/3.github-action.md`'s "Triggering the workflow" section:
  - `push` to the default branch plus `pull_request` with types `labeled` and `unlabeled`.
  - A job guard that lets a label run handle only release pull requests of the repository
    itself. Three conditions together: the head repository is the repository itself, the head
    branch starts with `release-me/`, and the changed label is one of the configured pending,
    tagged and pre-release label names. `.github/workflows/release.yaml` of
    `ostendorf-cloud/release-me` at the pinned release shows the condition.
  - A checkout of the base branch with `fetch-depth: 0` and `persist-credentials: false`
    (release-me reads and publishes its branch with the token alone). The App way passes the
    App token to the checkout as `token`.
  - The job permissions of the token chosen in step 2.
  - `ostendorf-cloud/release-me/action` pinned to the release's commit SHA with the version as
    a trailing comment.
  - A step that builds or publishes runs only when the action output `tags` is not empty, such
    as `if: steps.release.outputs.tags != ''`. The action step needs an `id` for that, and a
    separate job needs `tags` as a job output.

Done on GitLab as the reference file says, and its list of untried behavior was shown.

Done on GitHub when both files exist, the missing labels were listed, the guard also checks the
head repository and the `release-me/` branch prefix, the permissions match the chosen token,
and the guard's label list equals the pending, tagged and pre-release labels in
`release-me.yaml`, name for name, every one of a list.

### 4. Prove

Run the pinned version locally, through mise:

```sh
mise exec ubi:ostendorf-cloud/release-me@<version> -- release-me check
mise exec ubi:ostendorf-cloud/release-me@<version> -- release-me next
```

- `check` creates every missing label in the repository, so run it only after the human
  confirmed the plan.
- `check` passes. It needs the token in the environment, `GITHUB_TOKEN` or `GITLAB_TOKEN`.
  Without one locally, report that the check is still open instead of calling the setup proven.
- `next` prints one line per component. A component with existing tags continues from its last
  one. One that reports its initial version despite such tags has the wrong prefix, and the run
  goes back to step 1.

Done when both outputs are shown to the human.

## Guardrails

- Hand the change over uncommitted, and the human commits and pushes it.
- Repository settings are reported, never changed. The one exception is the missing labels that
  `check` creates after the plan is confirmed.
- Tags are release-me's from the first run on: the setup creates none.
