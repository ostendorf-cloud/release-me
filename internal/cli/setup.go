// Copyright 2026 Simon Ostendorf
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/ostendorf-cloud/release-me/internal/config"
	"github.com/ostendorf-cloud/release-me/internal/forge"
	forgegithub "github.com/ostendorf-cloud/release-me/internal/forge/github"
	forgegitlab "github.com/ostendorf-cloud/release-me/internal/forge/gitlab"
	"github.com/ostendorf-cloud/release-me/internal/history"
)

// sshRemoteHost and urlRemoteHost read the host out of an origin remote
// URL, in the same SSH shorthand, ssh:// or HTTPS forms history.Remote
// parses, to guess the forge when release-me.yaml names none.
var (
	sshRemoteHost = regexp.MustCompile(`^git@([^:]+):`)
	urlRemoteHost = regexp.MustCompile(`^(?:https?|ssh)://(?:[^@/]+@)?([^/]+)/`)
)

// setup resolves the repository root, loads release-me.yaml from it and
// builds the forge the configured "forge" key or the origin remote names.
func setup(ctx context.Context, stderr io.Writer, verbose bool) (_ context.Context, root string, cfg config.Config, f forge.Forge, logger *slog.Logger, err error) {
	logger = newLogger(stderr, verbose)

	cwd, err := os.Getwd()
	if err != nil {
		return ctx, "", config.Config{}, nil, logger, fmt.Errorf("release-me: working directory: %w", err)
	}

	root, err = history.Root(ctx, cwd)
	if err != nil {
		return ctx, "", config.Config{}, nil, logger, fmt.Errorf("release-me: repository root: %w", err)
	}

	cfg, err = config.Load(filepath.Join(root, "release-me.yaml"))
	if err != nil {
		return ctx, "", config.Config{}, nil, logger, fmt.Errorf("release-me: %w", err)
	}

	name, reason, err := resolveForgeName(ctx, root, cfg.Forge)
	if err != nil {
		return ctx, "", config.Config{}, nil, logger, fmt.Errorf("release-me: %w", err)
	}
	logger.Debug("resolved forge", "forge", name, "reason", reason)

	tokenEnv := forgeTokenEnv(name, cfg.TokenEnv, cfg.TokenEnvSet)
	token := os.Getenv(tokenEnv)
	logger.Debug("read token", "env", tokenEnv, "set", token != "")

	baseURL, err := resolveBaseURL(ctx, root, name, cfg.BaseURL, os.Getenv)
	if err != nil {
		return ctx, "", config.Config{}, nil, logger, fmt.Errorf("release-me: forge: %w", err)
	}
	built, err := buildForge(name, baseURL, token)
	if err != nil {
		return ctx, "", config.Config{}, nil, logger, fmt.Errorf("release-me: forge: %w", err)
	}
	return withGitAuth(ctx, remoteAuth(name, baseURL, token)), root, cfg, withChangelogHost(cfg, built), logger, nil
}

// resolveForgeName picks "github" or "gitlab": the configured forge key
// when set, otherwise "gitlab" when the origin remote's host names gitlab,
// "github" otherwise. reason explains the pick, for --verbose logging and
// for check to report.
func resolveForgeName(ctx context.Context, dir, configured string) (name, reason string, err error) {
	if configured != "" {
		return configured, "the forge key in release-me.yaml", nil
	}
	host, err := originRemoteHost(ctx, dir)
	if err != nil {
		return "", "", err
	}
	if strings.Contains(strings.ToLower(host), "gitlab") {
		return "gitlab", fmt.Sprintf("origin remote host %q names gitlab", host), nil
	}
	return "github", fmt.Sprintf("origin remote host %q does not name gitlab", host), nil
}

// forgeTokenEnv applies the per-forge default token environment variable
// when release-me.yaml leaves token-env out, the GitHub oriented default
// config.DefaultTokenEnv: a gitlab forge then reads
// forgegitlab.DefaultTokenEnv instead. A token-env the file names, even one
// equal to config.DefaultTokenEnv, is explicit and always honored.
func forgeTokenEnv(forgeName, configured string, explicit bool) string {
	if forgeName == "gitlab" && !explicit && configured == config.DefaultTokenEnv {
		return forgegitlab.DefaultTokenEnv
	}
	return configured
}

// ciServerURLEnv is the variable GitLab CI sets to the instance's base URL.
const ciServerURLEnv = "CI_SERVER_URL"

