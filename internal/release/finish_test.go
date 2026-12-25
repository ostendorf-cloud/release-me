// Copyright 2026 Simon Ostendorf
// SPDX-License-Identifier: Apache-2.0

package release_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"testing"

	"github.com/ostendorf-cloud/release-me/internal/forge"
	"github.com/ostendorf-cloud/release-me/internal/forge/forgetest"
	"github.com/ostendorf-cloud/release-me/internal/release"
)

// run releases the closed pull requests of f on the shared branch for comp.
func run(f forge.Forge, comp release.Component, draftUntilAssetsAttach, dryRun bool) ([]release.Result, error) {
	return release.Run(context.Background(), f, "owner", "repo", "main", comp, testLabels, draftUntilAssetsAttach, dryRun, discardLogger())
}

func TestReleaseRefusesATagOnAnotherCommit(t *testing.T) {
	t.Parallel()
	for _, tagOnPublish := range []bool{false, true} {
		t.Run(fmt.Sprintf("tag on publish %t", tagOnPublish), func(t *testing.T) {
			t.Parallel()
			f := mergedFake("chore(main): release v0.2.0", "release: pending")
			f.ExistingTags = map[string]bool{"v0.2.0": true}
			f.TagSHAs = map[string]string{"v0.2.0": "0a1b2c3"}
			comp := mainComponent
			comp.TagOnPublish = tagOnPublish

			_, err := run(f, comp, false, false)
			want := "tag v0.2.0 points at 0a1b2c3, not at the merge commit 4f2a9c1"
			if err == nil || !strings.Contains(err.Error(), want) {
				t.Fatalf("Run() error = %v, want %q", err, want)
			}
			if len(f.CreatedReleases) != 0 || len(f.SetLabelsCalls) != 0 {
				t.Fatalf("releases = %+v, labels = %+v, want nothing written", f.CreatedReleases, f.SetLabelsCalls)
			}
		})
	}
}

// refusingTagForge reports a conflict for a tag that does not exist.
type refusingTagForge struct {
	*forgetest.Fake
	err error
}

func (f refusingTagForge) CreateTag(context.Context, string, string, string, string) error {
	return f.err
}

func TestReleaseReportsTheForgeErrorOfAConflictWithoutATag(t *testing.T) {
	t.Parallel()
	fake := mergedFake("chore(main): release v0.2.0", "release: pending")
	refusal := fmt.Errorf("invalid commit: %w", forge.ErrTagExists)

	_, err := run(refusingTagForge{Fake: fake, err: refusal}, mainComponent, false, false)
	if !errors.Is(err, refusal) {
		t.Fatalf("Run() error = %v, want the original create error", err)
	}
	if len(fake.CreatedReleases) != 0 || len(fake.SetLabelsCalls) != 0 {
		t.Fatalf("releases = %+v, labels = %+v, want nothing written", fake.CreatedReleases, fake.SetLabelsCalls)
	}
}

func TestReleaseDoesNotResumeADraftWhoseTagIsOnAnotherCommit(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name  string
		title string
		tag   string
		run   releaseRun
		comps []release.Component
	}{
		{name: "one component", title: "chore(main): release v0.2.0", tag: "v0.2.0", run: runOwn, comps: []release.Component{mainComponent}},
		{name: "shared", title: "chore: release web v0.4.1", tag: "web/v0.4.1", run: runShared, comps: apiAndWeb},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := mergedFake(tc.title, "release: tagged")
			f.ReleaseDrafts = map[string]bool{tc.tag: true}
			f.TagSHAs = map[string]string{tc.tag: "0a1b2c3"}

			results, err := tc.run(f, tc.comps, true, false)
			if err == nil || !strings.Contains(err.Error(), "points at 0a1b2c3") {
				t.Fatalf("results = %+v, error = %v, want the tag refused", results, err)
			}
		})
	}
}

func TestReleaseKeepsThePullRequestPendingUntilTheMajorTagMoves(t *testing.T) {
	t.Parallel()
	f := mergedFake("chore(main): release v1.2.0", "release: pending")
	f.ExistingTags = map[string]bool{"v1": true}
	f.MoveTagErr = errors.New("protected tag")
	comp := mainComponent
	comp.MajorTag = true

	_, err := run(f, comp, false, false)
	if !errors.Is(err, f.MoveTagErr) {
		t.Fatalf("Run() error = %v, want %v", err, f.MoveTagErr)
	}
	for _, want := range []string{
		"the release v1.2.0 is out", "major tag v1 was not moved", "allow the App or token of the release to move v1, then run release again",
	} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("Run() error = %v, want it to say %q", err, want)
		}
	}
	if len(f.SetLabelsCalls) != 0 {
		t.Fatalf("SetLabelsCalls = %+v, want the pull request pending", f.SetLabelsCalls)
	}

	// The next run finds the tag and the release the failed one left.
	f.MoveTagErr = nil
	f.ExistingTags["v1.2.0"] = true
	f.TagSHAs = map[string]string{"v1.2.0": "4f2a9c1"}
	f.ExistingReleases = map[string]bool{"v1.2.0": true}
	if _, err := run(f, comp, false, false); err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	if len(f.MovedTags) != 1 || f.MovedTags[0].SHA != "4f2a9c1" || len(f.SetLabelsCalls) != 1 {
		t.Fatalf("moved = %+v, labels = %+v, want the tag moved and the label swapped", f.MovedTags, f.SetLabelsCalls)
	}
}

