// Copyright 2026 Simon Ostendorf
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"bytes"
	"context"
	"encoding/base64"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
)

// gitAuth is the forge token as git needs it for the remote operations:
// fetch, ls-remote and push to the release branch. host is the only host
// the token is ever sent to, and user the name the forge expects next to a
// token in HTTP basic authentication.
type gitAuth struct {
	host  string
	user  string
	token string
}

type gitAuthKey struct{}

// withGitAuth returns ctx carrying the token for the remote git operations
// of this run. An empty token, or an empty host, carries nothing: git then
// falls back to whatever credential the checkout and the machine provide.
func withGitAuth(ctx context.Context, a gitAuth) context.Context {
	if a.token == "" || a.host == "" {
		return ctx
	}
	return context.WithValue(ctx, gitAuthKey{}, a)
}

func gitAuthFrom(ctx context.Context) (gitAuth, bool) {
	a, ok := ctx.Value(gitAuthKey{}).(gitAuth)
	return a, ok
}

// normalizeHost lowercases host and drops the default HTTPS port, so
// "GitHub.com:443" and "github.com" are the same host. Any other
// difference, another port included, stays one.
func normalizeHost(host string) string {
	return strings.TrimSuffix(strings.ToLower(host), ":443")
}

// isASCII reports whether s holds only ASCII bytes.
func isASCII(s string) bool {
	for i := range len(s) {
		if s[i] >= 0x80 {
			return false
		}
	}
	return true
}

// minGitVersion is the first git with GIT_CONFIG_COUNT, which carries the
// token without an argument or a file.
const minGitVersion = "2.31"

var gitVersionCheck = sync.OnceValue(func() error {
	out, err := exec.Command("git", "--version").Output()
	if err != nil {
		return fmt.Errorf("read the git version: %w", err)
	}
	return checkGitVersion(string(out))
})

// checkGitVersion fails when the "git --version" output names a version
// older than minGitVersion. An output it cannot read passes: the token
// is then tried, and git itself reports a failure.
func checkGitVersion(output string) error {
	fields := strings.Fields(output)
	if len(fields) < 3 {
		return nil
	}
	parts := strings.SplitN(fields[2], ".", 3)
	if len(parts) < 2 {
		return nil
	}
	major, err1 := strconv.Atoi(parts[0])
	minor, err2 := strconv.Atoi(parts[1])
	if err1 != nil || err2 != nil {
		return nil
	}
	if major < 2 || (major == 2 && minor < 31) {
		return fmt.Errorf("git %s is too old: release-me needs git %s or newer to pass the token to git", fields[2], minGitVersion)
	}
	return nil
}

// remoteGitEnv returns the environment for a git command that talks to
// pushURL. For an HTTPS URL on the forge's own host it carries the token
// as a one shot "http.<origin>/.extraHeader" configuration given through
// GIT_CONFIG_COUNT, so the token appears in no process argument, in no
// file and in no repository configuration, and nothing is left behind
// after the command exits. The first entry resets the headers of that URL,
// so a credential a checkout persisted with persist-credentials: true is
// replaced by the token instead of being sent a second time, which GitHub
// refuses. For any other URL, a local path, SSH, plain HTTP, which would
// send the token in clear text, or another host, and without a token, it
// returns nil: the process environment, unchanged.
func remoteGitEnv(ctx context.Context, pushURL string) []string {
	a, ok := gitAuthFrom(ctx)
	if !ok {
		return nil
	}
	u, err := url.Parse(pushURL)
	if err != nil || u.Scheme != "https" {
		return nil
	}
	// An empty host, such as the one of "https:0" or of a forge host that is
	// only a port, matches nothing: the token goes to a named host only.
	//
	// A host with a byte outside ASCII gets no token either. Lower casing
	// folds some such characters into ASCII ones, for example the Kelvin sign
	// into "k", so two different hosts would compare equal. A host written
	// in Unicode must be given in its punycode form.
	host := normalizeHost(u.Host)
	if host == "" || host != normalizeHost(a.host) || !isASCII(u.Host) || !isASCII(a.host) {
		return nil
	}
	key := "http.https://" + host + "/.extraHeader"
	header := "Authorization: basic " + base64.StdEncoding.EncodeToString([]byte(a.user+":"+a.token))

	n := 0
	env := make([]string, 0, len(os.Environ())+8)
	for _, kv := range os.Environ() {
		if v, ok := strings.CutPrefix(kv, "GIT_CONFIG_COUNT="); ok {
			n, _ = strconv.Atoi(v)
			continue
		}
		env = append(env, kv)
	}
	return append(env,
		"GIT_CONFIG_COUNT="+strconv.Itoa(n+2),
		"GIT_CONFIG_KEY_"+strconv.Itoa(n)+"="+key,
		"GIT_CONFIG_VALUE_"+strconv.Itoa(n)+"=",
		"GIT_CONFIG_KEY_"+strconv.Itoa(n+1)+"="+key,
		"GIT_CONFIG_VALUE_"+strconv.Itoa(n+1)+"="+header,
		"GIT_TERMINAL_PROMPT=0",
	)
}

// scrubRemote makes s safe to log or wrap into an error: the push URL,
// which can carry a credential, reads "origin", and the token and its
// encoded form read "***".
func scrubRemote(ctx context.Context, s, pushURL string) string {
	if pushURL != "" {
		s = strings.ReplaceAll(s, pushURL, "origin")
	}
	if a, ok := gitAuthFrom(ctx); ok {
		s = strings.ReplaceAll(s, a.token, "***")
		s = strings.ReplaceAll(s, base64.StdEncoding.EncodeToString([]byte(a.user+":"+a.token)), "***")
	}
	return s
}

// runRemoteGit runs git in dir for an operation that talks to pushURL,
// authenticated as remoteGitEnv says, and returns the trimmed stdout and
// stderr. The error is the bare process error: a caller words its own
// message and passes any text through scrubRemote.
func runRemoteGit(ctx context.Context, dir, pushURL string, args ...string) (stdout, stderr string, err error) {
	//nolint:gosec // the binary is the fixed literal "git", args are built by this package's own callers, not passed through a shell
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = dir
	cmd.Env = remoteGitEnv(ctx, pushURL)
	if cmd.Env != nil {
		if err := gitVersionCheck(); err != nil {
			return "", "", err
		}
	}
	var out, errOut bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &errOut
	err = cmd.Run()
	return out.String(), strings.TrimSpace(errOut.String()), err
}
