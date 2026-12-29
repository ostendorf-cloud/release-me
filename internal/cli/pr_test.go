// Copyright 2026 Simon Ostendorf
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/ostendorf-cloud/release-me/internal/changelog"
	"github.com/ostendorf-cloud/release-me/internal/config"
	"github.com/ostendorf-cloud/release-me/internal/forge"
	"github.com/ostendorf-cloud/release-me/internal/forge/forgetest"
	forgegitlab "github.com/ostendorf-cloud/release-me/internal/forge/gitlab"
	"github.com/ostendorf-cloud/release-me/internal/releasepr"
)

// mainBranch is the release branch of the implicit "main" component a
// repository without "components" carries, config.Default().Resolve()'s
// single entry.
const mainBranch = "release-me/main"

// scheduled records the tests parallelOnce or serial already decided.
var scheduled sync.Map

// parallelOnce marks t to run in parallel with the other tests, once however
// often a test calls it, and not at all after serial. The repositories a
// test builds are the expensive step of this package: each costs a dozen
// git processes, and run one test after the other under the race detector
// they added up to the timeout. A test on such a repository passes its
// directory on and reads neither the working directory nor the
// environment, so nothing keeps it from running beside the others.
func parallelOnce(t *testing.T) {
	t.Helper()
	if _, decided := scheduled.LoadOrStore(t, struct{}{}); !decided {
		t.Parallel()
	}
}

// serial keeps t out of parallel, for a test that sets an environment
// variable or the working directory: the testing package panics on
// t.Setenv and t.Chdir in a parallel test, and a variable would reach the
// tests running beside it. Call it before the first fixture helper.
func serial(t *testing.T) {
	t.Helper()
	scheduled.Store(t, struct{}{})
}

// newPRRepo creates a git repository with a local identity and an "origin"
// remote whose push URL, through git's pushInsteadOf configuration, is
// rewritten to a local bare repository standing in for the forge's own,
// so the "git fetch" pr compares the release branch through reads it
// without touching the network. The fetch URL that history.Remote parses
// stays the configured GitHub one. The bare repository borrows the
// repository's objects through objects/info/alternates, the way the
// forge already holds every commit pushed to the default branch, so a
// fake forge from newPRFake can build the release commit on top of HEAD.
// It returns the repository directory and the bare repository directory.
func newPRRepo(t *testing.T) (dir, origin string) {
	t.Helper()
	dir, origin = newPRRepoWithoutIdentity(t)
	runGit(t, dir, "config", "user.name", "release-me tests")
	runGit(t, dir, "config", "user.email", "release-me-tests@example.com")
	runGit(t, dir, "config", "commit.gpgsign", "false")
	return dir, origin
}

// newPRFake is newFake writing every release branch commit into origin,
// the bare repository newPRRepo returns, so a test reads the branch back
// from there and a rerun compares against it.
func newPRFake(origin string) *forgetest.Fake {
	f := newFake()
	f.GitDir = origin
	return f
}

// cloneReleaseBranch clones mainBranch of origin into a new temporary
// directory with the same test identity newPRRepo sets. A plain clone
// inherits none of it, and a runner has no identity git can derive, so a
// commit there fails.
func cloneReleaseBranch(t *testing.T, origin string) string {
	t.Helper()
	clone := t.TempDir()
	runGit(t, clone, "clone", "-q", "--branch", mainBranch, origin, ".")
	runGit(t, clone, "config", "user.name", "release-me tests")
	runGit(t, clone, "config", "user.email", "release-me-tests@example.com")
	runGit(t, clone, "config", "commit.gpgsign", "false")
	return clone
}

// newPRRepoWithoutIdentity is newPRRepo without a configured git identity
// anywhere in the repository: pr must never need one, since the forge, not
// a local commit, writes the release branch.
func newPRRepoWithoutIdentity(t *testing.T) (dir, origin string) {
	t.Helper()
	parallelOnce(t)
	origin = t.TempDir()
	runGit(t, origin, "init", "-q", "--bare", "-b", "main")

	dir = t.TempDir()
	runGit(t, dir, "init", "-q", "-b", "main")
	runGit(t, dir, "remote", "add", "origin", "git@github.com:owner/repo.git")
	runGit(t, dir, "config", "url."+origin+".pushInsteadOf", "git@github.com:owner/repo.git")
	alternates := filepath.Join(origin, "objects", "info", "alternates")
	if err := os.WriteFile(alternates, []byte(filepath.Join(dir, ".git", "objects")+"\n"), 0o644); err != nil {
		t.Fatalf("write %s: %v", alternates, err)
	}
	if err := os.Symlink(filepath.Join(dir, ".git", "refs", "heads", "main"), filepath.Join(origin, "refs", "heads", "main")); err != nil {
		t.Fatalf("link main of %s: %v", origin, err)
	}
	return dir, origin
}

// createTrunk creates the branch "trunk" in origin, the repository standing
// in for the forge, at the HEAD of dir.
func createTrunk(t *testing.T, dir, origin string) {
	t.Helper()
	runGit(t, dir, "--git-dir", origin, "update-ref", "refs/heads/trunk", gitOut(t, dir, "rev-parse", "HEAD"))
}

// commitWithIdentity creates an empty commit with subject in dir, with an
// explicit author and committer passed through the subprocess environment
// rather than configuration, so a repository a test deliberately leaves
// without an identity of its own can still grow a commit history.
func commitWithIdentity(t *testing.T, dir, subject string) {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "git", "commit", "-q", "--allow-empty", "-m", subject)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(),
		"GIT_AUTHOR_NAME=release-me tests", "GIT_AUTHOR_EMAIL=release-me-tests@example.com",
		"GIT_COMMITTER_NAME=release-me tests", "GIT_COMMITTER_EMAIL=release-me-tests@example.com",
	)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git commit %q: %v\n%s", subject, err, out)
	}
}

// showBareBranchFile reads path at mainBranch from a bare
// repository, failing the test when the git invocation fails.
func showBareBranchFile(t *testing.T, bareDir, path string) string {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "git", "--git-dir", bareDir, "show", mainBranch+":"+path)
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("git show %s:%s: %v", mainBranch, path, err)
	}
	return string(out)
}

// bareRefExists reports whether ref exists in a bare repository.
func bareRefExists(t *testing.T, bareDir, ref string) bool {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "git", "--git-dir", bareDir, "rev-parse", "--verify", ref)
	return cmd.Run() == nil
}

// bareBranchSHA resolves mainBranch to its commit SHA in a bare
// repository, the head SHA a real forge would report for an open pull
// request.
func bareBranchSHA(t *testing.T, bareDir string) string {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "git", "--git-dir", bareDir, "rev-parse", mainBranch)
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("git rev-parse %s: %v", mainBranch, err)
	}
	return strings.TrimSpace(string(out))
}

// bareBranchAuthor returns "name <email>" of mainBranch's tip commit in a
// bare repository, failing the test when the git invocation fails.
func bareBranchAuthor(t *testing.T, bareDir string) string {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "git", "--git-dir", bareDir, "log", "-1", "--format=%an <%ae>", mainBranch)
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("git log -1 %s: %v", mainBranch, err)
	}
	return strings.TrimSpace(string(out))
}

func discardLogger() *slog.Logger {
	return slog.New(slog.DiscardHandler)
}

// newFake returns a Fake forge configured with the two labels pr and check
// expect to find on the repository, and the test repository's default
// branch, so tests only need to override what they actually exercise.
func newFake() *forgetest.Fake {
	return &forgetest.Fake{
		RepoLabels:        []string{"release: pending", "release: tagged", "release: alpha", "release: beta", "release: rc"},
		DefaultBranchName: "main",
	}
}

func TestDoPRCreatesTheReleasePullRequest(t *testing.T) {
	dir, origin := newPRRepo(t)
	commitEntry(t, dir, "feat: add the next command")

	f := newPRFake(origin)
	var stdout bytes.Buffer

	if err := doPR(t.Context(), dir, config.Default(), "", f, discardLogger(), false, &stdout); err != nil {
		t.Fatalf("doPR() error = %v", err)
	}

	if len(f.CreatedPullRequests) != 1 {
		t.Fatalf("CreatedPullRequests = %+v, want one", f.CreatedPullRequests)
	}
	created := f.CreatedPullRequests[0]
	if created.Base != "main" || created.Head != mainBranch || created.Title != "chore(main): release v0.1.0" {
		t.Fatalf("created = %+v", created)
	}
	if want := []string{"release: pending"}; !equalStrings(created.Labels, want) {
		t.Fatalf("labels = %v, want %v", created.Labels, want)
	}
	if !strings.Contains(stdout.String(), "created chore(main): release v0.1.0") {
		t.Fatalf("stdout = %q", stdout.String())
	}

	changelog := showBareBranchFile(t, origin, "CHANGELOG.md")
	if !strings.Contains(changelog, "add the next command") {
		t.Fatalf("CHANGELOG.md on the release branch = %q", changelog)
	}
}

