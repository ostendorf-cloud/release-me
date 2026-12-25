// Copyright 2026 Simon Ostendorf
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ostendorf-cloud/release-me/internal/config"
	"github.com/ostendorf-cloud/release-me/internal/forge"
	"github.com/ostendorf-cloud/release-me/internal/forge/forgetest"
)

const (
	skippedLine        = `skipped pull request #12: release-me/main targets "develop", not "main", close it`
	skippedWarning     = `msg="skipping a release pull request with another target branch"`
	severalOpenWarning = "more than one open release pull request"
)

func openOnMainBranch(prs ...forge.PullRequest) []forgetest.ListResponse {
	return []forgetest.ListResponse{{Head: mainBranch, State: "open", PullRequests: prs}}
}

func ontoDevelop() forge.PullRequest {
	return forge.PullRequest{
		Number: 12, Title: "chore(main): release v0.1.0", TargetBranch: "develop",
		Labels: []string{"release: pending"},
	}
}

func textLogger(w *bytes.Buffer) *slog.Logger {
	return slog.New(slog.NewTextHandler(w, nil))
}

func TestDoPRSkipsAnOpenPullRequestOntoAnotherBranch(t *testing.T) {
	for _, tc := range []struct {
		name string
		repo func(t *testing.T) (dir, origin string, cfg config.Config)
	}{
		{name: "per component", repo: newSingleComponentRepo},
		{name: "locked", repo: newLockedFamilyRepo},
		{name: "shared", repo: newSharedRepo},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir, origin, cfg := tc.repo(t)
			f := newPRFake(origin)
			f.ListResponses = openOnMainBranch(ontoDevelop())
			var stdout, logs bytes.Buffer

			if err := doPR(t.Context(), dir, cfg, "", f, textLogger(&logs), false, &stdout); err != nil {
				t.Fatalf("doPR() error = %v", err)
			}

			if len(f.CreatedPullRequests) != 1 || f.CreatedPullRequests[0].Base != "main" {
				t.Fatalf("CreatedPullRequests = %+v, want one onto main", f.CreatedPullRequests)
			}
			if len(f.UpdatedPullRequests) != 0 {
				t.Fatalf("UpdatedPullRequests = %+v, want none", f.UpdatedPullRequests)
			}
			if got := strings.Count(stdout.String(), skippedLine+"\n"); got != 1 {
				t.Fatalf("stdout = %q, want the line %q once", stdout.String(), skippedLine)
			}
			if got := strings.Count(logs.String(), skippedWarning); got != 1 {
				t.Fatalf("logs = %q, want one warning about the skipped pull request", logs.String())
			}
			for _, want := range []string{"level=WARN", "number=12", "head=" + mainBranch, "target=develop", "base=main"} {
				if !strings.Contains(logs.String(), want) {
					t.Errorf("logs = %q, want it to contain %q", logs.String(), want)
				}
			}
		})
	}
}

func TestDoPRPrefixesTheSkippedPullRequestWithItsComponent(t *testing.T) {
	dir, origin := newPRRepo(t)
	writeConfig(t, dir, "components:\n  api:\n    path: api\n  web:\n    path: web\n")
	writeFiles(t, dir, "feat: export orders as CSV", map[string]string{"api/export.go": "package api\n"})
	cfg, err := config.Load(filepath.Join(dir, "release-me.yaml"))
	if err != nil {
		t.Fatalf("config.Load() error = %v", err)
	}
	f := newPRFake(origin)
	f.ListResponses = []forgetest.ListResponse{
		{Head: "release-me/api", State: "open", PullRequests: []forge.PullRequest{ontoDevelop()}},
	}
	var stdout bytes.Buffer

	if err := doPR(t.Context(), dir, cfg, "", f, discardLogger(), false, &stdout); err != nil {
		t.Fatalf("doPR() error = %v", err)
	}

	want := `api: skipped pull request #12: release-me/api targets "develop", not "main", close it` + "\n"
	if !strings.Contains(stdout.String(), want) {
		t.Fatalf("stdout = %q, want it to contain %q", stdout.String(), want)
	}
}

