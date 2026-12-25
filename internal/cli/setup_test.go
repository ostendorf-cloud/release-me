// Copyright 2026 Simon Ostendorf
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"strings"
	"testing"

	"github.com/ostendorf-cloud/release-me/internal/config"
	forgegithub "github.com/ostendorf-cloud/release-me/internal/forge/github"
	forgegitlab "github.com/ostendorf-cloud/release-me/internal/forge/gitlab"
)

func TestResolveForgeNamePrefersTheConfiguredForge(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	runGit(t, dir, "init", "-q", "-b", "main")
	runGit(t, dir, "remote", "add", "origin", "git@gitlab.example.com:group/project.git")

	name, reason, err := resolveForgeName(t.Context(), dir, "github")
	if err != nil {
		t.Fatalf("resolveForgeName() error = %v", err)
	}
	if name != "github" {
		t.Fatalf("resolveForgeName() name = %q, want %q", name, "github")
	}
	if reason == "" {
		t.Fatal("resolveForgeName() reason is empty")
	}
}

func TestResolveForgeNameFallsBackToTheRemoteHost(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name      string
		remoteURL string
		want      string
	}{
		{name: "an SSH gitlab host selects gitlab", remoteURL: "git@gitlab.example.com:group/project.git", want: "gitlab"},
		{name: "an HTTPS gitlab host selects gitlab", remoteURL: "https://gitlab.com/group/project.git", want: "gitlab"},
		{name: "a GitHub host selects github", remoteURL: "git@github.com:owner/repo.git", want: "github"},
		{name: "a host without gitlab in its name selects github", remoteURL: "git@git.example.com:owner/repo.git", want: "github"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			runGit(t, dir, "init", "-q", "-b", "main")
			runGit(t, dir, "remote", "add", "origin", tc.remoteURL)

			name, _, err := resolveForgeName(t.Context(), dir, "")
			if err != nil {
				t.Fatalf("resolveForgeName() error = %v", err)
			}
			if name != tc.want {
				t.Fatalf("resolveForgeName() name = %q, want %q", name, tc.want)
			}
		})
	}
}

func TestResolveForgeNameFailsWithoutAnOriginRemote(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	runGit(t, dir, "init", "-q", "-b", "main")

	if _, _, err := resolveForgeName(t.Context(), dir, ""); err == nil {
		t.Fatal("resolveForgeName() error = nil, want an error")
	}
}

func TestForgeTokenEnv(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name       string
		forgeName  string
		configured string
		explicit   bool
		want       string
	}{
		{
			name:       "a gitlab forge at the default token-env reads GITLAB_TOKEN",
			forgeName:  "gitlab",
			configured: config.DefaultTokenEnv,
			want:       forgegitlab.DefaultTokenEnv,
		},
		{
			name:       "a gitlab forge with an explicit token-env keeps it",
			forgeName:  "gitlab",
			configured: "CUSTOM_TOKEN",
			explicit:   true,
			want:       "CUSTOM_TOKEN",
		},
		{
			name:       "a gitlab forge with an explicit GITHUB_TOKEN honors it",
			forgeName:  "gitlab",
			configured: config.DefaultTokenEnv,
			explicit:   true,
			want:       config.DefaultTokenEnv,
		},
		{
			name:       "a github forge keeps the configured token-env",
			forgeName:  "github",
			configured: config.DefaultTokenEnv,
			want:       config.DefaultTokenEnv,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := forgeTokenEnv(tc.forgeName, tc.configured, tc.explicit)
			if got != tc.want {
				t.Fatalf("forgeTokenEnv(%q, %q, %v) = %q, want %q", tc.forgeName, tc.configured, tc.explicit, got, tc.want)
			}
		})
	}
}

func TestResolveForgeNameReasonNeverQuotesACredential(t *testing.T) {
	t.Parallel()
	const secret = "placeholder-placeholder"
	cases := []struct {
		name      string
		remoteURL string
	}{
		{name: "a mail address as user name", remoteURL: "https://me@mail.com:" + secret + "@git.example.com/group/project.git"},
		{name: "a password with an invalid character", remoteURL: "https://me@mail.com:" + secret + "^x@git.example.com/group/project.git"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			runGit(t, dir, "init", "-q", "-b", "main")
			runGit(t, dir, "remote", "add", "origin", tc.remoteURL)

			_, reason, err := resolveForgeName(t.Context(), dir, "")
			if err != nil {
				t.Fatalf("resolveForgeName() error = %v", err)
			}
			if strings.Contains(reason, secret) || !strings.Contains(reason, `"git.example.com"`) {
				t.Fatalf("resolveForgeName() reason = %q, want the host and no credential", reason)
			}
		})
	}
}

