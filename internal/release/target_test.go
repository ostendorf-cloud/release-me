// Copyright 2026 Simon Ostendorf
// SPDX-License-Identifier: Apache-2.0

package release_test

import (
	"context"
	"slices"
	"testing"

	"github.com/ostendorf-cloud/release-me/internal/forge"
	"github.com/ostendorf-cloud/release-me/internal/forge/forgetest"
	"github.com/ostendorf-cloud/release-me/internal/release"
)

func TestMergedInto(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name, target, base string
		want               bool
	}{
		{name: "the base branch", target: "main", base: "main", want: true},
		{name: "another branch", target: "develop", base: "main"},
		{name: "an empty target", base: "main"},
		{name: "an empty base", target: "main"},
		{name: "both empty"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := release.MergedInto(forge.PullRequest{TargetBranch: tc.target}, tc.base); got != tc.want {
				t.Fatalf("MergedInto(%q, %q) = %v, want %v", tc.target, tc.base, got, tc.want)
			}
		})
	}
}

var targetComponents = []release.Component{
	{Name: "api", Branch: "release-me/main", TagPrefix: "api/v", Multi: true},
	{Name: "web", Branch: "release-me/main", TagPrefix: "web/v", Multi: true},
}

// targetRunners are the three ways release reads merged pull requests,
// each with a title it reads and the tags a draft of that title is under.
var targetRunners = []struct {
	name  string
	title string
	tags  []string
	run   func(f *forgetest.Fake, draftUntilAssetsAttach, dryRun bool) ([]release.Result, error)
}{
	{
		name: "per component", title: "chore(main): release v0.2.0", tags: []string{"v0.2.0"},
		run: func(f *forgetest.Fake, draft, dryRun bool) ([]release.Result, error) {
			return runOwn(f, []release.Component{mainComponent}, draft, dryRun)
		},
	},
	{
		name: "locked", title: "chore: release v0.2.0 (api, web)", tags: []string{"api/v0.2.0", "web/v0.2.0"},
		run: func(f *forgetest.Fake, draft, dryRun bool) ([]release.Result, error) {
			return runLocked(f, targetComponents, draft, dryRun)
		},
	},
	{
		name: "shared", title: "chore: release api v0.2.0, web v0.2.0", tags: []string{"api/v0.2.0", "web/v0.2.0"},
		run: func(f *forgetest.Fake, draft, dryRun bool) ([]release.Result, error) {
			return runShared(f, targetComponents, draft, dryRun)
		},
	},
}

func targetFake(prs ...forge.PullRequest) *forgetest.Fake {
	f := &forgetest.Fake{
		ListResponses: []forgetest.ListResponse{{Head: "release-me/main", State: "closed", PullRequests: prs}},
		MergeCommits:  map[int]string{},
		PRLabels:      map[int][]string{},
	}
	for _, pr := range prs {
		f.MergeCommits[pr.Number] = "4f2a9c1"
		f.PRLabels[pr.Number] = pr.Labels
	}
	return f
}

func TestReleaseRefusesAPullRequestMergedIntoAnotherBranch(t *testing.T) {
	t.Parallel()
	const message = `skipped pull request #12: merged into "develop", not into "main"`
	cases := []struct {
		name    string
		label   string
		release string // "", "draft" or "published"
		dryRun  bool
		want    []string
	}{
		{name: "pending", label: "release: pending", want: []string{message}},
		{name: "pending in a dry run", label: "release: pending", dryRun: true, want: []string{message}},
		{name: "tagged with a draft left to resume", label: "release: tagged", release: "draft", want: []string{message}},
		{name: "tagged with a published release", label: "release: tagged", release: "published"},
	}
	for _, runner := range targetRunners {
		for _, tc := range cases {
			t.Run(runner.name+" "+tc.name, func(t *testing.T) {
				t.Parallel()
				f := targetFake(forge.PullRequest{
					Number: 12, Title: runner.title, Labels: []string{tc.label}, Merged: true, TargetBranch: "develop",
				})
				if tc.release != "" {
					f.ReleaseDrafts = map[string]bool{}
					for _, tag := range runner.tags {
						f.ReleaseDrafts[tag] = tc.release == "draft"
					}
				}

				results, err := runner.run(f, true, tc.dryRun)
				if err != nil {
					t.Fatalf("run() error = %v", err)
				}
				var got []string
				for _, r := range results {
					if !r.Refused || r.PullRequestNumber != 12 || r.Tag != "" || r.HeadSHA != "" {
						t.Fatalf("result = %+v, want only a refusal of pull request 12", r)
					}
					got = append(got, r.Message)
				}
				if !slices.Equal(got, tc.want) {
					t.Fatalf("messages = %q, want %q", got, tc.want)
				}
				if len(f.CreatedTags) != 0 || len(f.CreatedReleases) != 0 || len(f.SetLabelsCalls) != 0 {
					t.Fatalf("tags = %+v, releases = %+v, labels = %+v, want nothing written",
						f.CreatedTags, f.CreatedReleases, f.SetLabelsCalls)
				}
			})
		}
	}
}