// TestDoPRCommitsTheReleaseBranchThroughTheForgeAsTheTokensIdentity covers
// the signed commit requirement: a ruleset requiring signed commits
// rejects a release commit made locally with a token that has no signing
// key, so the commit goes through the forge, which signs what it creates
// only when no author or committer is passed, and on GitHub only for a
// GitHub App installation token. Whatever identity the
// configuration, the environment or the repository would supply, the
// commit therefore carries the forge's own, and no local commit is made,
// even on a runner with no git identity at all.
func TestDoPRCommitsTheReleaseBranchThroughTheForgeAsTheTokensIdentity(t *testing.T) {
	cases := []struct {
		name string
		env  map[string]string
		cfg  func(*config.Config)
	}{
		{
			name: "no identity anywhere",
		},
		{
			name: "an identity in the environment",
			env: map[string]string{
				"GIT_AUTHOR_NAME": "CI Runner", "GIT_AUTHOR_EMAIL": "ci@example.com",
				"GIT_COMMITTER_NAME": "CI Runner", "GIT_COMMITTER_EMAIL": "ci@example.com",
			},
		},
		{
			name: "a configured author",
			cfg: func(c *config.Config) {
				c.Author = config.Author{Name: "Release Bot", Email: "release-bot@example.com"}
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			serial(t)
			t.Setenv("HOME", t.TempDir())
			t.Setenv("GIT_CONFIG_GLOBAL", "/dev/null")
			t.Setenv("GIT_CONFIG_SYSTEM", "/dev/null")

			dir, origin := newPRRepoWithoutIdentity(t)
			commitWithIdentity(t, dir, "feat: add the next command")
			head := gitOut(t, dir, "rev-parse", "HEAD")

			for k, v := range tc.env {
				t.Setenv(k, v)
			}
			cfg := config.Default()
			if tc.cfg != nil {
				tc.cfg(&cfg)
			}

			f := newPRFake(origin)
			var stdout bytes.Buffer
			if err := doPR(t.Context(), dir, cfg, "", f, discardLogger(), false, &stdout); err != nil {
				t.Fatalf("doPR() error = %v", err)
			}

			if len(f.CommitBranchCalls) != 1 {
				t.Fatalf("CommitBranchCalls = %+v, want one", f.CommitBranchCalls)
			}
			call := f.CommitBranchCalls[0]
			if call.Owner != "owner" || call.Repo != "repo" || call.Commit.Branch != mainBranch || call.Commit.Parent != head {
				t.Fatalf("call = %+v, want owner/repo, branch %s, parent %s", call, mainBranch, head)
			}
			if got := bareBranchAuthor(t, origin); got != forgetest.FakeAuthor {
				t.Fatalf("author = %q, want the forge's own %q", got, forgetest.FakeAuthor)
			}
			if got := gitOut(t, dir, "rev-parse", "HEAD"); got != head {
				t.Fatalf("local HEAD moved to %s, want it left at %s", got, head)
			}
		})
	}
}

// TestDoPRCommitsExactlyTheReleaseContent pins what the forge commit
// carries: the changelog with the new section prepended and every bumped
// file, in full, an executable file keeping its mode, the commit message
// the pull request title.
func TestDoPRCommitsExactlyTheReleaseContent(t *testing.T) {
	dir, origin := newPRRepo(t)
	writeAndCommit(t, dir, "CHANGELOG.md", "# Changelog\n\n## v0.0.9 (2026-01-02)\n\n### Bug Fixes\n\n- an old fix\n", "chore: seed the changelog")
	writeAndCommit(t, dir, "install.sh", "#!/bin/sh\nVERSION=0.0.9 # release-me: version\n", "chore: add the installer")
	runGit(t, dir, "update-index", "--chmod=+x", "install.sh")
	runGit(t, dir, "commit", "-q", "-m", "chore: make the installer executable")
	runGit(t, dir, "tag", "v0.0.9")
	commitEntry(t, dir, "feat: add the next command")

	cfg := config.Default()
	cfg.Files = []config.File{{Path: "install.sh", Updater: "marker"}}

	f := newPRFake(origin)
	var stdout bytes.Buffer
	if err := doPR(t.Context(), dir, cfg, "", f, discardLogger(), false, &stdout); err != nil {
		t.Fatalf("doPR() error = %v", err)
	}

	if len(f.CommitBranchCalls) != 1 {
		t.Fatalf("CommitBranchCalls = %+v, want one", f.CommitBranchCalls)
	}
	commit := f.CommitBranchCalls[0].Commit
	wantMessage := "chore(main): release v0.1.0\n\nSigned-off-by: " + forgetest.FakeIdentity.String()
	if commit.Message != wantMessage {
		t.Fatalf("message = %q, want %q", commit.Message, wantMessage)
	}
	files := map[string]forge.CommitFile{}
	for _, file := range commit.Files {
		files[file.Path] = file
	}
	if len(files) != 2 {
		t.Fatalf("files = %+v, want CHANGELOG.md and install.sh", commit.Files)
	}
	gotChangelog := string(files["CHANGELOG.md"].Content)
	if !strings.HasPrefix(gotChangelog, "# Changelog\n\n## [v0.1.0](") ||
		!strings.Contains(gotChangelog, "- add the next command") ||
		!strings.HasSuffix(gotChangelog, "## v0.0.9 (2026-01-02)\n\n### Bug Fixes\n\n- an old fix\n") {
		t.Fatalf("CHANGELOG.md = %q", gotChangelog)
	}
	if got, want := string(files["install.sh"].Content), "#!/bin/sh\nVERSION=0.1.0 # release-me: version\n"; got != want {
		t.Fatalf("install.sh = %q, want %q", got, want)
	}
	if !files["install.sh"].Executable || files["CHANGELOG.md"].Executable {
		t.Fatalf("executable bits = install.sh %v, CHANGELOG.md %v, want true, false",
			files["install.sh"].Executable, files["CHANGELOG.md"].Executable)
	}
	if got := showBareBranchFile(t, origin, "CHANGELOG.md"); got != gotChangelog {
		t.Fatalf("CHANGELOG.md on the branch = %q, want the committed %q", got, gotChangelog)
	}
	if got := strings.Fields(gitOut(t, origin, "ls-tree", mainBranch, "--", "install.sh"))[0]; got != "100755" {
		t.Fatalf("install.sh mode on the branch = %s, want 100755", got)
	}
}

// TestDoPRWarnsWhenTheReleaseCommitIsUnsigned covers the token GitHub
// does not sign for: a commit created through its API is signed only for
// a GitHub App installation token, so a personal access token yields an
// unsigned one that a ruleset requiring signed commits blocks. pr still
// succeeds, the branch is written, but it says so, naming the branch.
func TestDoPRWarnsWhenTheReleaseCommitIsUnsigned(t *testing.T) {
	cases := []struct {
		name     string
		unsigned bool
		sigErr   error
		wantWarn []string
	}{
		{
			name: "a signed commit warns about nothing",
		},
		{
			name:     "an unsigned commit warns naming the branch and the user token",
			unsigned: true,
			wantWarn: []string{
				"level=WARN", "the release commit is unsigned", "personal access token",
				"ruleset requiring signed commits", "branch=" + mainBranch, "reason=unsigned",
			},
		},
		{
			name:     "a signature that cannot be read warns without failing",
			sigErr:   errors.New("github: read signature of commit: 502 Bad Gateway"),
			wantWarn: []string{"level=WARN", "could not check whether the release commit is signed", "branch=" + mainBranch},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir, origin := newPRRepo(t)
			commitEntry(t, dir, "feat: add the next command")

			f := newPRFake(origin)
			f.Unsigned = tc.unsigned
			f.CommitSignatureErr = tc.sigErr
			var logs, stdout bytes.Buffer
			logger := slog.New(slog.NewTextHandler(&logs, nil))
			if err := doPR(t.Context(), dir, config.Default(), "", f, logger, false, &stdout); err != nil {
				t.Fatalf("doPR() error = %v", err)
			}

			if want := []string{bareBranchSHA(t, origin)}; !equalStrings(f.CommitSignatureCalls, want) {
				t.Fatalf("CommitSignatureCalls = %v, want the release commit %v", f.CommitSignatureCalls, want)
			}
			if len(f.CreatedPullRequests) != 1 {
				t.Fatalf("CreatedPullRequests = %+v, want one: a missing signature never stops pr", f.CreatedPullRequests)
			}
			got := logs.String()
			if tc.wantWarn == nil && strings.Contains(got, "level=WARN") {
				t.Fatalf("logs = %q, want no warning for a signed commit", got)
			}
			for _, want := range tc.wantWarn {
				if !strings.Contains(got, want) {
					t.Fatalf("logs = %q, want it to contain %q", got, want)
				}
			}
		})
	}
}

// TestWarnUnsignedAdvisesPerForge covers the advice an unsigned release
// commit logs: a GitHub App token means nothing on GitLab, which signs API
// commits only where web based commit signing is on.
func TestWarnUnsignedAdvisesPerForge(t *testing.T) {
	t.Parallel()
	const sha = "0123456789abcdef0123456789abcdef01234567"
	gitlabServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	}))
	t.Cleanup(gitlabServer.Close)

	cases := []struct {
		name      string
		newForge  func() forge.Forge
		wantWarn  []string
		wantAbsnt []string
	}{
		{
			name:      "an unsigned commit on GitLab names web based commit signing only",
			newForge:  func() forge.Forge { return forgegitlab.New(gitlabServer.URL, "a-token") },
			wantWarn:  []string{"level=WARN", "web based commit signing", "branch=" + mainBranch, "reason=unsigned"},
			wantAbsnt: []string{"GitHub App", "personal access token"},
		},
		{
			name: "an unsigned commit on GitHub names the GitHub App token",
			newForge: func() forge.Forge {
				f := newPRFake("")
				f.Unsigned = true
				return f
			},
			wantWarn:  []string{"level=WARN", "GitHub App", "personal access token"},
			wantAbsnt: []string{"web based commit signing"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var logs bytes.Buffer
			logger := slog.New(slog.NewTextHandler(&logs, nil))

			warnUnsigned(t.Context(), tc.newForge(), "group", "project", mainBranch, sha, logger)

			got := logs.String()
			for _, want := range tc.wantWarn {
				if !strings.Contains(got, want) {
					t.Fatalf("logs = %q, want it to contain %q", got, want)
				}
			}
			for _, absent := range tc.wantAbsnt {
				if strings.Contains(got, absent) {
					t.Fatalf("logs = %q, want it not to contain %q", got, absent)
				}
			}
		})
	}
}

