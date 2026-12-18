// Copyright 2026 Simon Ostendorf
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"encoding/base64"
	"encoding/pem"
	"net/http"
	"net/http/cgi"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

const testToken = "fixture-token-Zk3Qm9vT2pLx7WnB4dRf8YcH1aJ6sUe0"

// newTokenOnlyRemote serves a bare repository over smart HTTP, the way a
// forge does, and answers 401 to every request that does not carry the
// token as HTTP basic authentication. It returns the repository's URL, the
// bare directory and a checkout whose origin is that URL, with no
// credential helper and no persisted header anywhere git looks.
func newTokenOnlyRemote(t *testing.T) (url, bare, dir string) {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")

	root := t.TempDir()
	bare = filepath.Join(root, "repo.git")
	runGit(t, root, "init", "-q", "--bare", "-b", "main", bare)
	runGit(t, bare, "config", "http.receivepack", "true")

	execPath := strings.TrimSpace(gitOut(t, root, "--exec-path"))
	backend := filepath.Join(execPath, "git-http-backend")
	if _, err := exec.LookPath(backend); err != nil {
		t.Skipf("git http-backend is not available: %v", err)
	}
	want := "Basic " + base64.StdEncoding.EncodeToString([]byte("x-access-token:"+testToken))
	cgiHandler := &cgi.Handler{Path: backend, Env: []string{"GIT_PROJECT_ROOT=" + root, "GIT_HTTP_EXPORT_ALL=1"}}
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.EqualFold(r.Header.Get("Authorization"), want) {
			w.Header().Set("WWW-Authenticate", `Basic realm="forge"`)
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		cgiHandler.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	url = srv.URL + "/repo.git"
	// git trusts the test server's certificate through this test's
	// environment only, nothing in the program can reach it.
	pemFile := filepath.Join(t.TempDir(), "server.pem")
	pemData := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw})
	if err := os.WriteFile(pemFile, pemData, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_SSL_CAINFO", pemFile)

	dir = t.TempDir()
	runGit(t, dir, "init", "-q", "-b", "main")
	runGit(t, dir, "config", "user.name", "release-me tests")
	runGit(t, dir, "config", "user.email", "release-me-tests@example.com")
	runGit(t, dir, "config", "commit.gpgsign", "false")
	runGit(t, dir, "remote", "add", "origin", url)
	return url, bare, dir
}

func tokenCtx(t *testing.T, url string, token string) gitAuth {
	t.Helper()
	host := strings.TrimPrefix(url, "https://")
	host, _, _ = strings.Cut(host, "/")
	return gitAuth{host: host, user: "x-access-token", token: token}
}

func TestRemoteOperationsAuthenticateWithTheTokenAlone(t *testing.T) {
	url, bare, dir := newTokenOnlyRemote(t)
	commitWithIdentity(t, dir, "chore: release 1.2.0")
	sha := gitOut(t, dir, "rev-parse", "HEAD")
	configBefore, err := os.ReadFile(filepath.Join(dir, ".git", "config"))
	if err != nil {
		t.Fatal(err)
	}
	// The release commit exists on the remote already, as the API makes it.
	runGit(t, dir, "-c", "http.extraHeader=Authorization: basic "+base64.StdEncoding.EncodeToString([]byte("x-access-token:"+testToken)),
		"push", "-q", url, sha+":refs/heads/seed")

	ctx := withGitAuth(t.Context(), tokenCtx(t, url, testToken))

	if err := publishReleaseCommit(ctx, dir, "release-me/main", sha, ""); err != nil {
		t.Fatalf("publish without a persisted credential: %v", err)
	}
	if got := bareBranchSHA2(t, bare, "release-me/main"); got != sha {
		t.Fatalf("release branch = %s, want %s", got, sha)
	}

	heads, err := remoteBranches(ctx, dir, "release-me/*")
	if err != nil || heads["release-me/main"] != sha {
		t.Fatalf("remoteBranches = %v, %v, want release-me/main at %s", heads, err, sha)
	}

	if err := deleteRemoteBranch(ctx, dir, "release-me/main", sha); err != nil {
		t.Fatalf("delete without a persisted credential: %v", err)
	}
	if heads, err := remoteBranches(ctx, dir, "release-me/*"); err != nil || len(heads) != 0 {
		t.Fatalf("branch still on the remote after the delete: %v, %v", heads, err)
	}

	configAfter, err := os.ReadFile(filepath.Join(dir, ".git", "config"))
	if err != nil {
		t.Fatal(err)
	}
	if string(configBefore) != string(configAfter) {
		t.Fatalf("the repository configuration changed:\n%s\n--- after ---\n%s", configBefore, configAfter)
	}
}

func TestRemoteOperationsFailWithoutAnyCredential(t *testing.T) {
	url, _, dir := newTokenOnlyRemote(t)
	commitWithIdentity(t, dir, "chore: release 1.2.0")
	_ = url
	if _, err := remoteBranches(t.Context(), dir, "release-me/*"); err == nil {
		t.Fatal("ls-remote succeeded without any credential")
	}
}

