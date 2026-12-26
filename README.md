<!-- markdownlint-disable MD013 MD033 MD036 MD041 -->
<div align="center">

<h1>
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset=".github/assets/wordmark-dark.svg">
    <img src=".github/assets/wordmark.svg" alt="release-me" height="48">
  </picture>
</h1>

**Releases a repository from its commit history: changelog, next version, release pull request, tag and release**

[![Release](https://img.shields.io/github/v/release/ostendorf-cloud/release-me?style=flat-square&labelColor=24292f&color=6741ca)](https://github.com/ostendorf-cloud/release-me/releases)
[![License](https://img.shields.io/badge/license-Apache--2.0-6741ca?style=flat-square&labelColor=24292f)](LICENSE)
[![CI](https://img.shields.io/github/actions/workflow/status/ostendorf-cloud/release-me/checks.yaml?label=CI&style=flat-square&labelColor=24292f)](https://github.com/ostendorf-cloud/release-me/actions/workflows/checks.yaml)
[![OpenSSF Scorecard](https://img.shields.io/ossf-scorecard/github.com/ostendorf-cloud/release-me?label=OpenSSF%20Scorecard&style=flat-square&labelColor=24292f)](https://scorecard.dev/viewer/?uri=github.com/ostendorf-cloud/release-me)

**[📚 Documentation](docs/01.getting-started/1.what-is-release-me.md)** · **[🤝 Contributing](CONTRIBUTING.md)** · **[🔒 Security](SECURITY.md)**

</div>

---

## ✨ What it is

release-me reads the commit history since the last tag and writes one changelog entry per pull request. It takes the next version from Conventional Commits, opens a release pull request with the changelog, and creates the tag and the release when you merge that pull request. It runs on github.com and GitLab, self hosted GitLab instances included.

## 🎯 Why release-me

- By default it reads the first parent history. A merge commit is one entry, and the title of its pull request is the text. [Changelog modes](docs/03.concepts/1.changelog-modes.md) lists the other three.
- One configuration and one forge interface serve GitHub and GitLab. The GitHub Action and the GitLab job template run the same commands.
- The tool is one static binary, so the runner needs no Node.js. Every release has Cosign signatures, an SBOM and provenance, see [Verify a release](docs/02.guides/6.verify-a-release.md).
- A label on the release pull request makes a run a pre-release (`alpha`, `beta`, `rc` or your own). Several components in one repository release by path.

The [comparison](docs/03.concepts/4.compared-with-other-tools.md) sets release-me next to release-please, releaser-pleaser, bumpthis, semantic-release and Changesets, with a source for each answer and the date it was checked. Another tool fits better in these cases:

- You use Gitea, Forgejo or Bitbucket Cloud. release-me supports GitHub and GitLab only.
- The same tool has to publish packages to a registry. release-me creates the tag and the release and stops there.
- You want releases straight from CI without a release pull request, as semantic-release does.
- Authors describe each change in a file of the pull request, as Changesets does.

## 🧰 What you need

- A Git repository on GitHub or GitLab, with Conventional Commit titles on the pull requests you merge.
- A `release-me.yaml` at the repository root.
- A token for the forge in `GITHUB_TOKEN`, or in `GITLAB_TOKEN` for GitLab.
- Git 2.31 or newer on the machine that runs release-me.

## 🚀 Quick start

Install the binary with [mise](https://mise.jdx.dev), then check the setup and print the next version:

```sh
mise use ubi:ostendorf-cloud/release-me
release-me check     # configuration, labels and token
release-me next      # next version, nothing written
```

## 📦 Install in CI

The GitHub Action, pinned to the commit of release v0.7.0. The token comes from a GitHub App, see [Release with GitHub Actions](docs/02.guides/1.release-with-github-actions.md):

```yaml
steps:
  - uses: actions/create-github-app-token@f418cff399f7aef4c2f0ad47e25ca7a6abbdd6fc  # v3.4.0
    id: app-token
    with:
      client-id: ${{ vars.APP_CLIENT_ID }}
      private-key: ${{ secrets.APP_PRIVATE_KEY }}
  - uses: actions/checkout@3d3c42e5aac5ba805825da76410c181273ba90b1  # v7.0.1
    with:
      fetch-depth: 0
      persist-credentials: false
  - uses: ostendorf-cloud/release-me/action@57ee03933d0564f6c094448ccff32ef97ff69f5d  # v0.7.0
    with:
      token: ${{ steps.app-token.outputs.token }}
```

The GitLab job, from a release tag. It needs a masked `GITLAB_TOKEN` variable, see [Release with GitLab](docs/02.guides/2.release-with-gitlab.md):

```yaml
include:
  - remote: https://raw.githubusercontent.com/ostendorf-cloud/release-me/v0.7.0/ci/gitlab-ci.yaml
```

Other ways to get the tool:

- Download an archive for Linux or macOS from the [releases](https://github.com/ostendorf-cloud/release-me/releases) and check it against the checksums file, see [Install](docs/01.getting-started/2.install.md).
- Run the container image `ghcr.io/ostendorf-cloud/release-me:0.7.0`.
- From version 0.8.0, install the Homebrew formula with `brew install ostendorf-cloud/tap/release-me`.

## 📚 Documentation

The [first release](docs/01.getting-started/3.first-release.md) walks through `release-me.yaml`, `check`, `next` and the first release pull request. The [configuration reference](docs/04.reference/1.configuration.md) lists every key. [Migrate from release-please](docs/02.guides/4.migrate-from-release-please.md) translates an existing setup.

## 🤝 Contributing

[CONTRIBUTING.md](CONTRIBUTING.md) explains how to build release-me, run the checks and propose a change.

## 📄 License

[Apache License 2.0](LICENSE). The legal texts of the landing page are not part of it and are all rights reserved, see [NOTICE](NOTICE).