// TestDoPRLeasesAnUpdateOnThePullRequestsHeadAndNamesItOnFailure covers an
// existing release branch: the new commit is rebuilt on the default
// branch's HEAD, never on the old tip, replacing the branch only while it
// is still at the head SHA the forge reports for the pull request. When
// the forge refuses, the error names the branch and the pull request.
func TestDoPRLeasesAnUpdateOnThePullRequestsHeadAndNamesItOnFailure(t *testing.T) {
	cases := []struct {
		name       string
		headSHA    func(t *testing.T, origin string) string
		wantErrIs  error
		wantMoved  bool
		wantErrHas []string
	}{
		{
			name:      "the branch is still at the pull request's head",
			headSHA:   bareBranchSHA,
			wantMoved: true,
		},
		{
			name:       "the branch moved since the forge reported the head",
			headSHA:    func(*testing.T, string) string { return strings.Repeat("a", 40) },
			wantErrIs:  forge.ErrBranchMoved,
			wantErrHas: []string{"release branch " + mainBranch, "pull request #7"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir, origin := newPRRepo(t)
			commitEntry(t, dir, "feat: add the next command")

			f := newPRFake(origin)
			var stdout bytes.Buffer
			if err := doPR(t.Context(), dir, config.Default(), "", f, discardLogger(), false, &stdout); err != nil {
				t.Fatalf("first doPR() error = %v", err)
			}
			before := bareBranchSHA(t, origin)
			body := f.CreatedPullRequests[0].Body

			commitEntry(t, dir, "feat: add the changelog command")
			head := gitOut(t, dir, "rev-parse", "HEAD")
			expected := tc.headSHA(t, origin)
			f.ListResponses = []forgetest.ListResponse{{
				Head: mainBranch, State: "open",
				PullRequests: []forge.PullRequest{{Number: 7, Body: body, Labels: []string{"release: pending"}, HeadSHA: expected}},
			}}

			err := doPR(t.Context(), dir, config.Default(), "", f, discardLogger(), false, &stdout)
			if tc.wantErrIs != nil {
				if !errors.Is(err, tc.wantErrIs) {
					t.Fatalf("doPR() error = %v, want %v", err, tc.wantErrIs)
				}
				for _, want := range tc.wantErrHas {
					if !strings.Contains(err.Error(), want) {
						t.Fatalf("doPR() error = %q, want it to name %q", err, want)
					}
				}
			} else if err != nil {
				t.Fatalf("doPR() error = %v", err)
			}

			last := f.CommitBranchCalls[len(f.CommitBranchCalls)-1].Commit
			if last.Parent != head {
				t.Fatalf("commit parent = %s, want %s", last.Parent, head)
			}
			after := bareBranchSHA(t, origin)
			if moved := after != before; moved != tc.wantMoved {
				t.Fatalf("branch moved = %v, want %v", moved, tc.wantMoved)
			}
			if tc.wantMoved {
				if parent := gitOut(t, origin, "rev-parse", mainBranch+"^"); parent != head {
					t.Fatalf("branch tip's parent = %s, want the default branch's HEAD %s", parent, head)
				}
			}
		})
	}
}

func TestDoPRUpdatesWhenNewEntriesArriveSinceTheLastRun(t *testing.T) {
	dir, origin := newPRRepo(t)
	commitEntry(t, dir, "feat: add the next command")

	f := newPRFake(origin)
	var first bytes.Buffer
	if err := doPR(t.Context(), dir, config.Default(), "", f, discardLogger(), false, &first); err != nil {
		t.Fatalf("doPR() first run error = %v", err)
	}
	created := f.CreatedPullRequests[0]

	commitEntry(t, dir, "fix: stop a panic")
	f.ListResponses = []forgetest.ListResponse{
		{Head: mainBranch, State: "open", PullRequests: []forge.PullRequest{
			{Number: 1, Title: created.Title, Body: created.Body, HeadSHA: bareBranchSHA(t, origin)},
		}},
	}

	var second bytes.Buffer
	if err := doPR(t.Context(), dir, config.Default(), "", f, discardLogger(), false, &second); err != nil {
		t.Fatalf("doPR() second run error = %v", err)
	}

	if len(f.UpdatedPullRequests) != 1 {
		t.Fatalf("UpdatedPullRequests = %+v, want one", f.UpdatedPullRequests)
	}
	if !strings.Contains(second.String(), "updated chore(main): release v0.1.0") {
		t.Fatalf("stdout = %q", second.String())
	}
	if !strings.Contains(f.UpdatedPullRequests[0].Body, "stop a panic") {
		t.Fatalf("updated body = %q, want the new entry", f.UpdatedPullRequests[0].Body)
	}

	changelog := showBareBranchFile(t, origin, "CHANGELOG.md")
	if !strings.Contains(changelog, "stop a panic") {
		t.Fatalf("CHANGELOG.md on the release branch = %q", changelog)
	}
}

func TestDoPRKeepsTheNotesBlockAcrossAnUpdate(t *testing.T) {
	dir, origin := newPRRepo(t)
	commitEntry(t, dir, "feat: add the next command")

	f := newPRFake(origin)
	var first bytes.Buffer
	if err := doPR(t.Context(), dir, config.Default(), "", f, discardLogger(), false, &first); err != nil {
		t.Fatalf("doPR() first run error = %v", err)
	}
	created := f.CreatedPullRequests[0]

	withNotes, ok := addNotesBlock(created.Body, "Upgrade note: run the migration first.")
	if !ok {
		t.Fatalf("could not add a notes block to %q", created.Body)
	}
	f.ListResponses = []forgetest.ListResponse{
		{Head: mainBranch, State: "open", PullRequests: []forge.PullRequest{
			{Number: 1, Title: created.Title, Body: withNotes, HeadSHA: bareBranchSHA(t, origin)},
		}},
	}

	commitEntry(t, dir, "fix: stop a panic")

	var second bytes.Buffer
	if err := doPR(t.Context(), dir, config.Default(), "", f, discardLogger(), false, &second); err != nil {
		t.Fatalf("doPR() second run error = %v", err)
	}

	if len(f.UpdatedPullRequests) != 1 {
		t.Fatalf("UpdatedPullRequests = %+v, want one", f.UpdatedPullRequests)
	}
	updatedBody := f.UpdatedPullRequests[0].Body
	if !strings.Contains(updatedBody, "Upgrade note: run the migration first.") {
		t.Fatalf("updated body = %q, want the notes block kept", updatedBody)
	}
	if !strings.Contains(updatedBody, "stop a panic") {
		t.Fatalf("updated body = %q, want the new entry", updatedBody)
	}
}

func TestDoPRAppliesAVersionOverrideAndKeepsItAcrossAnUpdate(t *testing.T) {
	dir, origin := newPRRepo(t)
	commitEntry(t, dir, "feat: add the next command")

	f := newPRFake(origin)
	var first bytes.Buffer
	if err := doPR(t.Context(), dir, config.Default(), "", f, discardLogger(), false, &first); err != nil {
		t.Fatalf("doPR() first run error = %v", err)
	}
	created := f.CreatedPullRequests[0]
	if !strings.Contains(created.Title, "v0.1.0") {
		t.Fatalf("created title = %q, want v0.1.0", created.Title)
	}

	withOverride := releasepr.SetVersionOverride(created.Body, "5.0.0")
	f.ListResponses = []forgetest.ListResponse{
		{Head: mainBranch, State: "open", PullRequests: []forge.PullRequest{
			{Number: 1, Title: created.Title, Body: withOverride, HeadSHA: bareBranchSHA(t, origin)},
		}},
	}

	commitEntry(t, dir, "fix: stop a panic")

	var second bytes.Buffer
	if err := doPR(t.Context(), dir, config.Default(), "", f, discardLogger(), false, &second); err != nil {
		t.Fatalf("doPR() second run error = %v", err)
	}

	if len(f.UpdatedPullRequests) != 1 {
		t.Fatalf("UpdatedPullRequests = %+v, want one", f.UpdatedPullRequests)
	}
	updated := f.UpdatedPullRequests[0]
	if !strings.Contains(updated.Title, "v5.0.0") {
		t.Fatalf("updated title = %q, want v5.0.0", updated.Title)
	}
	if !strings.Contains(updated.Body, "```release-me-version\n5.0.0\n```") {
		t.Fatalf("updated body = %q, want the version override block kept", updated.Body)
	}

	changelog := showBareBranchFile(t, origin, "CHANGELOG.md")
	if !strings.Contains(changelog, "## v5.0.0") {
		t.Fatalf("CHANGELOG.md on the release branch = %q, want the overridden version", changelog)
	}
}

// TestDoPRIgnoresAVersionOverrideNotGreaterThanTheLastTag guards against a
// release-as override producing a backwards release: a repository already
// at v5.0.0 commenting "release-as 1.2.3" must not ship 1.2.3 over 5.0.0.
func TestDoPRIgnoresAVersionOverrideNotGreaterThanTheLastTag(t *testing.T) {
	dir, origin := newPRRepo(t)
	commitEntry(t, dir, "feat: add the original feature")
	runGit(t, dir, "tag", "v5.0.0")
	commitEntry(t, dir, "feat: add the next command")

	f := newPRFake(origin)
	var first bytes.Buffer
	if err := doPR(t.Context(), dir, config.Default(), "", f, discardLogger(), false, &first); err != nil {
		t.Fatalf("doPR() first run error = %v", err)
	}
	created := f.CreatedPullRequests[0]
	if !strings.Contains(created.Title, "v5.1.0") {
		t.Fatalf("created title = %q, want v5.1.0", created.Title)
	}

	withOverride := releasepr.SetVersionOverride(created.Body, "1.2.3")
	f.ListResponses = []forgetest.ListResponse{
		{Head: mainBranch, State: "open", PullRequests: []forge.PullRequest{
			{Number: 1, Title: created.Title, Body: withOverride, HeadSHA: bareBranchSHA(t, origin)},
		}},
	}

	commitEntry(t, dir, "fix: stop a panic")

	var second bytes.Buffer
	if err := doPR(t.Context(), dir, config.Default(), "", f, discardLogger(), false, &second); err != nil {
		t.Fatalf("doPR() second run error = %v", err)
	}

	if len(f.UpdatedPullRequests) != 1 {
		t.Fatalf("UpdatedPullRequests = %+v, want one", f.UpdatedPullRequests)
	}
	updated := f.UpdatedPullRequests[0]
	if !strings.Contains(updated.Title, "v5.1.0") {
		t.Fatalf("updated title = %q, want the computed version kept, not the backwards override", updated.Title)
	}
	if !strings.Contains(updated.Body, "```release-me-version\n1.2.3\n```") {
		t.Fatalf("updated body = %q, want the rejected override text kept verbatim for visibility", updated.Body)
	}
}