func TestPersistedCheckoutCredentialDoesNotBreakTheToken(t *testing.T) {
	url, bare, dir := newTokenOnlyRemote(t)
	commitWithIdentity(t, dir, "chore: release 1.2.0")
	sha := gitOut(t, dir, "rev-parse", "HEAD")
	good := "Authorization: basic " + base64.StdEncoding.EncodeToString([]byte("x-access-token:"+testToken))
	runGit(t, dir, "-c", "http.extraHeader="+good, "push", "-q", url, sha+":refs/heads/seed")

	// What actions/checkout writes with persist-credentials: true, here
	// with a different token than the one release-me gets.
	stale := "Authorization: basic " + base64.StdEncoding.EncodeToString([]byte("x-access-token:fixture-stale"))
	runGit(t, dir, "config", "http."+strings.TrimSuffix(url, "/repo.git")+"/.extraheader", stale)

	ctx := withGitAuth(t.Context(), tokenCtx(t, url, testToken))
	if err := publishReleaseCommit(ctx, dir, "release-me/main", sha, ""); err != nil {
		t.Fatalf("publish with a stale persisted header: %v", err)
	}
	if got := bareBranchSHA2(t, bare, "release-me/main"); got != sha {
		t.Fatalf("release branch = %s, want %s", got, sha)
	}
}