// resolveBaseURL picks the GitLab base URL: the base-url key, then the
// CI_SERVER_URL variable, then "" for the forge's own default,
// https://gitlab.com. GitHub has no base URL: its origin must be on
// github.com, whether the forge key names it or not.
//
// A base URL that did not come from release-me.yaml is checked against the
// origin remote's host before any request goes out, so the token of a self
// hosted repository never reaches gitlab.com by default: a differing host is
// an error naming the variable and the two hosts, never a URL, which could
// carry a credential. A key the file names is trusted as written, since an
// SSH remote can use another host name than the web address. A remote that
// cannot be read skips the check: nothing can be pushed or compared then.
func resolveBaseURL(ctx context.Context, dir, forgeName, configured string, getenv func(string) string) (string, error) {
	if forgeName == "github" {
		return configured, checkGitHubRemote(ctx, dir)
	}
	if forgeName != "gitlab" || configured != "" {
		return configured, nil
	}
	source, base := ciServerURLEnv, getenv(ciServerURLEnv)
	if base == "" {
		source, base = "the default base URL", forgegitlab.DefaultBaseURL
	}
	baseHost, ok := urlHostname(base)
	if !ok {
		return "", fmt.Errorf("base URL from %s has no host", source)
	}
	remote, err := originRemoteHost(ctx, dir)
	if err != nil {
		return base, nil
	}
	if remoteHost := hostname(remote); !strings.EqualFold(remoteHost, baseHost) {
		return "", fmt.Errorf("origin remote host %q differs from the host %q of %s: "+
			"set base-url in release-me.yaml or the %s variable to the GitLab instance, "+
			"so the token is not sent to the wrong host", remoteHost, baseHost, source, ciServerURLEnv)
	}
	return base, nil
}

// checkGitHubRemote refuses an origin that is not on github.com before any
// request goes out: the GitHub client always calls api.github.com, so the
// token of another host would be sent there. ssh.github.com is GitHub's host
// for SSH over port 443. An origin that is missing or cannot be read is
// refused too.
func checkGitHubRemote(ctx context.Context, dir string) error {
	remote, err := originRemoteHost(ctx, dir)
	if err != nil {
		return err
	}
	host := hostname(remote)
	if strings.EqualFold(host, "github.com") || strings.EqualFold(host, "ssh.github.com") {
		return nil
	}
	return fmt.Errorf("origin remote host %q is not github.com: GitHub Enterprise is not supported, "+
		"and an SSH host alias must be replaced by github.com in the origin URL, "+
		"so the token is not sent to the wrong host", host)
}

// urlHostname returns the host name of rawURL without its port, and false
// when it has none. It reports no parse error, which would quote rawURL.
func urlHostname(rawURL string) (string, bool) {
	u, err := url.Parse(rawURL)
	if err != nil || u.Hostname() == "" {
		return "", false
	}
	return u.Hostname(), true
}

// hostname strips the port from a host as originRemoteHost reads it.
func hostname(host string) string {
	if u, err := url.Parse("//" + host); err == nil && u.Hostname() != "" {
		return u.Hostname()
	}
	return host
}

// buildForge constructs the named forge's client.
func buildForge(name, baseURL, token string) (forge.Forge, error) {
	switch name {
	case "github":
		return forgegithub.New(token)
	case "gitlab":
		return forgegitlab.New(baseURL, token), nil
	default:
		return nil, fmt.Errorf("forge %q is neither %q nor %q", name, "github", "gitlab")
	}
}

// originRemoteHost reads the host out of the origin remote URL, in the SSH
// shorthand "git@host:owner/repo", "ssh://[user@]host/owner/repo" or
// "https://host/owner/repo" form, the same forms internal/history.Remote
// parses for the owner and repository name.
func originRemoteHost(ctx context.Context, dir string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", "remote", "get-url", "origin")
	cmd.Dir = dir
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("origin remote: %w: %s", err, strings.TrimSpace(stderr.String()))
	}
	remote := strings.TrimSpace(stdout.String())

	if m := sshRemoteHost.FindStringSubmatch(remote); m != nil {
		return m[1], nil
	}
	if m := urlRemoteHost.FindStringSubmatch(remote); m != nil {
		return m[1], nil
	}
	// The URL is never quoted: in GitLab CI it carries the job token.
	return "", errors.New("origin remote is neither an SSH nor an HTTPS URL")
}

// remoteAuth names the host the forge token may be sent to for git's own
// remote operations, and the user name the forge pairs it with: GitHub
// takes x-access-token, GitLab oauth2. A GitLab forge without a base URL
// is the default instance.
func remoteAuth(forgeName, baseURL, token string) gitAuth {
	switch forgeName {
	case "github":
		return gitAuth{host: "github.com", user: "x-access-token", token: token}
	case "gitlab":
		if baseURL == "" {
			baseURL = forgegitlab.DefaultBaseURL
		}
		if u, err := url.Parse(baseURL); err == nil {
			return gitAuth{host: u.Host, user: "oauth2", token: token}
		}
	}
	return gitAuth{}
}