func TestDoPRIgnoresAnUnparsableVersionOverride(t *testing.T) {
	dir, origin := newPRRepo(t)
	commitEntry(t, dir, "feat: add the next command")

	f := newPRFake(origin)
	var first bytes.Buffer
	if err := doPR(t.Context(), dir, config.Default(), "", f, discardLogger(), false, &first); err != nil {
		t.Fatalf("doPR() first run error = %v", err)
	}
	created := f.CreatedPullRequests[0]

	withOverride := releasepr.SetVersionOverride(created.Body, "not-a-version")
	f.ListResponses = []forgetest.ListResponse{
		{Head: mainBranch, State: "open", PullRequests: []forge.PullRequest{
			{Number: 1, Title: created.Title, Body: withOverride, HeadSHA: bareBranchSHA(t, origin)},
		}},
	}

	commitEntry(t, dir, "fix: stop a panic")

	var second bytes.Buffer
	if err := doPR(t.Context(), dir, config.Default(), "", f, discardLogger(), false, &second); err != nil {
		t.Fatalf("doPR() second run error = %v", err)
	}

	if len(f.UpdatedPullRequests) != 1 {
		t.Fatalf("UpdatedPullRequests = %+v, want one", f.UpdatedPullRequests)
	}
	updated := f.UpdatedPullRequests[0]
	if !strings.Contains(updated.Title, "v0.1.0") {
		t.Fatalf("updated title = %q, want the computed version kept, not the unparsable override", updated.Title)
	}
	if !strings.Contains(updated.Body, "```release-me-version\nnot-a-version\n```") {
		t.Fatalf("updated body = %q, want the unparsable override text kept verbatim", updated.Body)
	}
}

// addNotesBlock inserts a release-me-notes fenced block, holding notes,
// right after the first line of body, the same shape releasepr.Body
// renders it in.
func addNotesBlock(body, notes string) (string, bool) {
	firstLine, rest, found := strings.Cut(body, "\n")
	if !found {
		return "", false
	}
	return firstLine + "\n\n```release-me-notes\n" + notes + "\n```\n" + rest, true
}

// stripGuideBlock removes the "How this release works" guide from a
// rendered body, leaving the version line directly followed by the
// changelog block: the shape a release pull request opened before this
// guide existed still carries.
func stripGuideBlock(t *testing.T, body string) string {
	t.Helper()
	firstLine, _, found := strings.Cut(body, "\n")
	if !found {
		t.Fatalf("body has no first line: %q", body)
	}
	idx := strings.Index(body, "<details>\n<summary>Changelog</summary>")
	if idx < 0 {
		t.Fatalf("body has no changelog details block: %q", body)
	}
	return firstLine + "\n\n" + body[idx:]
}

func TestDoPRChangesNothingWhenAlreadyUpToDate(t *testing.T) {
	dir, origin := newPRRepo(t)
	commitEntry(t, dir, "feat: add the next command")

	f := newPRFake(origin)
	var first bytes.Buffer
	if err := doPR(t.Context(), dir, config.Default(), "", f, discardLogger(), false, &first); err != nil {
		t.Fatalf("doPR() first run error = %v", err)
	}
	created := f.CreatedPullRequests[0]
	firstSHA := bareBranchSHA(t, origin)

	f.ListResponses = []forgetest.ListResponse{
		{Head: mainBranch, State: "open", PullRequests: []forge.PullRequest{
			{Number: 1, Title: created.Title, Body: created.Body, HeadSHA: firstSHA},
		}},
	}

	var second bytes.Buffer
	if err := doPR(t.Context(), dir, config.Default(), "", f, discardLogger(), false, &second); err != nil {
		t.Fatalf("doPR() second run error = %v", err)
	}

	if len(f.CreatedPullRequests) != 1 || len(f.UpdatedPullRequests) != 0 {
		t.Fatalf("expected no further create or update, created=%d updated=%d", len(f.CreatedPullRequests), len(f.UpdatedPullRequests))
	}
	if !strings.Contains(second.String(), "release pull request up to date") {
		t.Fatalf("stdout = %q", second.String())
	}
	if got := bareBranchSHA(t, origin); got != firstSHA {
		t.Fatalf("release branch SHA = %s, want it unchanged at %s", got, firstSHA)
	}
}

// TestDoPRComparesAChangelogWithTextAboveItsSections covers a changelog
// with text between its header and its first older section, which reads as
// part of the new section. A rerun with nothing new must push nothing, and a
// new entry must still push.
func TestDoPRComparesAChangelogWithTextAboveItsSections(t *testing.T) {
	const older = "\n## v0.1.0 (2026-10-01)\n\n- first\n"
	cases := []struct {
		name      string
		changelog string
	}{
		{name: "header and text", changelog: "# Changelog\n\nWritten by hand.\n"},
		{name: "header, text and an older section", changelog: "# Changelog\n\nWritten by hand.\n" + older},
		{name: "another title and text", changelog: "# Change Log\n\nWritten by hand.\n"},
		{
			name:      "header, text and an older section with CRLF",
			changelog: strings.ReplaceAll("# Changelog\n\nWritten by hand.\n"+older, "\n", "\r\n"),
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir, origin := newPRRepo(t)
			// Stored as written, also where git turns core.autocrlf on.
			runGit(t, dir, "config", "core.autocrlf", "false")
			writeAndCommit(t, dir, "CHANGELOG.md", tc.changelog, "chore: initial commit")
			tagRepo(t, dir)
			commitEntry(t, dir, "feat: add the widget")

			f := newPRFake(origin)
			run := func() string {
				t.Helper()
				var out bytes.Buffer
				if err := doPR(t.Context(), dir, config.Default(), "", f, discardLogger(), false, &out); err != nil {
					t.Fatalf("doPR() error = %v", err)
				}
				return out.String()
			}
			run()
			created := f.CreatedPullRequests[0]
			open := forgetest.ListResponse{Head: mainBranch, State: "open", PullRequests: []forge.PullRequest{
				{Number: 1, Title: created.Title, Body: created.Body, HeadSHA: bareBranchSHA(t, origin)},
			}}
			f.ListResponses = []forgetest.ListResponse{open}
			commits := len(f.CommitBranchCalls)

			if out := run(); !strings.Contains(out, "release pull request up to date") {
				t.Errorf("stdout = %q, want it to report up to date", out)
			}
			if got := len(f.CommitBranchCalls); got != commits {
				t.Fatalf("CommitBranchCalls = %d, want %d after a rerun with nothing new", got, commits)
			}

			commitEntry(t, dir, "feat: add the gadget")
			run()
			if got := len(f.CommitBranchCalls); got <= commits {
				t.Fatalf("CommitBranchCalls = %d, want more than %d after a new entry", got, commits)
			}
			got := showBareBranchFile(t, origin, "CHANGELOG.md")
			for _, want := range []string{"- add the gadget", "Written by hand."} {
				if !strings.Contains(got, want) {
					t.Errorf("CHANGELOG.md = %q, want it to contain %q", got, want)
				}
			}
		})
	}
}

// TestDoPRRendersTheGuideWithTheRealTagAndConfiguredLabelNames confirms the
// "How this release works" guide names the tag this pull request's merge
// would actually create, and the configured label names, never the
// defaults, when release-me.yaml overrides them.
func TestDoPRRendersTheGuideWithTheRealTagAndConfiguredLabelNames(t *testing.T) {
	dir, _ := newPRRepo(t)
	commitEntry(t, dir, "feat: add the next command")

	cfg := config.Default()
	cfg.Labels.Tagged = []string{"status: released"}
	cfg.Labels.PreRelease = []config.PreReleaseType{
		{Type: "alpha", Label: "pre: alpha"}, {Type: "beta", Label: "pre: beta"}, {Type: "rc", Label: "pre: rc"},
	}

	f := &forgetest.Fake{
		GitDir:            gitOut(t, dir, "remote", "get-url", "--push", "origin"),
		RepoLabels:        []string{"release: pending", "status: released", "pre: alpha", "pre: beta", "pre: rc"},
		DefaultBranchName: "main",
	}
	var stdout bytes.Buffer

	if err := doPR(t.Context(), dir, cfg, "", f, discardLogger(), false, &stdout); err != nil {
		t.Fatalf("doPR() error = %v", err)
	}

	body := f.CreatedPullRequests[0].Body
	for _, want := range []string{"tags `v0.1.0`", "`status: released`", "`pre: alpha`", "`pre: beta`", "`pre: rc`"} {
		if !strings.Contains(body, want) {
			t.Fatalf("body = %q, want it to contain %q", body, want)
		}
	}
}

// TestDoPRAddsTheGuideToAnExistingPullRequestWithoutAPush covers a release
// pull request opened before the "How this release works" guide existed:
// its body lacks the guide, but the changelog entries and the bumped
// files already match the release branch's tip. The body must gain the
// guide on this run, through an update alone, with nothing pushed.
func TestDoPRAddsTheGuideToAnExistingPullRequestWithoutAPush(t *testing.T) {
	dir, origin := newPRRepo(t)
	commitEntry(t, dir, "feat: add the next command")

	f := newPRFake(origin)
	var first bytes.Buffer
	if err := doPR(t.Context(), dir, config.Default(), "", f, discardLogger(), false, &first); err != nil {
		t.Fatalf("doPR() first run error = %v", err)
	}
	created := f.CreatedPullRequests[0]

	legacyBody := stripGuideBlock(t, created.Body)
	if strings.Contains(legacyBody, "How this release works") {
		t.Fatalf("legacy body still carries the guide: %q", legacyBody)
	}

	headSHA := bareBranchSHA(t, origin)
	f.ListResponses = []forgetest.ListResponse{
		{Head: mainBranch, State: "open", PullRequests: []forge.PullRequest{
			{Number: 1, Title: created.Title, Body: legacyBody, HeadSHA: headSHA},
		}},
	}

	var second bytes.Buffer
	if err := doPR(t.Context(), dir, config.Default(), "", f, discardLogger(), false, &second); err != nil {
		t.Fatalf("doPR() second run error = %v", err)
	}

	if len(f.UpdatedPullRequests) != 1 {
		t.Fatalf("UpdatedPullRequests = %+v, want one", f.UpdatedPullRequests)
	}
	if !strings.Contains(f.UpdatedPullRequests[0].Body, "How this release works") {
		t.Fatalf("updated body = %q, want the guide added", f.UpdatedPullRequests[0].Body)
	}
	if !strings.Contains(second.String(), "updated chore(main): release v0.1.0") {
		t.Fatalf("stdout = %q", second.String())
	}
	if got := bareBranchSHA(t, origin); got != headSHA {
		t.Fatalf("release branch tip changed from %q to %q, want no push", headSHA, got)
	}
}

