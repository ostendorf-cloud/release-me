// Copyright 2026 Simon Ostendorf
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"bytes"
	"strings"
	"testing"

	"github.com/ostendorf-cloud/release-me/internal/forge"
	"github.com/ostendorf-cloud/release-me/internal/forge/forgetest"
)

func TestReleaseBranchBehindTheDefaultBranchIsRebuiltOnlyWhenRebaseIsOn(t *testing.T) {
	for _, family := range prFamilies {
		for _, tc := range []struct {
			name       string
			rebase     bool
			behind     bool
			wantPushed bool
		}{
			{name: "off and behind keeps the branch", behind: true},
			{name: "on and behind rebuilds the branch", rebase: true, behind: true, wantPushed: true},
			{name: "on and on the tip keeps the branch", rebase: true},
		} {
			t.Run(family.name+"/"+tc.name, func(t *testing.T) {
				dir, origin, cfg := family.repo(t)
				cfg.ReleasePullRequestRebase = tc.rebase
				f := newPRFake(origin)
				var out bytes.Buffer
				if err := doPR(t.Context(), dir, cfg, "", f, discardLogger(), false, &out); err != nil {
					t.Fatal(err)
				}
				created := f.CreatedPullRequests[0]
				before := bareBranchSHA(t, origin)
				f.ListResponses = []forgetest.ListResponse{{Head: mainBranch, State: "open", PullRequests: []forge.PullRequest{{Number: 1, Title: created.Title, Body: created.Body, HeadSHA: before, Labels: []string{"release: pending"}}}}}
				if tc.behind {
					commitEntry(t, dir, "chore: tidy the editor settings")
				}
				pushesBefore := len(f.CommitBranchCalls)
				tip, err := gitOutput(t.Context(), dir, "rev-parse", "HEAD")
				if err != nil {
					t.Fatal(err)
				}
				if err := doPR(t.Context(), dir, cfg, "", f, discardLogger(), false, &out); err != nil {
					t.Fatal(err)
				}
				after := bareBranchSHA(t, origin)
				pushes := len(f.CommitBranchCalls) - pushesBefore
				if !tc.wantPushed {
					if pushes != 0 {
						t.Fatalf("pushed %d release commits, want none", pushes)
					}
					if after != before {
						t.Fatalf("branch moved from %s to %s, want it unchanged", before, after)
					}
					return
				}
				if after == before || pushes != 1 {
					t.Fatalf("pushes = %d, branch %s -> %s, want one rebuilt commit", pushes, before, after)
				}
				parentLine, err := gitOutput(t.Context(), origin, "log", "-1", "--format=%P", mainBranch)
				if err != nil {
					t.Fatal(err)
				}
				parents := strings.Fields(parentLine)
				if len(parents) != 1 || parents[0] != tip {
					t.Fatalf("parents = %v, want exactly the default branch tip %s", parents, tip)
				}
				if len(f.CreatedPullRequests) != 1 {
					t.Fatalf("created %d pull requests, want the open one reused", len(f.CreatedPullRequests))
				}
			})
		}
	}
}