func TestPersistedHeaderInAnIncludeFileDoesNotBreakTheToken(t *testing.T) {
	url, bare, dir := newTokenOnlyRemote(t)
	commitWithIdentity(t, dir, "chore: release 1.2.0")
	sha := gitOut(t, dir, "rev-parse", "HEAD")
	good := "Authorization: basic " + base64.StdEncoding.EncodeToString([]byte("x-access-token:"+testToken))
	runGit(t, dir, "-c", "http.extraHeader="+good, "push", "-q", url, sha+":refs/heads/seed")

	// The form newer actions/checkout versions write: the header lives in
	// a separate file the repository's configuration includes by gitdir.
	stale := "Authorization: basic " + base64.StdEncoding.EncodeToString([]byte("x-access-token:fixture-stale"))
	include := filepath.Join(t.TempDir(), "credentials.config")
	if err := os.WriteFile(include, []byte("[http \""+strings.TrimSuffix(url, "/repo.git")+"/\"]\n\textraheader = "+stale+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	realDir, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatal(err)
	}
	runGit(t, dir, "config", "includeIf.gitdir:"+filepath.Join(realDir, ".git")+".path", include)
	// Without the token the stale header is what git sends, and it is refused.
	if _, err := remoteBranches(t.Context(), dir, "release-me/*"); err == nil {
		t.Fatal("the persisted stale header was not in effect, the test proves nothing")
	}

	ctx := withGitAuth(t.Context(), tokenCtx(t, url, testToken))
	if err := publishReleaseCommit(ctx, dir, "release-me/main", sha, ""); err != nil {
		t.Fatalf("publish with a stale header in an include file: %v", err)
	}
	if got := bareBranchSHA2(t, bare, "release-me/main"); got != sha {
		t.Fatalf("release branch = %s, want %s", got, sha)
	}
}

func TestPlainHTTPRemoteGetsNoToken(t *testing.T) {
	ctx := withGitAuth(t.Context(), gitAuth{host: "github.com", user: "x-access-token", token: testToken})
	if env := remoteGitEnv(ctx, "http://github.com/owner/repo.git"); env != nil {
		t.Fatal("the token would be sent in clear text to an http:// remote")
	}
}

func TestHostsMatchOnlyAfterDefaultPortNormalization(t *testing.T) {
	for _, tc := range []struct {
		name, authHost, remote string
		want                   bool
	}{
		{"same host", "github.com", "https://github.com/o/r.git", true},
		{"explicit default port on the remote", "github.com", "https://github.com:443/o/r.git", true},
		{"explicit default port on the base URL host", "gitlab.example.com:443", "https://gitlab.example.com/o/r.git", true},
		{"letter case", "GitHub.com", "https://github.COM/o/r.git", true},
		{"other port", "github.com", "https://github.com:8443/o/r.git", false},
		{"other port on the base URL host", "gitlab.example.com:8443", "https://gitlab.example.com/o/r.git", false},
		{"suffix host", "github.com", "https://notgithub.com/o/r.git", false},
		{"user info", "github.com", "https://github.com@evil.example/o/r.git", false},
		{"no host at all", ":443", "https:0", false},
		{"a Unicode letter that lower cases to an ASCII one", "kitlab.com", "https://Kitlab.com/o/r.git", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := withGitAuth(t.Context(), gitAuth{host: tc.authHost, user: "oauth2", token: testToken})
			if got := remoteGitEnv(ctx, tc.remote) != nil; got != tc.want {
				t.Fatalf("token sent = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestRemoteAuthHostFollowsTheForge(t *testing.T) {
	for _, tc := range []struct {
		forge, baseURL, wantHost, wantUser string
	}{
		{"github", "", "github.com", "x-access-token"},
		{"gitlab", "", "gitlab.com", "oauth2"},
		{"gitlab", "https://gitlab.example.com:8443", "gitlab.example.com:8443", "oauth2"},
	} {
		a := remoteAuth(tc.forge, tc.baseURL, testToken)
		if a.host != tc.wantHost || a.user != tc.wantUser {
			t.Errorf("remoteAuth(%q, %q) = %q, %q, want %q, %q", tc.forge, tc.baseURL, a.host, a.user, tc.wantHost, tc.wantUser)
		}
	}
}

func TestCheckGitVersionRefusesAnOlderGit(t *testing.T) {
	for output, wantErr := range map[string]bool{
		"git version 2.30.9":                 true,
		"git version 1.9.1":                  true,
		"git version 2.31.0":                 false,
		"git version 2.56.1":                 false,
		"git version 2.39.5 (Apple Git-154)": false,
		"git version 3.0.0":                  false,
		"something unexpected":               false,
	} {
		if err := checkGitVersion(output); (err != nil) != wantErr {
			t.Errorf("checkGitVersion(%q) = %v, want error %v", output, err, wantErr)
		}
	}
}

func TestTokenDoesNotLeakIntoErrors(t *testing.T) {
	url, _, dir := newTokenOnlyRemote(t)
	commitWithIdentity(t, dir, "chore: release 1.2.0")
	sha := gitOut(t, dir, "rev-parse", "HEAD")

	// A wrong token is rejected by the forge: every error git gives back
	// must still be free of the token, its encoded form and the URL.
	secret := "fixture-secret-NeverShownAnywhere0123456789abcd"
	ctx := withGitAuth(t.Context(), tokenCtx(t, url, secret))
	t.Setenv("GIT_TRACE_CURL", "0")

	encoded := base64.StdEncoding.EncodeToString([]byte("x-access-token:" + secret))
	var errs []error
	_, err := remoteBranches(ctx, dir, "release-me/*")
	errs = append(errs, err)
	errs = append(errs, publishReleaseCommit(ctx, dir, "release-me/main", sha, ""))
	errs = append(errs, deleteRemoteBranch(ctx, dir, "release-me/main", sha))
	for i, err := range errs {
		if err == nil {
			t.Fatalf("operation %d succeeded with a rejected token", i)
		}
		for _, leak := range []string{secret, encoded, url} {
			if strings.Contains(err.Error(), leak) {
				t.Errorf("operation %d error leaks %q: %v", i, leak, err)
			}
		}
	}
	if got := scrubRemote(ctx, "Authorization: basic "+encoded+" and "+secret+" at "+url, url); strings.Contains(got, secret) || strings.Contains(got, encoded) || strings.Contains(got, url) {
		t.Errorf("scrubRemote left a secret in %q", got)
	}
}

func TestRemoteGitEnvKeepsTheTokenOutOfArgumentsAndOtherHosts(t *testing.T) {
	ctx := withGitAuth(t.Context(), gitAuth{host: "github.com", user: "x-access-token", token: testToken})
	t.Setenv("GIT_CONFIG_COUNT", "1")
	t.Setenv("GIT_CONFIG_KEY_0", "core.abbrev")
	t.Setenv("GIT_CONFIG_VALUE_0", "12")

	for _, other := range []string{
		"git@github.com:owner/repo.git",
		"https://example.com/owner/repo.git",
		"https://github.com.evil.example/owner/repo.git",
		"/srv/git/repo.git",
	} {
		if env := remoteGitEnv(ctx, other); env != nil {
			t.Errorf("remoteGitEnv(%q) carries credentials", other)
		}
	}
	if env := remoteGitEnv(t.Context(), "https://github.com/owner/repo.git"); env != nil {
		t.Error("remoteGitEnv without a token carries credentials")
	}

	env := remoteGitEnv(ctx, "https://github.com/owner/repo.git")
	joined := "\n" + strings.Join(env, "\n") + "\n"
	for _, want := range []string{
		"\nGIT_CONFIG_COUNT=3\n",
		"\nGIT_CONFIG_KEY_0=core.abbrev\n",
		"\nGIT_CONFIG_KEY_1=http.https://github.com/.extraHeader\n",
		"\nGIT_CONFIG_VALUE_1=\n",
		"\nGIT_CONFIG_KEY_2=http.https://github.com/.extraHeader\n",
	} {
		if !strings.Contains(joined, want) {
			t.Errorf("environment lacks %q", strings.TrimSpace(want))
		}
	}
}

func bareBranchSHA2(t *testing.T, bare, branch string) string {
	t.Helper()
	return strings.TrimSpace(gitOut(t, bare, "rev-parse", "refs/heads/"+branch))
}