func TestReleaseEndsTheMajorTagOnTheHighestVersionOfOneRun(t *testing.T) {
	t.Parallel()
	higher := forge.PullRequest{Number: 30, Title: "chore(main): release v1.3.0", Labels: []string{"release: pending"}, Merged: true}
	lower := forge.PullRequest{Number: 31, Title: "chore(main): release v1.2.1", Labels: []string{"release: pending"}, Merged: true}
	for _, deferred := range []bool{false, true} {
		for _, prs := range [][]forge.PullRequest{{higher, lower}, {lower, higher}} {
			t.Run(fmt.Sprintf("deferred %t, #%d first", deferred, prs[0].Number), func(t *testing.T) {
				t.Parallel()
				f := &forgetest.Fake{
					ListResponses: []forgetest.ListResponse{{Head: "release-me/main", State: "closed", PullRequests: prs}},
					MergeCommits:  map[int]string{30: "1300000", 31: "1210000"},
					ExistingTags:  map[string]bool{"v1": true},
				}
				comp := mainComponent
				comp.MajorTag, comp.TagOnPublish = true, deferred

				if _, err := run(f, comp, deferred, false); err != nil {
					t.Fatalf("Run() error = %v", err)
				}
				if len(f.MovedTags) == 0 || f.MovedTags[len(f.MovedTags)-1].SHA != "1300000" {
					t.Fatalf("MovedTags = %+v, want the major tag to end on v1.3.0", f.MovedTags)
				}
			})
		}
	}
}

func TestReleaseMovesTheMajorTagOnlyToTheHighestStableVersionOfItsMajor(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name    string
		tags    []string
		moved   bool
		message string
		dry     string
	}{
		{
			name: "a higher version exists", tags: []string{"v1.10.0", "v1.11.0-rc.1", "v10.0.0"},
			message: "major tag v1 not moved, v1.10.0 is higher", dry: "major tag v1 not moved, v1.10.0 is higher",
		},
		{
			name: "only a pre-release and another major are higher", tags: []string{"v1.11.0-rc.1", "v10.0.0"},
			moved: true, message: "moved major tag v1", dry: "would move major tag v1",
		},
	}
	for _, tc := range cases {
		for _, dryRun := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s, dry run %t", tc.name, dryRun), func(t *testing.T) {
				t.Parallel()
				f := mergedFake("chore(main): release v1.2.1", "release: pending")
				f.ExistingTags = map[string]bool{"v1": true}
				for _, tag := range tc.tags {
					f.ExistingTags[tag] = true
				}
				comp := mainComponent
				comp.MajorTag = true

				results, err := run(f, comp, false, dryRun)
				if err != nil {
					t.Fatalf("Run() error = %v", err)
				}
				want := tc.message
				if dryRun {
					want = tc.dry
				}
				if results[0].MajorTagMessage != want || (results[0].MajorTag != "") != tc.moved {
					t.Fatalf("major tag = %q, %q; want message %q", results[0].MajorTag, results[0].MajorTagMessage, want)
				}
				if got := len(f.MovedTags) == 1; got != (tc.moved && !dryRun) {
					t.Fatalf("MovedTags = %+v", f.MovedTags)
				}
			})
		}
	}
}

func TestRunSharedSkipsARemovedComponentOfATaggedPullRequest(t *testing.T) {
	t.Parallel()
	f := mergedFake("chore: release mobile v2.0.0, web v0.4.1", "release: tagged")
	f.ReleaseDrafts = map[string]bool{"web/v0.4.1": true}
	var log bytes.Buffer

	results, err := release.RunShared(context.Background(), f, "owner", "repo", "release-me/main", "main", apiAndWeb, nil,
		testLabels, true, false, slog.New(slog.NewTextHandler(&log, nil)))
	if err != nil {
		t.Fatalf("RunShared() error = %v", err)
	}
	var tags []string
	for _, r := range results {
		tags = append(tags, r.Tag)
	}
	if !slices.Equal(tags, []string{"web/v0.4.1"}) {
		t.Fatalf("resumed %q, want only web", tags)
	}
	for _, want := range []string{"level=WARN", "component=mobile", "number=21"} {
		if !strings.Contains(log.String(), want) {
			t.Fatalf("log = %q, want %q", log.String(), want)
		}
	}
}