func TestDoPRDryRunWritesNothing(t *testing.T) {
	dir, origin := newPRRepo(t)
	commitEntry(t, dir, "chore: scaffold")
	tagRepo(t, dir)
	commitEntry(t, dir, "feat: add the next command")

	f := newPRFake(origin)
	var stdout bytes.Buffer

	if err := doPR(t.Context(), dir, config.Default(), "", f, discardLogger(), true, &stdout); err != nil {
		t.Fatalf("doPR() error = %v", err)
	}

	if stdout.String() != "would create chore(main): release v0.2.0\n" {
		t.Fatalf("stdout = %q", stdout.String())
	}
	for _, prefix := range []string{"", "de/"} {
		page := prefix + "01.getting-started/3.first-release.md"
		if example := documentedBlock(t, page, "text", "would create"); example != stdout.String() {
			t.Errorf("%s shows %q, got %q", page, example, stdout.String())
		}
	}
	if len(f.CreatedPullRequests) != 0 || len(f.UpdatedPullRequests) != 0 {
		t.Fatalf("dry run called the forge: created=%+v updated=%+v", f.CreatedPullRequests, f.UpdatedPullRequests)
	}
	if bareRefExists(t, origin, "refs/heads/"+mainBranch) {
		t.Fatal("dry run pushed a branch, want none")
	}
}

func TestDoPRPrintsNothingToReleaseWithoutAReleasableChange(t *testing.T) {
	dir, _ := newPRRepo(t)
	commitEntry(t, dir, "chore: initial commit")

	f := newFake()
	var stdout bytes.Buffer

	if err := doPR(t.Context(), dir, config.Default(), "", f, discardLogger(), false, &stdout); err != nil {
		t.Fatalf("doPR() error = %v", err)
	}
	if stdout.String() != "nothing to release\n" {
		t.Fatalf("stdout = %q, want %q", stdout.String(), "nothing to release\n")
	}
	if len(f.CreatedPullRequests) != 0 {
		t.Fatalf("CreatedPullRequests = %+v, want none", f.CreatedPullRequests)
	}
}

func TestDoPRBumpsAConfiguredMarkerFileOnTheReleaseBranch(t *testing.T) {
	dir, origin := newPRRepo(t)
	writeAndCommit(t, dir, "version.go", "package main\n\nconst Version = \"0.0.0\" // release-me: version\n", "chore: add the version file")
	commitEntry(t, dir, "feat: add the next command")

	cfg := config.Default()
	cfg.Files = []config.File{{Path: "version.go", Updater: "marker"}}
	f := newPRFake(origin)
	var stdout bytes.Buffer

	if err := doPR(t.Context(), dir, cfg, "", f, discardLogger(), false, &stdout); err != nil {
		t.Fatalf("doPR() error = %v", err)
	}

	got := showBareBranchFile(t, origin, "version.go")
	want := "package main\n\nconst Version = \"0.1.0\" // release-me: version\n"
	if got != want {
		t.Fatalf("version.go on the release branch = %q, want %q", got, want)
	}
}

func TestDoPRBumpsATypedUpdaterFileOnTheReleaseBranch(t *testing.T) {
	dir, origin := newPRRepo(t)
	writeAndCommit(t, dir, "Chart.yaml", "apiVersion: v2\nname: chart\nversion: 0.0.0\n", "chore: add the chart")
	commitEntry(t, dir, "feat: add the next command")

	cfg := config.Default()
	cfg.Files = []config.File{{Path: "Chart.yaml", Updater: "helm"}}
	f := newPRFake(origin)
	var stdout bytes.Buffer

	if err := doPR(t.Context(), dir, cfg, "", f, discardLogger(), false, &stdout); err != nil {
		t.Fatalf("doPR() error = %v", err)
	}

	got := showBareBranchFile(t, origin, "Chart.yaml")
	want := "apiVersion: v2\nname: chart\nversion: 0.1.0\n"
	if got != want {
		t.Fatalf("Chart.yaml on the release branch = %q, want %q", got, want)
	}
}

func TestDoPRFailsNamingThePathWhenAConfiguredFileIsMissing(t *testing.T) {
	dir, _ := newPRRepo(t)
	commitEntry(t, dir, "feat: add the next command")

	cfg := config.Default()
	cfg.Files = []config.File{{Path: "does-not-exist.go", Updater: "marker"}}
	f := newFake()
	var stdout bytes.Buffer

	err := doPR(t.Context(), dir, cfg, "", f, discardLogger(), false, &stdout)
	if err == nil {
		t.Fatal("doPR() error = nil, want an error naming the missing file")
	}
	if !strings.Contains(err.Error(), "does-not-exist.go") {
		t.Fatalf("doPR() error = %q, want it to name the path", err)
	}
}

func TestDoPRFailsNamingThePathAndKeyWhenTheKeyIsNotFound(t *testing.T) {
	dir, _ := newPRRepo(t)
	writeAndCommit(t, dir, "values.yaml", "replicaCount: 1\n", "chore: add the values file")
	commitEntry(t, dir, "feat: add the next command")

	cfg := config.Default()
	cfg.Files = []config.File{{Path: "values.yaml", Updater: "yaml", Key: "image.tag"}}
	f := newFake()
	var stdout bytes.Buffer

	err := doPR(t.Context(), dir, cfg, "", f, discardLogger(), false, &stdout)
	if err == nil {
		t.Fatal("doPR() error = nil, want an error naming the path and key")
	}
	if !strings.Contains(err.Error(), "values.yaml") || !strings.Contains(err.Error(), "image.tag") {
		t.Fatalf("doPR() error = %q, want it to name the path and key", err)
	}
}

func TestDoPRDetectsAFilesConfigChangeEvenWithTheSameTitleAndBody(t *testing.T) {
	dir, origin := newPRRepo(t)
	writeAndCommit(t, dir, "version.go", "package main\n\nconst Version = \"0.0.0\" // release-me: version\n", "chore: add the version file")
	commitEntry(t, dir, "feat: add the next command")

	f := newPRFake(origin)
	var first bytes.Buffer
	if err := doPR(t.Context(), dir, config.Default(), "", f, discardLogger(), false, &first); err != nil {
		t.Fatalf("doPR() first run error = %v", err)
	}
	created := f.CreatedPullRequests[0]
	f.ListResponses = []forgetest.ListResponse{
		{Head: mainBranch, State: "open", PullRequests: []forge.PullRequest{
			{Number: 1, Title: created.Title, Body: created.Body, HeadSHA: bareBranchSHA(t, origin)},
		}},
	}

	// release-me.yaml now lists version.go, with nothing else changed:
	// no new commit, so the title and the changelog entries are identical
	// to the first run.
	cfg := config.Default()
	cfg.Files = []config.File{{Path: "version.go", Updater: "marker"}}

	var second bytes.Buffer
	if err := doPR(t.Context(), dir, cfg, "", f, discardLogger(), false, &second); err != nil {
		t.Fatalf("doPR() second run error = %v", err)
	}

	if strings.Contains(second.String(), "up to date") {
		t.Fatalf("stdout = %q, want the file bump to be pushed, not a no-op", second.String())
	}
	got := showBareBranchFile(t, origin, "version.go")
	want := "package main\n\nconst Version = \"0.1.0\" // release-me: version\n"
	if got != want {
		t.Fatalf("version.go on the release branch = %q, want %q", got, want)
	}
}

func TestDoPRRendersAnExplicitLineWhenEveryEntryIsHidden(t *testing.T) {
	serial(t)
	const fallback = "- Version bump without user facing changes."
	dir, origin := newPRRepo(t)
	commitEntry(t, dir, "chore: scaffold")
	tagRepo(t, dir)
	commitEntry(t, dir, "feat: internal rework nobody sees")
	writeConfig(t, dir, "hidden-types: [feat]\n")
	cfg := loadConfig(t, dir)
	f := newPRFake(origin)
	var stdout bytes.Buffer

	if err := doPR(t.Context(), dir, cfg, "", f, discardLogger(), false, &stdout); err != nil {
		t.Fatalf("doPR() error = %v", err)
	}

	if len(f.CreatedPullRequests) != 1 || !strings.Contains(f.CreatedPullRequests[0].Body, fallback) {
		t.Fatalf("missing fallback in %+v", f.CreatedPullRequests)
	}
	for _, prefix := range []string{"", "de/"} {
		page := prefix + "04.reference/2.commands.md"
		example := documentedBlock(t, page, "text", fallback)
		if !strings.Contains(f.CreatedPullRequests[0].Body, example) {
			t.Errorf("body lacks %s example %q", page, example)
		}
	}
	t.Chdir(dir)
	assertReleaseOutput(t, "next", "0.2.0 (feat)\n")
	assertReleaseOutput(t, "changelog", "")
	changelogFile := showBareBranchFile(t, origin, "CHANGELOG.md")
	if !strings.Contains(changelogFile, noUserFacingChangesLine) {
		t.Fatalf("CHANGELOG.md on the release branch = %q, want the explicit line", changelogFile)
	}
	if strings.Contains(changelogFile, "### ") {
		t.Fatalf("CHANGELOG.md on the release branch = %q, want no empty section heading", changelogFile)
	}
}