func TestResolveBaseURL(t *testing.T) {
	t.Parallel()
	const secret = "placeholder-placeholder"
	cases := []struct {
		name       string
		forgeName  string
		remote     string
		configured string
		ciServer   string
		want       string
		wantErr    []string
	}{
		{
			name:       "a configured base-url wins over CI_SERVER_URL",
			forgeName:  "gitlab",
			remote:     "git@git.example.com:group/project.git",
			configured: "https://git.example.com",
			ciServer:   "https://other.example.com",
			want:       "https://git.example.com",
		},
		{
			name:       "a configured base-url is trusted when the remote host differs",
			forgeName:  "gitlab",
			remote:     "git@ssh.example.com:group/project.git",
			configured: "https://git.example.com",
			want:       "https://git.example.com",
		},
		{
			name:      "CI_SERVER_URL is the fallback and keeps its port",
			forgeName: "gitlab",
			remote:    "https://gitlab-ci-token:" + secret + "@git.example.com:8443/group/project.git",
			ciServer:  "https://git.example.com:8443",
			want:      "https://git.example.com:8443",
		},
		{
			name:      "no variable and a gitlab.com remote leaves the forge default",
			forgeName: "gitlab",
			remote:    "git@gitlab.com:group/project.git",
			want:      forgegitlab.DefaultBaseURL,
		},
		{
			name:      "a self hosted remote without a base URL is refused instead of reaching gitlab.com",
			forgeName: "gitlab",
			remote:    "git@git.example.com:group/project.git",
			wantErr:   []string{"CI_SERVER_URL", "git.example.com", "gitlab.com", "base-url"},
		},
		{
			name:      "a remote host that differs from CI_SERVER_URL is refused",
			forgeName: "gitlab",
			remote:    "https://gitlab-ci-token:" + secret + "@git.example.com/group/project.git",
			ciServer:  "https://gitlab.com",
			wantErr:   []string{"CI_SERVER_URL", "git.example.com", "gitlab.com"},
		},
		{
			name:      "a CI_SERVER_URL without a host is refused",
			forgeName: "gitlab",
			remote:    "git@git.example.com:group/project.git",
			ciServer:  "not a url",
			wantErr:   []string{"CI_SERVER_URL", "no host"},
		},
		{
			name:       "a github forge has no base URL of its own",
			forgeName:  "github",
			remote:     "git@github.com:group/project.git",
			configured: "",
			ciServer:   "https://git.example.com",
			want:       "",
		},
		{
			name:      "github.com over HTTPS is accepted in any letter case",
			forgeName: "github",
			remote:    "https://GitHub.com/group/project.git",
		},
		{
			name:      "GitHub's host for SSH over port 443 is accepted",
			forgeName: "github",
			remote:    "ssh://git@ssh.github.com:443/group/project.git",
		},
		{
			name:      "github.com with a credential is accepted",
			forgeName: "github",
			remote:    "https://x-access-token:" + secret + "@github.com/group/project.git",
		},
		{
			name:      "an Enterprise host over SSH is refused",
			forgeName: "github",
			remote:    "git@ghe.example.com:group/project.git",
			wantErr:   []string{"ghe.example.com", "github.com", "not supported"},
		},
		{
			name:      "an Enterprise host over HTTPS is refused",
			forgeName: "github",
			remote:    "https://x-access-token:" + secret + "@ghe.example.com/group/project.git",
			wantErr:   []string{"ghe.example.com", "github.com"},
		},
		{
			name:      "an SSH host alias is refused",
			forgeName: "github",
			remote:    "git@github-work:group/project.git",
			wantErr:   []string{"github-work", "alias"},
		},
		{
			name:      "a host that only starts with github.com is refused",
			forgeName: "github",
			remote:    "https://github.com.evil.example/group/project.git",
			wantErr:   []string{"github.com.evil.example"},
		},
		{
			name:      "github.com as the user of another host is refused",
			forgeName: "github",
			remote:    "https://github.com@evil.example/group/project.git",
			wantErr:   []string{"evil.example"},
		},
		{
			name:      "a mail address as user name of an Enterprise host is not quoted",
			forgeName: "github",
			remote:    "https://me@mail.com:" + secret + "@ghe.example.com/group/project.git",
			wantErr:   []string{`"ghe.example.com"`},
		},
		{
			name:      "a credential with an invalid character is not quoted",
			forgeName: "github",
			remote:    "https://me@mail.com:" + secret + "^x@ghe.example.com/group/project.git",
			wantErr:   []string{`"ghe.example.com"`},
		},
		{
			name:      "an origin that cannot be read is refused",
			forgeName: "github",
			remote:    "ftp://x-access-token:" + secret + "@github.com/group/project.git",
			wantErr:   []string{"origin remote"},
		},
		{
			name:      "a missing origin is refused",
			forgeName: "github",
			wantErr:   []string{"origin remote"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			runGit(t, dir, "init", "-q", "-b", "main")
			if tc.remote != "" {
				runGit(t, dir, "remote", "add", "origin", tc.remote)
			}
			getenv := func(key string) string {
				if key == "CI_SERVER_URL" {
					return tc.ciServer
				}
				return ""
			}

			got, err := resolveBaseURL(t.Context(), dir, tc.forgeName, tc.configured, getenv)
			if len(tc.wantErr) > 0 {
				if err == nil {
					t.Fatalf("resolveBaseURL() = %q, nil, want an error", got)
				}
				for _, want := range tc.wantErr {
					if !strings.Contains(err.Error(), want) {
						t.Fatalf("resolveBaseURL() error = %q, want it to contain %q", err, want)
					}
				}
				if strings.Contains(err.Error(), secret) || strings.Contains(err.Error(), "://") {
					t.Fatalf("resolveBaseURL() error = %q, want no URL and no credential", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("resolveBaseURL() error = %v", err)
			}
			if got != tc.want {
				t.Fatalf("resolveBaseURL() = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestResolveBaseURLSkipsTheCheckWithoutAnOriginRemote(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	runGit(t, dir, "init", "-q", "-b", "main")

	got, err := resolveBaseURL(t.Context(), dir, "gitlab", "", func(string) string { return "https://git.example.com" })
	if err != nil {
		t.Fatalf("resolveBaseURL() error = %v", err)
	}
	if got != "https://git.example.com" {
		t.Fatalf("resolveBaseURL() = %q, want the CI_SERVER_URL value", got)
	}
}

func TestOriginRemoteHostNeverQuotesAnUnparsableRemote(t *testing.T) {
	t.Parallel()
	const secret = "placeholder-placeholder"
	dir := t.TempDir()
	runGit(t, dir, "init", "-q", "-b", "main")
	runGit(t, dir, "remote", "add", "origin", "ftp://gitlab-ci-token:"+secret+"@git.example.com/group/project.git")

	_, err := originRemoteHost(t.Context(), dir)
	if err == nil {
		t.Fatal("originRemoteHost() error = nil, want an error")
	}
	for _, leak := range []string{secret, "git.example.com", "ftp://"} {
		if strings.Contains(err.Error(), leak) {
			t.Fatalf("originRemoteHost() error = %q, want it not to quote the remote (%q)", err, leak)
		}
	}
}

func TestBuildForge(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name      string
		forgeName string
	}{
		{name: "builds a github forge", forgeName: "github"},
		{name: "builds a gitlab forge", forgeName: "gitlab"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f, err := buildForge(tc.forgeName, "", "a-token")
			if err != nil {
				t.Fatalf("buildForge() error = %v", err)
			}
			switch tc.forgeName {
			case "github":
				if _, ok := f.(*forgegithub.Forge); !ok {
					t.Fatalf("buildForge(%q) = %T, want *github.Forge", tc.forgeName, f)
				}
			case "gitlab":
				if _, ok := f.(*forgegitlab.Forge); !ok {
					t.Fatalf("buildForge(%q) = %T, want *gitlab.Forge", tc.forgeName, f)
				}
			}
		})
	}
}

func TestBuildForgeRejectsAnUnknownName(t *testing.T) {
	t.Parallel()
	if _, err := buildForge("bitbucket", "", "a-token"); err == nil {
		t.Fatal("buildForge() error = nil, want an error")
	}
}
