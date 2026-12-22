// Copyright 2026 Simon Ostendorf
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"bytes"
	"errors"
	"strings"
	"testing"

	"github.com/ostendorf-cloud/release-me/internal/config"
	"github.com/ostendorf-cloud/release-me/internal/forge"
	"github.com/ostendorf-cloud/release-me/internal/forge/forgetest"
)

// retargetedFake is newFake holding one merged release pull request,
// number 12, on head, carrying label, merged into target.
func retargetedFake(head, title, label, target string) *forgetest.Fake {
	f := newFake()
	f.ListResponses = []forgetest.ListResponse{{Head: head, State: "closed", PullRequests: []forge.PullRequest{{
		Number: 12, Title: title, Labels: []string{label}, Merged: true, TargetBranch: target,
	}}}}
	f.MergeCommits = map[int]string{12: "facade01"}
	f.PRLabels = map[int][]string{12: {label}}
	return f
}

func TestDoReleasePrintsWhyItSkipsAPullRequestMergedIntoAnotherBranch(t *testing.T) {
	const want = "skipped pull request #12: merged into \"develop\", not into \"main\"\nnothing to release\n"
	locked := func(t *testing.T) (string, config.Config) {
		dir, _, cfg := newSharedRepo(t)
		cfg.Versioning = config.VersioningLocked
		return dir, cfg
	}
	shared := func(t *testing.T) (string, config.Config) {
		dir, _, cfg := newSharedRepo(t)
		return dir, cfg
	}
	cases := []struct {
		name        string
		repo        func(t *testing.T) (string, config.Config)
		head, title string
		pushBranch  bool
	}{
		{
			name: "per component", head: mainBranch, title: "chore(main): release v0.1.0",
			repo: func(t *testing.T) (string, config.Config) {
				dir, _ := newPRRepo(t)
				commitEntry(t, dir, "chore: initial commit")
				return dir, config.Default()
			},
		},
		{name: "locked", repo: locked, head: mainBranch, title: "chore: release v1.3.0 (api, web, docs)"},
		{name: "shared", repo: shared, head: mainBranch, title: "chore: release api v1.3.0"},
		{name: "leftover sweep", repo: shared, head: "release-me/api", title: "chore(api): release v1.3.0", pushBranch: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir, cfg := tc.repo(t)
			if tc.pushBranch {
				runGit(t, dir, "push", "-q", "origin", "HEAD:refs/heads/"+tc.head)
			}
			f := retargetedFake(tc.head, tc.title, "release: pending", "develop")
			var stdout bytes.Buffer

			if err := doRelease(t.Context(), dir, cfg, "", f, discardLogger(), false, &stdout); err != nil {
				t.Fatalf("doRelease() error = %v", err)
			}
			if got := stdout.String(); got != want {
				t.Fatalf("stdout = %q, want %q", got, want)
			}
			if len(f.CreatedTags) != 0 || len(f.SetLabelsCalls) != 0 {
				t.Fatalf("tags = %+v, labels = %+v, want nothing written", f.CreatedTags, f.SetLabelsCalls)
			}
		})
	}
}

func TestDoReleaseReleasesAPullRequestMergedIntoARenamedDefaultBranch(t *testing.T) {
	dir, _ := newPRRepo(t)
	commitEntry(t, dir, "chore: initial commit")
	f := retargetedFake(mainBranch, "chore(main): release v0.1.0", "release: pending", "trunk")
	f.DefaultBranchName = "trunk"
	var stdout bytes.Buffer

	if err := doRelease(t.Context(), dir, config.Default(), "", f, discardLogger(), false, &stdout); err != nil {
		t.Fatalf("doRelease() error = %v", err)
	}
	if len(f.CreatedTags) != 1 || f.CreatedTags[0].Tag != "v0.1.0" {
		t.Fatalf("CreatedTags = %+v, want v0.1.0", f.CreatedTags)
	}
}

func TestDoReleaseTagsNothingWhenTheBaseBranchCannotBeResolved(t *testing.T) {
	dir, _ := newPRRepo(t)
	commitEntry(t, dir, "chore: initial commit")
	f := mergedReleaseFake()
	f.DefaultBranchErr = errors.New("boom")
	var stdout bytes.Buffer

	err := doRelease(t.Context(), dir, config.Default(), "", f, discardLogger(), false, &stdout)
	if err == nil || !strings.Contains(err.Error(), "default branch") {
		t.Fatalf("doRelease() error = %v, want the default branch named", err)
	}
	if len(f.CreatedTags) != 0 || len(f.CreatedReleases) != 0 {
		t.Fatalf("tags = %+v, releases = %+v, want none", f.CreatedTags, f.CreatedReleases)
	}
}

func TestDoPRIsHeldBackOnlyByAReleaseMergedIntoTheBaseBranch(t *testing.T) {
	cases := []struct {
		name, label, target string
		wantCreated         int
		notOnBranch         bool
	}{
		{name: "pending with a commit off the base branch", label: "release: pending", target: "main", notOnBranch: true, wantCreated: 1},
		{name: "tagged with a commit off the base branch", label: "release: tagged", target: "main", notOnBranch: true, wantCreated: 1},
		{name: "pending on another branch", label: "release: pending", target: "develop", wantCreated: 1},
		{name: "tagged on another branch", label: "release: tagged", target: "develop", wantCreated: 1},
		{name: "pending on the base branch", label: "release: pending", target: "main"},
		{name: "tagged with a draft on the base branch", label: "release: tagged", target: "main"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir, origin := newPRRepo(t)
			commitEntry(t, dir, "feat: add the next command")
			f := retargetedFake(mainBranch, "chore(main): release v0.1.0", tc.label, tc.target)
			f.GitDir = origin
			f.NextNumber = 12
			f.NotOnBranch = map[int]bool{12: tc.notOnBranch}
			f.ReleaseDrafts = map[string]bool{"v0.1.0": true}
			cfg := config.Default()
			cfg.ForceTagCreation = false
			var stdout bytes.Buffer

			if err := doPR(t.Context(), dir, cfg, "", f, discardLogger(), false, &stdout); err != nil {
				t.Fatalf("doPR() error = %v", err)
			}
			if len(f.CreatedPullRequests) != tc.wantCreated {
				t.Fatalf("CreatedPullRequests = %+v, want %d, stdout = %q", f.CreatedPullRequests, tc.wantCreated, stdout.String())
			}
		})
	}
}