func TestDoPRUsesTheForgesDefaultBranchAsBase(t *testing.T) {
	dir, origin := newPRRepo(t)
	commitEntry(t, dir, "feat: add the next command")
	createTrunk(t, dir, origin)

	f := newPRFake(origin)
	f.DefaultBranchName = "trunk"
	var stdout bytes.Buffer

	if err := doPR(t.Context(), dir, config.Default(), "", f, discardLogger(), false, &stdout); err != nil {
		t.Fatalf("doPR() error = %v", err)
	}
	if got := f.CreatedPullRequests[0].Base; got != "trunk" {
		t.Fatalf("base = %q, want %q", got, "trunk")
	}
}

func TestDoPRFallsBackToOriginHEADWhenTheForgeDefaultBranchFails(t *testing.T) {
	dir, origin := newPRRepo(t)
	commitEntry(t, dir, "feat: add the next command")
	createTrunk(t, dir, origin)
	runGit(t, dir, "symbolic-ref", "refs/remotes/origin/HEAD", "refs/remotes/origin/trunk")

	f := newPRFake(origin)
	f.DefaultBranchErr = errors.New("boom")
	var stdout bytes.Buffer

	if err := doPR(t.Context(), dir, config.Default(), "", f, discardLogger(), false, &stdout); err != nil {
		t.Fatalf("doPR() error = %v", err)
	}
	if got := f.CreatedPullRequests[0].Base; got != "trunk" {
		t.Fatalf("base = %q, want %q", got, "trunk")
	}
}

func TestDoPRFailsCleanlyWhenTheBaseBranchCannotBeResolved(t *testing.T) {
	dir, _ := newPRRepo(t)
	commitEntry(t, dir, "feat: add the next command")

	f := newFake()
	f.DefaultBranchErr = errors.New("boom")
	var stdout bytes.Buffer

	err := doPR(t.Context(), dir, config.Default(), "", f, discardLogger(), false, &stdout)
	if err == nil {
		t.Fatal("doPR() error = nil, want an error")
	}
	if len(f.CreatedPullRequests) != 0 {
		t.Fatalf("CreatedPullRequests = %+v, want none", f.CreatedPullRequests)
	}
}

func TestDoPRRejectsAMissingLabelBeforeWritingAnythingWhenCreateMissingIsFalse(t *testing.T) {
	dir, origin := newPRRepo(t)
	commitEntry(t, dir, "feat: add the next command")

	f := newPRFake(origin)
	f.RepoLabels = []string{"release: pending"} // "release: tagged" is missing
	// "labels.create-missing" defaults to true on config.Default(), which
	// would otherwise create the missing "release: tagged" label instead
	// of rejecting it, so this test, proving the report-and-fail behavior
	// the key restores, forces it off.
	cfg := config.Default()
	cfg.Labels.CreateMissing = false

	err := doPR(t.Context(), dir, cfg, "", f, discardLogger(), false, io.Discard)
	if err == nil {
		t.Fatal("doPR() error = nil, want an error")
	}
	if !strings.Contains(err.Error(), "release: tagged") {
		t.Fatalf("error = %v, want it to name the missing label", err)
	}
	if bareRefExists(t, origin, "refs/heads/"+mainBranch) {
		t.Fatal("a branch was pushed despite the missing label")
	}
}

func TestDoPRKeepsAHumanAddedLabelOnUpdate(t *testing.T) {
	dir, origin := newPRRepo(t)
	commitEntry(t, dir, "feat: add the next command")

	f := newPRFake(origin)
	var first bytes.Buffer
	if err := doPR(t.Context(), dir, config.Default(), "", f, discardLogger(), false, &first); err != nil {
		t.Fatalf("doPR() first run error = %v", err)
	}
	created := f.CreatedPullRequests[0]
	f.PRLabels = map[int][]string{1: {"release: pending", "needs human"}}
	f.ListResponses = []forgetest.ListResponse{
		{Head: mainBranch, State: "open", PullRequests: []forge.PullRequest{
			{
				Number: 1, Title: created.Title, Body: created.Body, Labels: []string{"release: pending", "needs human"},
				HeadSHA: bareBranchSHA(t, origin),
			},
		}},
	}

	commitEntry(t, dir, "fix: stop a panic")

	var second bytes.Buffer
	if err := doPR(t.Context(), dir, config.Default(), "", f, discardLogger(), false, &second); err != nil {
		t.Fatalf("doPR() second run error = %v", err)
	}

	got := f.PRLabels[1]
	want := []string{"release: pending", "needs human"}
	if !equalStrings(got, want) {
		t.Fatalf("Labels() = %v, want %v, the human-added label kept", got, want)
	}
}

// TestDoPRFollowsThePreReleaseLabelThroughATypeChangeBackToStableAndToRC
// walks a single release pull request through a label alpha, then beta,
// then no pre-release label at all, then rc, exercising "pr reads the
// label and renders the pre-release version", "removing the label returns
// it to the stable version" and "the counter counts up from the last
// pre-release tag of that type".
func TestDoPRFollowsThePreReleaseLabelThroughATypeChangeBackToStableAndToRC(t *testing.T) {
	dir, origin := newPRRepo(t)
	commitEntry(t, dir, "feat: add the next command")

	f := newPRFake(origin)
	var out bytes.Buffer
	if err := doPR(t.Context(), dir, config.Default(), "", f, discardLogger(), false, &out); err != nil {
		t.Fatalf("doPR() create error = %v", err)
	}
	pr := f.CreatedPullRequests[0]
	if pr.Title != "chore(main): release v0.1.0" {
		t.Fatalf("created title = %q, want the stable version", pr.Title)
	}

	setLabel := func(label string) {
		labels := []string{"release: pending"}
		if label != "" {
			labels = append(labels, label)
		}
		f.ListResponses = []forgetest.ListResponse{
			{Head: mainBranch, State: "open", PullRequests: []forge.PullRequest{
				{Number: 1, Title: pr.Title, Body: pr.Body, Labels: labels, HeadSHA: bareBranchSHA(t, origin)},
			}},
		}
	}
	runAndCheck := func(step, wantTitle string) {
		t.Helper()
		var buf bytes.Buffer
		if err := doPR(t.Context(), dir, config.Default(), "", f, discardLogger(), false, &buf); err != nil {
			t.Fatalf("doPR() %s error = %v", step, err)
		}
		if len(f.UpdatedPullRequests) == 0 {
			t.Fatalf("%s: no update recorded", step)
		}
		updated := f.UpdatedPullRequests[len(f.UpdatedPullRequests)-1]
		if updated.Title != wantTitle {
			t.Fatalf("%s: title = %q, want %q", step, updated.Title, wantTitle)
		}
		pr.Body = updated.Body
	}

	setLabel("release: alpha")
	runAndCheck("alpha", "chore(main): release v0.1.0-alpha.1")

	setLabel("release: beta")
	runAndCheck("beta", "chore(main): release v0.1.0-beta.1")

	setLabel("")
	runAndCheck("label removed", "chore(main): release v0.1.0")

	setLabel("release: rc")
	runAndCheck("first rc", "chore(main): release v0.1.0-rc.1")

	// Simulate release having tagged the first rc: the next one for the
	// same base version and type counts up from it. The label itself did
	// not change, but the branch moved under the first rc, so the head
	// SHA the forge reports has to be refreshed the same way a real list
	// call would before the next run leases against it.
	runGit(t, dir, "tag", "v0.1.0-rc.1")
	setLabel("release: rc")
	runAndCheck("second rc", "chore(main): release v0.1.0-rc.2")
}

func TestDoPRRejectsTwoPreReleaseLabelsAtOnce(t *testing.T) {
	dir, origin := newPRRepo(t)
	commitEntry(t, dir, "feat: add the next command")

	f := newPRFake(origin)
	var out bytes.Buffer
	if err := doPR(t.Context(), dir, config.Default(), "", f, discardLogger(), false, &out); err != nil {
		t.Fatalf("doPR() create error = %v", err)
	}
	pr := f.CreatedPullRequests[0]
	f.ListResponses = []forgetest.ListResponse{
		{Head: mainBranch, State: "open", PullRequests: []forge.PullRequest{
			{
				Number: 1, Title: pr.Title, Body: pr.Body,
				Labels: []string{"release: pending", "release: beta", "release: rc"}, HeadSHA: bareBranchSHA(t, origin),
			},
		}},
	}

	err := doPR(t.Context(), dir, config.Default(), "", f, discardLogger(), false, io.Discard)
	if err == nil {
		t.Fatal("doPR() error = nil, want an error naming both pre-release labels")
	}
	if !strings.Contains(err.Error(), "release: beta") || !strings.Contains(err.Error(), "release: rc") {
		t.Fatalf("error = %v, want it to name both labels", err)
	}
}

// TestDoPRPushesTheReleaseBranchOnEveryPreReleaseLabelTransition
// reproduces issue #28: removing or changing a pre-release label must push
// the release branch, so its changelog heading carries the version the
// label asks for, not only rewrite the pull request title. It uses
// config.Default() with no "files" configured, the shape that let the bug
// through undetected: with no bumped file whose updater embeds the
// version, nothing but the changelog heading differs when only the
// version changes.
func TestDoPRPushesTheReleaseBranchOnEveryPreReleaseLabelTransition(t *testing.T) {
	dir, origin := newPRRepo(t)
	commitEntry(t, dir, "feat: add the next command")

	cfg := config.Default()
	f := newPRFake(origin)
	var out bytes.Buffer
	if err := doPR(t.Context(), dir, cfg, "", f, discardLogger(), false, &out); err != nil {
		t.Fatalf("doPR() create error = %v", err)
	}
	created := f.CreatedPullRequests[0]
	lastSHA := bareBranchSHA(t, origin)
	if got, ok := changelog.HeadingVersion(showBareBranchFile(t, origin, "CHANGELOG.md")); !ok || got != "0.1.0" {
		t.Fatalf("created branch heading version = (%q, %v), want (%q, true)", got, ok, "0.1.0")
	}

	title, body := created.Title, created.Body
	steps := []struct {
		name  string
		label string
		want  string
	}{
		{name: "add alpha", label: "release: alpha", want: "0.1.0-alpha.1"},
		{name: "switch to beta", label: "release: beta", want: "0.1.0-beta.1"},
		{name: "switch to rc", label: "release: rc", want: "0.1.0-rc.1"},
		{name: "remove the label", label: "", want: "0.1.0"},
		{name: "add rc again", label: "release: rc", want: "0.1.0-rc.1"},
	}

	for _, step := range steps {
		labels := []string{"release: pending"}
		if step.label != "" {
			labels = append(labels, step.label)
		}
		f.ListResponses = []forgetest.ListResponse{
			{Head: mainBranch, State: "open", PullRequests: []forge.PullRequest{
				{Number: 1, Title: title, Body: body, Labels: labels, HeadSHA: lastSHA},
			}},
		}

		var buf bytes.Buffer
		if err := doPR(t.Context(), dir, cfg, "", f, discardLogger(), false, &buf); err != nil {
			t.Fatalf("%s: doPR() error = %v", step.name, err)
		}

		newSHA := bareBranchSHA(t, origin)
		if newSHA == lastSHA {
			t.Fatalf("%s: release branch SHA did not move, want a push for version %s", step.name, step.want)
		}
		lastSHA = newSHA

		changelogFile := showBareBranchFile(t, origin, "CHANGELOG.md")
		if got, ok := changelog.HeadingVersion(changelogFile); !ok || got != step.want {
			t.Fatalf("%s: changelog heading version = (%q, %v), want (%q, true)", step.name, got, ok, step.want)
		}

		if len(f.UpdatedPullRequests) == 0 {
			t.Fatalf("%s: no update recorded", step.name)
		}
		body = f.UpdatedPullRequests[len(f.UpdatedPullRequests)-1].Body
	}
}