func TestReleaseRefusesAPullRequestWhoseCommitIsNotOnTheBaseBranch(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name, label string
		dryRun      bool
	}{
		{name: "pending", label: "release: pending"},
		{name: "pending in a dry run", label: "release: pending", dryRun: true},
		{name: "tagged with a draft left to resume", label: "release: tagged"},
	}
	for _, runner := range targetRunners {
		for _, tc := range cases {
			t.Run(runner.name+" "+tc.name, func(t *testing.T) {
				t.Parallel()
				f := targetFake(forge.PullRequest{Number: 12, Title: runner.title, Labels: []string{tc.label}, Merged: true})
				f.NotOnBranch = map[int]bool{12: true}
				f.ReleaseDrafts = map[string]bool{}
				if tc.label == "release: tagged" {
					for _, tag := range runner.tags {
						f.ReleaseDrafts[tag] = true
					}
				}

				results, err := runner.run(f, true, tc.dryRun)
				if err != nil {
					t.Fatalf("run() error = %v", err)
				}
				const want = `skipped pull request #12: its merge commit is not on "main"`
				if len(results) != 1 || !results[0].Refused || results[0].Message != want || results[0].Tag != "" {
					t.Fatalf("results = %+v, want one refusal %q", results, want)
				}
				if len(f.CreatedTags) != 0 || len(f.CreatedReleases) != 0 || len(f.SetLabelsCalls) != 0 {
					t.Fatalf("tags = %+v, releases = %+v, labels = %+v, want nothing written",
						f.CreatedTags, f.CreatedReleases, f.SetLabelsCalls)
				}
			})
		}
	}
}

func TestReleaseStillReleasesThePullRequestNextToARefusedOne(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name, title, label string
		notOnBranch        bool
	}{
		{name: "pending with a commit off the base branch", label: "release: pending", notOnBranch: true},
		{name: "pending", label: "release: pending"},
		{name: "pending with an unreadable title", title: "land the release", label: "release: pending"},
		{name: "pending naming an unknown component", title: "chore: release cli v0.2.0", label: "release: pending"},
		{name: "tagged naming an unknown component", title: "chore: release cli v0.2.0", label: "release: tagged"},
	}
	for _, runner := range targetRunners {
		for _, tc := range cases {
			t.Run(runner.name+" "+tc.name, func(t *testing.T) {
				t.Parallel()
				wrong := forge.PullRequest{
					Number: 12, Title: tc.title, Labels: []string{tc.label}, Merged: true, TargetBranch: "develop",
				}
				if tc.notOnBranch {
					wrong.TargetBranch = "main"
				}
				if wrong.Title == "" {
					wrong.Title = runner.title
				}
				right := forge.PullRequest{Number: 13, Title: runner.title, Labels: []string{"release: pending"}, Merged: true}
				f := targetFake(wrong, right)
				f.NotOnBranch = map[int]bool{12: tc.notOnBranch}

				if _, err := runner.run(f, true, false); err != nil {
					t.Fatalf("run() error = %v", err)
				}
				var tags []string
				for _, tag := range f.CreatedTags {
					tags = append(tags, tag.Tag)
				}
				if !slices.Equal(tags, runner.tags) {
					t.Fatalf("CreatedTags = %q, want %q", tags, runner.tags)
				}
				if len(f.SetLabelsCalls) != 1 || f.SetLabelsCalls[0].Number != 13 {
					t.Fatalf("SetLabelsCalls = %+v, want only pull request 13", f.SetLabelsCalls)
				}
			})
		}
	}
}

func TestReleaseRefusesEveryPullRequestWithoutABaseBranch(t *testing.T) {
	t.Parallel()
	f := targetFake(forge.PullRequest{Number: 12, Title: "chore(main): release v0.2.0", Labels: []string{"release: pending"}, Merged: true})

	_, err := release.Run(context.Background(), f, "owner", "repo", "", mainComponent, testLabels, false, false, discardLogger())
	if err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	if len(f.CreatedTags) != 0 {
		t.Fatalf("CreatedTags = %+v, want none", f.CreatedTags)
	}
}
