// Copyright 2026 Simon Ostendorf
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"net/url"
	"strings"
	"testing"
)

// The seeds are the remotes of the table tests of this package.

// authorityHost reads the host out of an https URL the way a client that
// splits at the first "/", "?", "#" or backslash does, and drops the user
// info before the last "@". It is the second opinion the property needs, not
// the net/url parser the code uses.
func authorityHost(remote string) (string, bool) {
	if len(remote) < len("https://") || !strings.EqualFold(remote[:len("https://")], "https://") {
		return "", false
	}
	rest := remote[len("https://"):]
	if i := strings.IndexAny(rest, "/?#\\"); i >= 0 {
		rest = rest[:i]
	}
	if i := strings.LastIndex(rest, "@"); i >= 0 {
		rest = rest[i+1:]
	}
	return rest, true
}

func FuzzRemoteGitEnvSendsTheTokenToTheForgeHostOnly(f *testing.F) {
	for _, seed := range []struct{ authHost, remote string }{
		{"github.com", "https://github.com/o/r.git"},
		{"github.com", "https://github.com:443/o/r.git"},
		{"gitlab.example.com:443", "https://gitlab.example.com/o/r.git"},
		{"GitHub.com", "https://github.COM/o/r.git"},
		{"github.com", "https://github.com:8443/o/r.git"},
		{"github.com", "https://notgithub.com/o/r.git"},
		{"github.com", "https://github.com@evil.example/o/r.git"},
		{"github.com", "http://github.com/owner/repo.git"},
		{"github.com", "https://github.com#@evil.example/o/r.git"},
		{"github.com", "https://github.com?@evil.example/o/r.git"},
		{"github.com", "https://github.com\\@evil.example/o/r.git"},
		{"github.com", "https://evil.example\\@github.com/o/r.git"},
		{"github.com", "git@github.com:o/r.git"},
		{"kitlab.com", "https://Kitlab.com/o/r.git"},
		{":443", "https:0"},
	} {
		f.Add(seed.authHost, seed.remote)
	}
	f.Fuzz(func(t *testing.T, authHost, remote string) {
		ctx := withGitAuth(t.Context(), gitAuth{host: authHost, user: "oauth2", token: testToken})
		env := remoteGitEnv(ctx, remote)
		if env == nil {
			return
		}
		host, ok := authorityHost(remote)
		if !ok || host == "" || !isASCII(host) || !isASCII(authHost) || normalizeHost(host) != normalizeHost(authHost) {
			t.Fatalf("remoteGitEnv sends the token for %q to the host %q, the forge host is %q", remote, host, authHost)
		}
		u, err := url.Parse(remote)
		if err != nil || u.Scheme != "https" {
			t.Fatalf("remoteGitEnv sends the token for %q, which is no https URL", remote)
		}
	})
}

func FuzzHostnameReaders(f *testing.F) {
	for _, seed := range []string{
		"https://gitlab.com", "https://gitlab.example.com:8443", "gitlab.example.com:8443",
		"git@gitlab.com", "", "https://", "//host", "[::1]:22",
	} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, value string) {
		if host, ok := urlHostname(value); ok && host == "" {
			t.Fatalf("urlHostname(%q) reports a host and returns none", value)
		}
		_ = hostname(value)
	})
}