// bareBranchPushCount counts the reflog entries mainBranch carries in a
// bare repository, the number of times something actually moved its ref
// there, core.logAllRefUpdates enabled. Counting these, instead of
// comparing the branch's current SHA to an earlier one, still catches a
// push whose commit ends up byte identical to the one already there,
// which would otherwise leave the SHA looking unchanged.
func bareBranchPushCount(t *testing.T, bareDir string) int {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "git", "--git-dir", bareDir, "reflog", "show", "--format=%H", "refs/heads/"+mainBranch)
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("git reflog show refs/heads/%s: %v", mainBranch, err)
	}
	trimmed := strings.TrimSpace(string(out))
	if trimmed == "" {
		return 0
	}
	return len(strings.Split(trimmed, "\n"))
}

// TestDoPRPushesOnlyOnceForAnInitialVersionWithBuildMetadata reproduces the
// build metadata finding: initial-version is unvalidated and stays in
// effect verbatim until the first tag exists, so a value such as
// "1.2.3+build.5" reaches the changelog heading. Before the fix,
// HeadingVersion could not parse that shape, so sameAsReleaseBranch always
// reported the branch as changed and a rerun with nothing new pushed the
// branch again, producing the exact same tree every time. That rerun's
// commit is then byte identical to the one already on the branch except
// for its timestamp, which a fast rerun can share down to the second,
// leaving the branch SHA, and even the bare origin's reflog, exactly as
// unchanged as a rerun that never pushed at all: a before/after SHA or
// reflog comparison could miss the very push it is meant to catch. The
// test pins GIT_AUTHOR_DATE and GIT_COMMITTER_DATE a second apart across
// the two runs to rule that coincidence out, so counting pushes through
// the reflog reliably tells the fixed rerun, which never calls git push,
// apart from the buggy one, which does.
func TestDoPRPushesOnlyOnceForAnInitialVersionWithBuildMetadata(t *testing.T) {
	serial(t)
	dir, origin := newPRRepo(t)
	runGit(t, origin, "config", "core.logAllRefUpdates", "true")
	commitEntry(t, dir, "feat: add the next command")

	cfg := config.Default()
	cfg.InitialVersion = "1.2.3+build.5"
	f := newPRFake(origin)

	t.Setenv("GIT_AUTHOR_DATE", "2026-01-01T00:00:00+00:00")
	t.Setenv("GIT_COMMITTER_DATE", "2026-01-01T00:00:00+00:00")

	var out bytes.Buffer
	if err := doPR(t.Context(), dir, cfg, "", f, discardLogger(), false, &out); err != nil {
		t.Fatalf("doPR() create error = %v", err)
	}
	created := f.CreatedPullRequests[0]
	if got, ok := changelog.HeadingVersion(showBareBranchFile(t, origin, "CHANGELOG.md")); !ok || got != "1.2.3+build.5" {
		t.Fatalf("created branch heading version = (%q, %v), want (%q, true)", got, ok, "1.2.3+build.5")
	}
	pushesAfterCreate := bareBranchPushCount(t, origin)

	f.ListResponses = []forgetest.ListResponse{
		{Head: mainBranch, State: "open", PullRequests: []forge.PullRequest{
			{Number: 1, Title: created.Title, Body: created.Body, HeadSHA: bareBranchSHA(t, origin)},
		}},
	}

	t.Setenv("GIT_AUTHOR_DATE", "2026-01-01T00:00:01+00:00")
	t.Setenv("GIT_COMMITTER_DATE", "2026-01-01T00:00:01+00:00")

	var rerun bytes.Buffer
	if err := doPR(t.Context(), dir, cfg, "", f, discardLogger(), false, &rerun); err != nil {
		t.Fatalf("doPR() rerun error = %v", err)
	}

	if got := bareBranchPushCount(t, origin); got != pushesAfterCreate {
		t.Fatalf("release branch pushes = %d, want %d (no push for a build metadata version that already settled)", got, pushesAfterCreate)
	}
	if !strings.Contains(rerun.String(), "release pull request up to date") {
		t.Fatalf("stdout = %q, want it to report up to date", rerun.String())
	}
}

// TestDoPRPushesNothingWhenRerunWithThePreReleaseLabelStillOn guards the
// fix above against the opposite mistake: comparing the heading's version
// must not turn every rerun into a push merely because the version
// carries a pre-release suffix. With the label unchanged, the entries
// unchanged and the branch already at that pre-release version, a rerun
// must change nothing, the same way a rerun of a stable version does.
func TestDoPRPushesNothingWhenRerunWithThePreReleaseLabelStillOn(t *testing.T) {
	dir, origin := newPRRepo(t)
	commitEntry(t, dir, "feat: add the next command")

	cfg := config.Default()
	f := newPRFake(origin)
	var out bytes.Buffer
	if err := doPR(t.Context(), dir, cfg, "", f, discardLogger(), false, &out); err != nil {
		t.Fatalf("doPR() create error = %v", err)
	}
	created := f.CreatedPullRequests[0]

	f.ListResponses = []forgetest.ListResponse{
		{Head: mainBranch, State: "open", PullRequests: []forge.PullRequest{
			{Number: 1, Title: created.Title, Body: created.Body, Labels: []string{"release: pending", "release: rc"}, HeadSHA: bareBranchSHA(t, origin)},
		}},
	}

	var addRC bytes.Buffer
	if err := doPR(t.Context(), dir, cfg, "", f, discardLogger(), false, &addRC); err != nil {
		t.Fatalf("doPR() add rc error = %v", err)
	}
	afterRC := f.UpdatedPullRequests[len(f.UpdatedPullRequests)-1]
	rcSHA := bareBranchSHA(t, origin)
	if got, ok := changelog.HeadingVersion(showBareBranchFile(t, origin, "CHANGELOG.md")); !ok || got != "0.1.0-rc.1" {
		t.Fatalf("branch heading version = (%q, %v), want (%q, true)", got, ok, "0.1.0-rc.1")
	}

	f.ListResponses = []forgetest.ListResponse{
		{Head: mainBranch, State: "open", PullRequests: []forge.PullRequest{
			{Number: 1, Title: afterRC.Title, Body: afterRC.Body, Labels: []string{"release: pending", "release: rc"}, HeadSHA: rcSHA},
		}},
	}

	updatesBeforeRerun := len(f.UpdatedPullRequests)
	var rerun bytes.Buffer
	if err := doPR(t.Context(), dir, cfg, "", f, discardLogger(), false, &rerun); err != nil {
		t.Fatalf("doPR() rerun error = %v", err)
	}

	if got := bareBranchSHA(t, origin); got != rcSHA {
		t.Fatalf("release branch SHA = %s, want it unchanged at %s", got, rcSHA)
	}
	if len(f.UpdatedPullRequests) != updatesBeforeRerun {
		t.Fatalf("UpdatedPullRequests = %+v, want no further update", f.UpdatedPullRequests)
	}
	if !strings.Contains(rerun.String(), "release pull request up to date") {
		t.Fatalf("stdout = %q, want it to report up to date", rerun.String())
	}
}

// writeAndCommit writes content to path inside dir and commits it.
func writeAndCommit(t *testing.T, dir, path, content, message string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, path), []byte(content), 0o644); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
	runGit(t, dir, "add", path)
	runGit(t, dir, "commit", "-q", "-m", message)
}

// gitOut runs git in dir, a work tree or a bare repository alike, and
// returns its trimmed stdout, failing the test when it fails.
func gitOut(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "git", args...)
	cmd.Dir = dir
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("git %s: %v", strings.Join(args, " "), err)
	}
	return strings.TrimSpace(string(out))
}

func equalStrings(got, want []string) bool {
	if len(got) != len(want) {
		return false
	}
	for i := range got {
		if got[i] != want[i] {
			return false
		}
	}
	return true
}

// openAfterCreate makes f list the release pull request it created as open,
// carrying body, at the current tip of the release branch in origin.
func openAfterCreate(t *testing.T, f *forgetest.Fake, origin, body string) {
	t.Helper()
	f.ListResponses = []forgetest.ListResponse{{Head: mainBranch, State: "open", PullRequests: []forge.PullRequest{{
		Number: 1, Title: f.CreatedPullRequests[0].Title, Body: body, Labels: []string{"release: pending"},
		HeadSHA: bareBranchSHA(t, origin),
	}}}}
}

// advanceMain commits one more feature of the component at path to main and
// returns the commits before and after it.
func advanceMain(t *testing.T, dir, path string) (before, after string) {
	t.Helper()
	before = gitOut(t, dir, "rev-parse", "HEAD")
	writeFiles(t, dir, "feat: retain refreshed sessions", map[string]string{filepath.Join(path, "session.go"): "package session\n"})
	return before, gitOut(t, dir, "rev-parse", "HEAD")
}

