# release-me

Release automation for repositories that merge with merge commits. One changelog entry per
pull request, versions from Conventional Commits, a release pull request, a tag and a release.

## What it does

- Reads commit history since the last tag in a configurable changelog mode, the first parent
  history by default: a merge commit is one entry, its pull request title is the text, a
  commit directly on the default branch is its own entry. See
  [Changelog modes](docs/changelog-modes.md).
- Computes the next version from the entry types. Pre-releases through a label on the release
  pull request.
- Opens and updates one release pull request per component, or one shared by every component,
  with the changelog, bumps the version in the files you list, and on merge creates the tag and
  the release.
- Works against GitHub and GitLab, self hosted included, through the same forge interface.

## Install

Through [mise](https://mise.jdx.dev), from the GitHub release's binaries:

```sh
mise use ubi:ostendorf-cloud/release-me
```

As a GitHub Action, pinned to a commit digest, the convention every action in this
organisation follows. `release-me run` opens and updates pull requests, creates tags and
releases, deletes a released release branch and creates a label missing from the repository, so
the job needs `contents: write`, `pull-requests: write` and `issues: write`, the last one for
creating a label through the REST API's Issues endpoint; `secrets.GITHUB_TOKEN`
cannot trigger the checks on the release pull request it opens, a repository or GitHub App
token can.

```yaml
permissions:
  contents: write
  pull-requests: write
  issues: write

steps:
  - uses: actions/create-github-app-token@v3
    id: app-token
    with:
      client-id: ${{ vars.APP_CLIENT_ID }}
      private-key: ${{ secrets.APP_PRIVATE_KEY }}
  - uses: ostendorf-cloud/release-me/action@<commit sha>  # <version>
    with:
      token: ${{ steps.app-token.outputs.token }}
```

Pin the commit SHA of a release and keep the trailing comment at the version that SHA was
released as, so a dependency bot can move both together.

A GitHub App token also gets the release commit signed by GitHub, see
[signed release commits](docs/commands.md#signed-release-commits). See
[the Action reference](docs/action.md) for every input and
output, the `github-release-draft-until-assets-attach` workflow shapes, the labeled-trigger guard, and
[Bootstrap](docs/action.md#bootstrap) for the first release before any binary exists.

As a container image, for runners with an image cache:

```sh
docker run --rm -e GITHUB_TOKEN ghcr.io/ostendorf-cloud/release-me:<version> run
```

The image is one multi-platform manifest list for `linux/amd64` and `linux/arm64`.
Images are tagged with the released version, without the `v`. A stable release also moves
`latest`, a pre-release does not, so `:latest` is the newest stable release.

## Use

```sh
release-me next        # next version, nothing written
release-me changelog   # entries for the next version, nothing written
release-me pr          # create or update the release pull requests
release-me release     # tag and release merged release pull requests
release-me run         # pr then release, the CI entry point
release-me check       # config, labels and token
release-me comment     # apply a release-as or release-notes comment command
release-me migrate release-please   # translate a release-please setup, nothing written
release-me version     # print the version of release-me itself
```

`pr`, `release` and `run`, the three commands that write, accept `--dry-run`: it prints what
would change and writes nothing, not even a branch. `comment` has no `--dry-run`. `--verbose`
enables debug logging on stderr, on every command but `version`.

Every command that acts on the history loops over the configured components, in
`release-me.yaml`'s order, or the single implicit `main` component a repository without
`components` carries; `migrate` translates the whole configuration and `version` reads none of
it. `--component <name>` limits a command to one. Output lines are prefixed with the
component's name, `"<name>: <line>"`, only when a command runs more than one component; a run
limited to one component, by `--component` or because the repository has only one, prints
unprefixed lines, the same shape a single-component repository always has.

`next` prints the next version and the bump reason per component, for example `0.2.0 (feat)`,
or a forced version's own reason; see [commands](docs/commands.md) and
[overrides](docs/overrides.md). `changelog` prints the rendered entries for that version. Both
print nothing for a component with nothing to release.

`pr` creates or updates the release pull requests, one per component or one shared by every
component. `release` tags and releases merged release pull requests still carrying the pending
label, and resumes publishing a release left a draft under
`github-release-draft-until-assets-attach`. `run` is `pr` then `release` for every component, the
CI entry point. `check` validates the
configuration, the release labels and the token, and prints which forge it resolved and why.
`comment` applies a release-as or
release-notes comment command posted on the release pull request. `migrate release-please`
translates a release-please setup to `release-me.yaml`, writing nothing itself. `version`
prints the version of release-me itself and reads neither the configuration nor the repository.
A pre-release type label on the open release pull request turns its next run into a
pre-release. See
[commands](docs/commands.md) for the full reference, including pull request branch naming,
rerun behavior and pre-releases.

A pull request body can carry a notes block for the release, an override block replacing its
changelog entries, or a `Release-As`/`Release-Component` footer in a commit message forcing
the version or attributing it to a component. A comment on the release pull request can do the
same for version and notes without editing the body. See [overrides](docs/overrides.md) for
the full reference.

`changelog-source` selects which commits become changelog entries: `first-parent` (default),
`squash`, `all` or `nested`. See [changelog modes](docs/changelog-modes.md) for what each mode
reads and renders.

The top-level `versioning` key chooses how configured components' versions relate to each
other: `independent` (default), `locked` or `linked`. The configured components of one
repository are its family, the word the reference uses for them wherever a version, a
pre-release counter or a forced version is shared across all of them. A shared release pull
request, one pull request for every component instead of one each, is available as an option in
any mode. See
[versioning modes](docs/versioning-modes.md) for the full reference.

### Forge

Every command talks to the forge the `forge` config key names. Without that key, a GitLab
origin remote selects the GitLab forge, by its host naming `gitlab`; anything else selects
GitHub.

GitHub reads its token from `token-env`, default `GITHUB_TOKEN`. GitLab reads its token from
`token-env` too, but defaults to `GITLAB_TOKEN` instead when `token-env` is left unset, and
sends it in the `PRIVATE-TOKEN` header. An explicit `token-env`, even `GITHUB_TOKEN`, is always
honoured. GitLab's base URL comes from the `base-url` config key, then the `CI_SERVER_URL`
variable GitLab CI sets, then `https://gitlab.com`. Without `base-url`, release-me refuses to
run when the origin remote's host differs from that URL's host, so a self hosted project never
sends its token to gitlab.com. A request that is redirected to another host is refused too.

A `ci/gitlab-ci.yaml` job template in this repository downloads the release binary, checks it
against the release checksums and runs `release-me run` on the default branch only. It runs on
an `alpine` image, because GitLab starts a job script through a shell and the release-me
container image has none.

```yaml
include:
  - remote: https://raw.githubusercontent.com/ostendorf-cloud/release-me/vX.Y.Z/ci/gitlab-ci.yaml
```

- Replace `vX.Y.Z` with a [release tag](https://github.com/ostendorf-cloud/release-me/releases).
  The template carries the version of its own tag, so the tag pins the binary too.
- The job runs in the default `deploy` stage, so no `stages` list is needed.
- Create a project access token with the Maintainer role and the `api` and `write_repository`
  scopes. Store it as a masked and protected CI/CD variable named `GITLAB_TOKEN`. The job
  token cannot push the release branch by default, so the job gives git this token through a
  credential helper in the container's global git config. The helper reads the variable when
  git asks, so the token is written to no file, and `origin` carries no credential.
- The job sets `GIT_DEPTH` to `0` and fetches every tag, since release-me walks the history
  from the last tag.
- To run another release than the tag's, set `RELEASE_ME_VERSION` under `release-me:
  variables:` in the project's own `.gitlab-ci.yml`. A project CI/CD variable ranks below it.
- A release commit made through the API is signed only where web based commit signing is on
  for the project. `pr` warns when it is not.

## Configuration

`release-me.yaml` at the repository root. A repository without `components` is one component.

```yaml
initial-version: 0.1.0
bump-minor-pre-major: true
hidden-types: [chore, docs, ci, style, refactor, test, build, other]
changelog-path: CHANGELOG.md
labels:
  pending: "release: pending"
  tagged: "release: tagged"
  prerelease:
    alpha: "release: alpha"
    beta: "release: beta"
    rc: "release: rc"
files:
  - path: cmd/cli/version.go
    updater: marker
```

| Key | Purpose | Default | Required |
| --- | --- | --- | --- |
| `initial-version` | Version used when no tag exists yet. | `0.1.0` | No |
| `bump-minor-pre-major` | Turns a major bump into a minor one below `1.0.0`. | `false` | No |
| `bump-patch-for-minor-pre-major` | Turns a minor bump into a patch one below `1.0.0`. | `false` | No |
| `release-as` | Forces the next version while it is greater than the last tag. | none | No |
| `versioning-strategy` | How a release bumps the version: `default`, `always-bump-patch`/`-minor`/`-major`, `service-pack` or `dependency-manifest`. | `default` | No |
| `hidden-types` | Entry types hidden from the changelog; the list replaces the default rather than extending it. | `chore, docs, ci, style, refactor, test, build, other` | No |
| `changelog-sentence-case` | Upper cases the first letter of every changelog entry. | `false` | No |
| `changelog-authors` | Credits each changelog entry's author after its description. | `false` | No |
| `changelog-sections` | Renames, reorders or adds changelog sections per type. | `Features`, `Bug Fixes`, `Performance`, `Reverts` | No |
| `changelog-commit-links` | Links each changelog entry's commit. | `false` | No |
| `changelog-issue-references` | Links the issues each changelog entry closes. | `false` | No |
| `fallback-type` | Type assigned to text that does not parse as a conventional commit. | `other` | No |
| `token-env` | Environment variable holding the forge token. | `GITHUB_TOKEN`, `GITLAB_TOKEN` for a GitLab forge | No |
| `forge` | `github` or `gitlab`. See [Forge](#forge). | guessed from the origin remote's host | No |
| `base-url` | The forge's base URL, GitLab only. | `CI_SERVER_URL`, then `https://gitlab.com` | No |
| `changelog-path` | Changelog file path. | `CHANGELOG.md` | No |
| `skip-changelog` | Leaves the changelog file alone; the release pull request still carries the section. | `false` | No |
| `changelog-source` | Which commits become changelog entries. | `first-parent` | No |
| `changelog-type` | Changelog from the entries (`default`) or GitHub's generated release notes (`github`). | `default` | No |
| `changelog-host` | Web address every changelog link points at. | the forge's own | No |
| `changelog-date-format` | Format of the date in each version heading. | `%Y-%m-%d` | No |
| `labels.pending` / `labels.tagged` | Label names `pr`, `release` and `check` use, one or a list. | `release: pending` / `release: tagged` | No |
| `labels.extra` | Labels `pr` adds to every release pull request it opens. | none | No |
| `labels.prerelease` | Pre-release type labels: built-in `alpha` / `beta` / `rc`, plus any further type. | `release: alpha` / `release: beta` / `release: rc` | No |
| `author.name` / `author.email` | Ignored, still accepted; `check` and `pr` warn when set. | `release-me` / `release-me[bot]@users.noreply.github.com` | No |
| `files` | Files `pr` bumps to the next version. | none | No |
| `major-tag` | Moves the major tag on every stable release. | `false` | No |
| `versioning` | How components' versions relate to each other. | `independent` | No |
| `release-pull-request` | One release pull request per component or one shared by every component. | `per-component`, always `shared` in `locked` | No |
| `release-pull-request-layout` | How a release pull request with several components lays out each one: `headings`, `details` or `compact`. | `headings` | No |
| `release-pull-request-guide` | Whether every release pull request body opens with the collapsed "How this release works" guide. | `true` | No |
| `release-pull-request-title` | Title pattern of a component's own release pull request. | `chore(${component}): release v${version}` | No |
| `release-pull-request-shared-title` | Title pattern of the release pull request every component shares. | `chore: release ${releases}`, locked `chore: release v${version} (${components})` | No |
| `release-pull-request-draft` | Opens every release pull request as a draft. | `false` | No |
| `release-pull-request-header` | Free text above every release pull request body. | none | No |
| `release-pull-request-footer` | Free text below every release pull request body. | none | No |
| `signoff` | `Name <email>` the release commit carries a `Signed-off-by:` trailer for. | none | No |
| `github-release-draft-until-assets-attach` | Drafts every release instead of publishing it immediately. | `false` | No |
| `force-tag-creation` | Creates the tag before the release; `false` leaves it to the release's publish. | `true` | No |
| `include-v-in-release-name` | Keeps the `v` before the version in the release name. | `true` | No |
| `skip-github-release` | Tags a merged release pull request without creating a GitHub release. | `false` | No |
| `github-release-draft` | Creates each GitHub release as a draft and leaves it for a human to publish. | `false` | No |
| `comment-mention` | Mention prefix for `release-as`/`release-notes` comment commands. | `@release-me` | No |
| `workspaces` | Package managers whose local dependencies release a dependent with its dependency. | none | No |
| `delete-release-branch` | Deletes a release branch once `release` has tagged and released it. | `true` | No |
| `always-link-local` | Links every node dependency on a local package name, not only satisfied ranges. | `true` | No |
| `exclude-paths` | Subpaths whose changes never count for a component. | none | No |
| `components` | Maps a name to a path and optional per-component overrides. | none, one implicit `main` component | No |

See [the configuration reference](docs/configuration.md) for every key's full behavior, the
[`files` updater types](docs/configuration.md#files), and the `components` rules.

## Agent skills

`skills/` carries agent skills for coding agents, installed through [skills.sh](https://skills.sh):

```sh
npx skills add ostendorf-cloud/release-me
```

- `setup-release-me`: sets up release-me in a repository with no release tool yet, from the
  survey of its packages and tags to a `release-me check` and `release-me next` that pass.
- `migrate-release-please-to-release-me`: moves a repository from release-please to release-me
  through `release-me migrate`, settling every warning it prints, rewiring whatever consumed
  release-please's outputs, and proving each component continues from its last tag.

## Development

```sh
task setup
task --list
task check
```

One target per check, one CI job per target. `check` only calls the small targets. See
[CONTRIBUTING.md](CONTRIBUTING.md) for how to propose a change.

## License

Apache-2.0. See `LICENSE`.

See [SECURITY.md](SECURITY.md) for how to report a vulnerability.