func TestDoPRUpdatesTheOpenPullRequestOntoTheDefaultBranch(t *testing.T) {
	correct := func(number int) forge.PullRequest {
		return forge.PullRequest{Number: number, Title: "chore(main): release v0.1.0", Labels: []string{"release: pending"}}
	}
	for _, tc := range []struct {
		name        string
		prs         []forge.PullRequest
		wantWarning string
	}{
		{name: "listed after a skipped one", prs: []forge.PullRequest{ontoDevelop(), correct(13)}},
		{
			name:        "the first of two",
			prs:         []forge.PullRequest{ontoDevelop(), correct(13), correct(14)},
			wantWarning: "count=2 number=13",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir, origin, cfg := newSingleComponentRepo(t)
			f := newPRFake(origin)
			if err := doPR(t.Context(), dir, cfg, "", f, discardLogger(), false, &bytes.Buffer{}); err != nil {
				t.Fatalf("first doPR() error = %v", err)
			}
			f.CreatedPullRequests = nil
			for i := range tc.prs {
				tc.prs[i].HeadSHA = bareBranchSHA(t, origin)
			}
			f.ListResponses = openOnMainBranch(tc.prs...)
			commitEntry(t, dir, "fix: keep the export order stable")
			var logs bytes.Buffer

			if err := doPR(t.Context(), dir, cfg, "", f, textLogger(&logs), false, &bytes.Buffer{}); err != nil {
				t.Fatalf("doPR() error = %v", err)
			}

			if len(f.CreatedPullRequests) != 0 {
				t.Fatalf("CreatedPullRequests = %+v, want none", f.CreatedPullRequests)
			}
			if len(f.UpdatedPullRequests) != 1 || f.UpdatedPullRequests[0].Number != 13 {
				t.Fatalf("UpdatedPullRequests = %+v, want #13 alone", f.UpdatedPullRequests)
			}
			if tc.wantWarning == "" && strings.Contains(logs.String(), severalOpenWarning) {
				t.Fatalf("logs = %q, want no warning about more than one", logs.String())
			}
			if tc.wantWarning != "" &&
				(!strings.Contains(logs.String(), severalOpenWarning) || !strings.Contains(logs.String(), tc.wantWarning)) {
				t.Fatalf("logs = %q, want the warning about more than one with %q", logs.String(), tc.wantWarning)
			}
		})
	}
}

func TestDoPRReadsNothingFromASkippedPullRequest(t *testing.T) {
	dir, origin, cfg := newSingleComponentRepo(t)
	f := newPRFake(origin)
	skipped := ontoDevelop()
	skipped.Labels = []string{"release: pending", "release: alpha"}
	skipped.Body = "```release-me-version\n5.0.0\n```\n\n```release-me-notes\nRead the upgrade guide first.\n```\n"
	f.ListResponses = openOnMainBranch(skipped)

	if err := doPR(t.Context(), dir, cfg, "", f, discardLogger(), false, &bytes.Buffer{}); err != nil {
		t.Fatalf("doPR() error = %v", err)
	}

	if len(f.CreatedPullRequests) != 1 {
		t.Fatalf("CreatedPullRequests = %+v, want one", f.CreatedPullRequests)
	}
	created := f.CreatedPullRequests[0]
	if created.Title != "chore(main): release v0.1.0" {
		t.Fatalf("title = %q, want no override and no pre-release", created.Title)
	}
	for _, unwanted := range []string{"5.0.0", "alpha.", "Read the upgrade guide first."} {
		if strings.Contains(created.Body, unwanted) {
			t.Errorf("body = %q, want it without %q", created.Body, unwanted)
		}
	}
}

// untargeted clears the target of every listed pull request, which the
// fake would otherwise fill with the default branch.
type untargeted struct{ *forgetest.Fake }

func (u untargeted) PullRequests(ctx context.Context, owner, repo, head, state string) ([]forge.PullRequest, error) {
	list, err := u.Fake.PullRequests(ctx, owner, repo, head, state)
	for i := range list {
		list[i].TargetBranch = ""
	}
	return list, err
}

func TestDoPRSkipsAnOpenPullRequestWithoutATargetBranch(t *testing.T) {
	dir, origin, cfg := newSingleComponentRepo(t)
	f := newPRFake(origin)
	f.ListResponses = openOnMainBranch(forge.PullRequest{Number: 12})
	var stdout bytes.Buffer

	if err := doPR(t.Context(), dir, cfg, "", untargeted{f}, discardLogger(), false, &stdout); err != nil {
		t.Fatalf("doPR() error = %v", err)
	}

	want := `skipped pull request #12: release-me/main targets "", not "main", close it`
	if !strings.Contains(stdout.String(), want) {
		t.Fatalf("stdout = %q, want it to contain %q", stdout.String(), want)
	}
	if len(f.CreatedPullRequests) != 1 || len(f.UpdatedPullRequests) != 0 {
		t.Fatalf("created = %+v, updated = %+v, want one created", f.CreatedPullRequests, f.UpdatedPullRequests)
	}
}

