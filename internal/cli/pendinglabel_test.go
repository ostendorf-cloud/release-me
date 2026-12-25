// Copyright 2026 Simon Ostendorf
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"bytes"
	"fmt"
	"strings"
	"testing"

	"github.com/ostendorf-cloud/release-me/internal/forge"
	"github.com/ostendorf-cloud/release-me/internal/forge/forgetest"
)

func TestPRRestoresTheMissingPendingLabelOfAnUnchangedPullRequest(t *testing.T) {
	const components = "components:\n  api:\n    path: api\n"
	for _, tc := range []struct{ name, config string }{
		{name: "single"},
		{name: "shared", config: "release-pull-request: shared\n" + components},
		{name: "locked", config: "versioning: locked\n" + components},
	} {
		for _, dryRun := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s, dry run %t", tc.name, dryRun), func(t *testing.T) {
				dir, remote := newPRRepo(t)
				writeConfig(t, dir, tc.config)
				writeFiles(t, dir, "feat: export reports", map[string]string{"api/export.go": "package api\n"})
				cfg := loadConfig(t, dir)
				f := newPRFake(remote)
				var out bytes.Buffer
				if err := doPR(t.Context(), dir, cfg, "", f, discardLogger(), false, &out); err != nil {
					t.Fatal(err)
				}
				if len(f.CreatedPullRequests) != 1 {
					t.Fatalf("CreatedPullRequests = %+v", f.CreatedPullRequests)
				}
				created := f.CreatedPullRequests[0]
				f.ListResponses = []forgetest.ListResponse{{Head: created.Head, State: "open", PullRequests: []forge.PullRequest{
					{Number: 1, Title: created.Title, Body: created.Body, Labels: []string{"documentation"}},
				}}}
				f.PRLabels = map[int][]string{1: {"documentation"}}

				out.Reset()
				if err := doPR(t.Context(), dir, cfg, "", f, discardLogger(), dryRun, &out); err != nil {
					t.Fatal(err)
				}
				want, adds := "added the missing pending label to pull request #1", 1
				if dryRun {
					want, adds = "would add the missing pending label to pull request #1", 0
				}
				if !strings.Contains(out.String(), want) || !strings.Contains(out.String(), "release pull request up to date") {
					t.Fatalf("stdout = %q, want %q and up to date", out.String(), want)
				}
				if len(f.AddLabelsCalls) != adds || len(f.UpdatedPullRequests) != 0 {
					t.Fatalf("AddLabelsCalls = %+v, updates = %+v", f.AddLabelsCalls, f.UpdatedPullRequests)
				}
			})
		}
	}
}
