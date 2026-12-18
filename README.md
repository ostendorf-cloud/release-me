<!-- markdownlint-disable MD013 MD033 MD036 MD041 -->
<div align="center">

<h1>
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset=".github/assets/wordmark-dark.svg">
    <img src=".github/assets/wordmark.svg" alt="release-me" height="48">
  </picture>
</h1>

**Releases a repository from its commit history: changelog, next version, release pull request, tag and release**

[![Release](https://img.shields.io/github/v/release/ostendorf-cloud/release-me?style=flat-square&labelColor=24292f&color=00656e)](https://github.com/ostendorf-cloud/release-me/releases)
[![Licence](https://img.shields.io/badge/licence-Apache--2.0-00656e?style=flat-square&labelColor=24292f)](LICENSE)
[![CI](https://img.shields.io/github/actions/workflow/status/ostendorf-cloud/release-me/checks.yaml?label=CI&style=flat-square&labelColor=24292f)](https://github.com/ostendorf-cloud/release-me/actions/workflows/checks.yaml)
[![OpenSSF Scorecard](https://img.shields.io/ossf-scorecard/github.com/ostendorf-cloud/release-me?label=OpenSSF%20Scorecard&style=flat-square&labelColor=24292f)](https://scorecard.dev/viewer/?uri=github.com/ostendorf-cloud/release-me)

**[📚 Documentation](docs/)** · **[🤝 Contributing](CONTRIBUTING.md)** · **[🔒 Security](SECURITY.md)**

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

[The action reference](docs/action.md) shows the GitHub Action, and [the configuration reference](docs/configuration.md) lists every key.

## 🛠️ Development

```sh
task setup   # install the pinned tools
task check   # every check, in parallel
```

[CONTRIBUTING.md](CONTRIBUTING.md) explains how to propose a change.

## 📄 Licence

[Apache License 2.0](LICENSE).