// TestDoPRLeavesTheProposalOfANewerCommitAlone runs pr on a checkout that
// main moved past, the job of the older of two merges.
func TestDoPRLeavesTheProposalOfANewerCommitAlone(t *testing.T) {
	for _, family := range prFamilies {
		for _, bodyOnly := range []bool{false, true} {
			name := family.name + "/push"
			if bodyOnly {
				name = family.name + "/body only"
			}
			t.Run(name, func(t *testing.T) {
				dir, origin, cfg := family.repo(t)
				path := cfg.Resolve()[0].Path
				var planned, remote string
				if !bodyOnly {
					planned, remote = advanceMain(t, dir, path)
				}
				f := newPRFake(origin)
				if err := doPR(t.Context(), dir, cfg, "", f, discardLogger(), false, io.Discard); err != nil {
					t.Fatalf("doPR() first run error = %v", err)
				}
				body := f.CreatedPullRequests[0].Body
				if bodyOnly {
					body += "\nedited by hand\n"
					planned, remote = advanceMain(t, dir, path)
				}
				openAfterCreate(t, f, origin, body)
				runGit(t, dir, "checkout", "-q", "--detach", planned)
				branch := bareBranchSHA(t, origin)
				commits := len(f.CommitBranchCalls)

				var stdout bytes.Buffer
				if err := doPR(t.Context(), dir, cfg, "", f, discardLogger(), false, &stdout); err != nil {
					t.Fatalf("doPR() on the older commit error = %v, want none", err)
				}

				want := "main moved on: planned on commit " + planned + ", now at " + remote +
					" on the remote: release pull request not written, the job of the newer commit does the work\n"
				// A shared run names a component without a change first.
				if !strings.HasSuffix(stdout.String(), want) || strings.Count(stdout.String(), "moved on") != 1 {
					t.Fatalf("stdout = %q, want it to end with %q", stdout.String(), want)
				}
				if got := bareBranchSHA(t, origin); got != branch {
					t.Fatalf("release branch moved from %s to %s", branch, got)
				}
				if len(f.CommitBranchCalls) != commits || len(f.UpdatedPullRequests) != 0 || len(f.CreatedPullRequests) != 1 {
					t.Fatalf("commits = %+v, updated = %+v, want nothing written", f.CommitBranchCalls[commits:], f.UpdatedPullRequests)
				}
			})
		}
	}
}

// movingForge advances main while the release commit is being created.
type movingForge struct {
	*forgetest.Fake
	move func()
}

func (m movingForge) CommitBranch(ctx context.Context, owner, repo string, c forge.BranchCommit) (string, error) {
	m.move()
	return m.Fake.CommitBranch(ctx, owner, repo, c)
}

func TestDoPRPublishesNothingWhenMainMovesWhileTheCommitIsCreated(t *testing.T) {
	dir, origin, cfg := newSingleComponentRepo(t)
	planned := gitOut(t, dir, "rev-parse", "HEAD")
	f := newPRFake(origin)
	moving := movingForge{Fake: f, move: func() {
		commitEntry(t, dir, "fix: retain refreshed sessions")
	}}

	var stdout bytes.Buffer
	if err := doPR(t.Context(), dir, cfg, "", moving, discardLogger(), false, &stdout); err != nil {
		t.Fatalf("doPR() error = %v, want none", err)
	}

	if !strings.Contains(stdout.String(), "planned on commit "+planned) {
		t.Fatalf("stdout = %q, want the planned commit %s named", stdout.String(), planned)
	}
	if bareRefExists(t, origin, "refs/heads/"+mainBranch) || len(f.CreatedPullRequests) != 0 {
		t.Fatalf("created = %+v, want no branch and no pull request", f.CreatedPullRequests)
	}
}

func TestDoPRFailsWhenTheBaseBranchIsNotOnTheRemote(t *testing.T) {
	dir, origin, cfg := newSingleComponentRepo(t)
	if err := os.Remove(filepath.Join(origin, "refs", "heads", "main")); err != nil {
		t.Fatalf("remove main of %s: %v", origin, err)
	}
	f := newPRFake(origin)

	err := doPR(t.Context(), dir, cfg, "", f, discardLogger(), false, io.Discard)

	if err == nil || !strings.Contains(err.Error(), "branch main does not exist on the remote") {
		t.Fatalf("doPR() error = %v, want the missing base branch named", err)
	}
	if bareRefExists(t, origin, "refs/heads/"+mainBranch) || len(f.CreatedPullRequests) != 0 {
		t.Fatalf("created = %+v, want no branch and no pull request", f.CreatedPullRequests)
	}
}

func TestDoPRPreviewsOnACheckoutMainMovedPast(t *testing.T) {
	dir, origin, cfg := newSingleComponentRepo(t)
	planned, _ := advanceMain(t, dir, "")
	runGit(t, dir, "checkout", "-q", "--detach", planned)

	var stdout bytes.Buffer
	if err := doPR(t.Context(), dir, cfg, "", newPRFake(origin), discardLogger(), true, &stdout); err != nil {
		t.Fatalf("doPR() error = %v", err)
	}

	if want := "would create chore(main): release v0.1.0\n"; stdout.String() != want {
		t.Fatalf("stdout = %q, want %q", stdout.String(), want)
	}
}

// TestDoRunPublishesAMergedReleaseAfterAFurtherCommitLanded runs on the
// merge of api's release pull request while main already moved on: web's
// proposal is left to the newer job, api's release is still published.
func TestDoRunPublishesAMergedReleaseAfterAFurtherCommitLanded(t *testing.T) {
	dir, origin := newPRRepo(t)
	writeConfig(t, dir, "components:\n  api:\n    path: api\n  web:\n    path: web\n")
	writeFiles(t, dir, "chore: scaffold packages", map[string]string{"api/README.md": "api\n", "web/README.md": "web\n"})
	runGit(t, dir, "tag", "api/v1.0.0")
	runGit(t, dir, "tag", "web/v1.0.0")
	writeFiles(t, dir, "feat: export reports", map[string]string{"web/export.ts": "export {}\n"})
	writeFiles(t, dir, "chore(api): release v1.1.0", map[string]string{"api/CHANGELOG.md": "# Changelog\n"})
	released := gitOut(t, dir, "rev-parse", "HEAD")
	commitEntry(t, dir, "fix: retain refreshed sessions")
	runGit(t, dir, "checkout", "-q", "--detach", released)

	f := newPRFake(origin)
	f.ListResponses = []forgetest.ListResponse{{Head: "release-me/api", State: "closed", PullRequests: []forge.PullRequest{{
		Number: 9, Title: "chore(api): release v1.1.0", Merged: true, HeadSHA: released, Labels: []string{"release: pending"},
	}}}}
	f.MergeCommits = map[int]string{9: released}
	f.PRLabels = map[int][]string{9: {"release: pending"}}

	var stdout bytes.Buffer
	if err := doRun(t.Context(), dir, loadConfig(t, dir), "", f, discardLogger(), false, &stdout); err != nil {
		t.Fatalf("doRun() error = %v", err)
	}

	if !strings.Contains(stdout.String(), "main moved on: planned on commit "+released) {
		t.Fatalf("stdout = %q, want web's proposal left to the newer job", stdout.String())
	}
	if len(f.CreatedPullRequests) != 0 {
		t.Fatalf("CreatedPullRequests = %+v, want none", f.CreatedPullRequests)
	}
	if got, want := createdTagNames(f), []string{"api/v1.1.0"}; !equalStrings(got, want) {
		t.Fatalf("tags = %v, want %v", got, want)
	}
	if len(f.CreatedReleases) != 1 {
		t.Fatalf("CreatedReleases = %+v, want one", f.CreatedReleases)
	}
}

func assertReleaseOutput(t *testing.T, command, want string) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	if code := run([]string{command}, &stdout, &stderr); code != 0 || stdout.String() != want {
		t.Fatalf("%s exited %d, stdout = %q, want %q, stderr = %q", command, code, stdout.String(), want, stderr.String())
	}
}

func TestDoPRDryRunKeepsLocalRefsAndNextWhenTheBranchMatches(t *testing.T) {
	serial(t)
	dir, origin := newPRRepo(t)
	t.Chdir(dir)
	commitEntry(t, dir, "chore: scaffold")
	tagRepo(t, dir)
	commitEntry(t, dir, "feat: add search")
	const next = "0.2.0 (feat)\n"
	assertReleaseOutput(t, "next", next)
	setup := newPRFake(origin)
	if err := doPR(t.Context(), dir, config.Default(), "", setup, discardLogger(), false, io.Discard); err != nil {
		t.Fatal(err)
	}
	created := setup.CreatedPullRequests[0]
	runGit(t, origin, "tag", "v0.2.0", "main")
	local, remote := gitOut(t, dir, "show-ref"), gitOut(t, origin, "show-ref")
	for range 2 {
		f := newPRFake(origin)
		f.ListResponses = []forgetest.ListResponse{{Head: mainBranch, State: "open", PullRequests: []forge.PullRequest{
			{Number: 1, Labels: []string{"release: pending"}, Title: created.Title, Body: created.Body, HeadSHA: bareBranchSHA(t, origin)},
		}}}
		var stdout bytes.Buffer
		if err := doPR(t.Context(), dir, config.Default(), "", f, discardLogger(), true, &stdout); err != nil {
			t.Fatal(err)
		}
		if stdout.String() != "release pull request up to date\n" {
			t.Errorf("preview = %q", stdout.String())
		}
		if got := gitOut(t, dir, "show-ref"); got != local {
			t.Errorf("local refs changed from %s to %s", local, got)
		}
		if gitOut(t, origin, "show-ref") != remote || len(f.CreatedPullRequests)+len(f.UpdatedPullRequests)+len(f.AddLabelsCalls) != 0 {
			t.Error("preview changed the remote")
		}
		assertReleaseOutput(t, "next", next)
	}
}
