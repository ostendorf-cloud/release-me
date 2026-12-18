// Copyright 2026 Simon Ostendorf
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"bytes"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ostendorf-cloud/release-me/internal/forge"
	"github.com/ostendorf-cloud/release-me/internal/forge/forgetest"
)

func TestSignoffOfTheTokenAppearsOnceAfterEveryUpdateOfTheReleasePullRequest(t *testing.T) {
	for _, family := range prFamilies {
		t.Run(family.name, func(t *testing.T) {
			dir, origin, cfg := family.repo(t)
			f := newPRFake(origin)
			var out bytes.Buffer
			if err := doPR(t.Context(), dir, cfg, "", f, discardLogger(), false, &out); err != nil {
				t.Fatal(err)
			}
			created := f.CreatedPullRequests[0]
			want := "Signed-off-by: " + forgetest.FakeIdentity.String()
			for update := 1; update <= 2; update++ {
				f.ListResponses = []forgetest.ListResponse{{Head: mainBranch, State: "open", PullRequests: []forge.PullRequest{{
					Number: 1, Title: created.Title, Body: created.Body, Labels: []string{"release: pending"}, HeadSHA: bareBranchSHA(t, origin),
				}}}}
				writeFiles(t, dir, "fix: update number "+string(rune('0'+update)),
					map[string]string{filepath.Join(cfg.Resolve()[0].Path, "update"+string(rune('0'+update))+".go"): "package update\n"})
				if err := doPR(t.Context(), dir, cfg, "", f, discardLogger(), false, &out); err != nil {
					t.Fatalf("update %d: %v", update, err)
				}
				message, err := gitOutput(t.Context(), origin, "log", "-1", "--format=%B", mainBranch)
				if err != nil {
					t.Fatal(err)
				}
				if got := strings.Count(message, "Signed-off-by:"); got != 1 || !strings.HasSuffix(strings.TrimSpace(message), want) {
					t.Fatalf("after update %d the release commit message is %q, want one %q at its end", update, message, want)
				}
			}
		})
	}
}

func TestAReleaseCommitIsNotWrittenWhenTheTokensAccountCannotBeRead(t *testing.T) {
	for _, family := range prFamilies {
		t.Run(family.name, func(t *testing.T) {
			dir, origin, cfg := family.repo(t)
			f := newPRFake(origin)
			f.IdentityErr = errors.New("account unreadable")
			var out bytes.Buffer
			err := doPR(t.Context(), dir, cfg, "", f, discardLogger(), false, &out)
			if err == nil || !strings.Contains(err.Error(), "signoff-token-identity") {
				t.Fatalf("doPR() error = %v, want one that names signoff-token-identity", err)
			}
			if len(f.CommitBranchCalls) != 0 || len(f.CreatedPullRequests) != 0 {
				t.Fatalf("wrote %d commits and %d pull requests, want none", len(f.CommitBranchCalls), len(f.CreatedPullRequests))
			}
		})
	}
}

func TestAnAccountThatIsNoSignoffIdentityIsRefused(t *testing.T) {
	dir, origin, cfg := prFamilies[0].repo(t)
	f := newPRFake(origin)
	f.IdentityResult = forge.Identity{Name: "Bot", Email: "has space@example.com"}
	var out bytes.Buffer
	if err := doPR(t.Context(), dir, cfg, "", f, discardLogger(), false, &out); err == nil {
		t.Fatal("doPR() accepted an account whose address cannot be a Signed-off-by identity")
	}
}