func TestDoPRReplacesTheReleaseBranchOfASkippedPullRequest(t *testing.T) {
	for _, tc := range []struct {
		name        string
		humanCommit string
		wantErr     error
	}{
		{name: "a release commit is replaced"},
		{name: "a commit made by hand stays", humanCommit: "docs: reword the upgrade note", wantErr: errForeignReleaseBranch},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir, origin, cfg := newSingleComponentRepo(t)
			f := newPRFake(origin)
			if err := doPR(t.Context(), dir, cfg, "", f, discardLogger(), false, &bytes.Buffer{}); err != nil {
				t.Fatalf("first doPR() error = %v", err)
			}
			if tc.humanCommit != "" {
				clone := cloneReleaseBranch(t, origin)
				runGit(t, clone, "commit", "-q", "--allow-empty", "-m", tc.humanCommit)
				runGit(t, clone, "push", "-q", "origin", "HEAD:refs/heads/"+mainBranch)
			}
			before := bareBranchSHA(t, origin)
			f.CreatedPullRequests = nil
			skipped := ontoDevelop()
			skipped.HeadSHA = before
			f.ListResponses = openOnMainBranch(skipped)
			commitEntry(t, dir, "fix: keep the export order stable")

			err := doPR(t.Context(), dir, cfg, "", f, discardLogger(), false, &bytes.Buffer{})

			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("doPR() error = %v, want %v", err, tc.wantErr)
			}
			replaced := bareBranchSHA(t, origin) != before
			if wantReplaced := tc.wantErr == nil; replaced != wantReplaced {
				t.Fatalf("branch replaced = %v, want %v", replaced, wantReplaced)
			}
			wantCreated := 0
			if tc.wantErr == nil {
				wantCreated = 1
			}
			if len(f.CreatedPullRequests) != wantCreated || len(f.UpdatedPullRequests) != 0 {
				t.Fatalf("created = %+v, updated = %+v, want %d created", f.CreatedPullRequests, f.UpdatedPullRequests, wantCreated)
			}
		})
	}
}

func TestDoPRDryRunReportsASkippedPullRequest(t *testing.T) {
	dir, origin, cfg := newSingleComponentRepo(t)
	f := newPRFake(origin)
	f.ListResponses = openOnMainBranch(ontoDevelop())
	var stdout bytes.Buffer

	if err := doPR(t.Context(), dir, cfg, "", f, discardLogger(), true, &stdout); err != nil {
		t.Fatalf("doPR() error = %v", err)
	}

	for _, want := range []string{skippedLine, "would create chore(main): release v0.1.0"} {
		if !strings.Contains(stdout.String(), want) {
			t.Errorf("stdout = %q, want it to contain %q", stdout.String(), want)
		}
	}
	if len(f.CreatedPullRequests) != 0 || len(f.UpdatedPullRequests) != 0 {
		t.Fatalf("dry run called the forge: created=%+v updated=%+v", f.CreatedPullRequests, f.UpdatedPullRequests)
	}
	if bareRefExists(t, origin, "refs/heads/"+mainBranch) {
		t.Fatal("dry run pushed a branch, want none")
	}
}

func TestDoPRUpdatesAnOpenPullRequestOntoADefaultBranchNamedTrunk(t *testing.T) {
	dir, origin, cfg := newSingleComponentRepo(t)
	createTrunk(t, dir, origin)
	f := newPRFake(origin)
	f.DefaultBranchName = "trunk"
	f.ListResponses = openOnMainBranch(forge.PullRequest{Number: 13, TargetBranch: "trunk"})
	var stdout bytes.Buffer

	if err := doPR(t.Context(), dir, cfg, "", f, discardLogger(), false, &stdout); err != nil {
		t.Fatalf("doPR() error = %v", err)
	}

	if len(f.CreatedPullRequests) != 0 || len(f.UpdatedPullRequests) != 1 || f.UpdatedPullRequests[0].Number != 13 {
		t.Fatalf("created = %+v, updated = %+v, want #13 updated", f.CreatedPullRequests, f.UpdatedPullRequests)
	}
	if strings.Contains(stdout.String(), "skipped pull request") {
		t.Fatalf("stdout = %q, want nothing skipped", stdout.String())
	}
}
