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

release-me reads the commit history since the last tag, writes one changelog entry per pull request and takes the next version from Conventional Commits. It opens a release pull request, and on merge it creates the tag and the release. It works on GitHub and GitLab, self hosted included.

## 🚧 Status

Released as version 0.x. Every release and its changes are listed in [CHANGELOG.md](CHANGELOG.md).

## 🚀 Quick start

Install the binary with [mise](https://mise.jdx.dev), then check the setup and print the next version in a repository with a `release-me.yaml` and a forge token in `GITHUB_TOKEN` (`GITLAB_TOKEN` for GitLab):

```sh
mise use ubi:ostendorf-cloud/release-me
release-me check     # configuration, labels and token
release-me next      # next version, nothing written
```

The documentation shows the [first release](docs/01.getting-started/3.first-release.md), the job for [GitHub Actions](docs/02.guides/1.release-with-github-actions.md) and for [GitLab](docs/02.guides/2.release-with-gitlab.md), and every key in [the configuration reference](docs/04.reference/1.configuration.md).

## 🛠️ Development

```sh
task setup   # install the pinned tools
task check   # every check, in parallel
```

[CONTRIBUTING.md](CONTRIBUTING.md) explains how to propose a change. `task dev:docs` serves the documentation with reload.

## 📄 License

[Apache License 2.0](LICENSE).
