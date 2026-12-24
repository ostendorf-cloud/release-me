// Copyright 2026 Simon Ostendorf
// SPDX-License-Identifier: Apache-2.0

//go:build gitlab

package gitlab_test

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

// TestMergeWaitsForGitLab needs no container: a fake API plays the answers GitLab
// gives while it still processes a push.
func TestMergeWaitsForGitLab(t *testing.T) {
	const oldHead, head = "4f1c2d7", "9b3e8a0"
	reads, puts := 0, 0
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/repository/branches/release-me/main"):
			_, _ = fmt.Fprintf(w, `{"commit":{"id":%q}}`, head)
		case r.Method == http.MethodPut && strings.HasSuffix(r.URL.Path, "/merge_requests/2/merge"):
			puts++
			if reads < 2 {
				t.Errorf("merge call before GitLab processed the push")
			}
			if puts == 1 {
				http.Error(w, `{"message":"405 Method Not Allowed"}`, http.StatusMethodNotAllowed)
				return
			}
			_, _ = fmt.Fprint(w, `{}`)
		case strings.HasSuffix(r.URL.Path, "/merge_requests/2"):
			reads++
			sha, state, commit := head, "opened", ""
			if reads == 1 {
				sha = oldHead
			}
			if puts == 2 {
				state, commit = "merged", "c70d5e1"
			}
			_, _ = fmt.Fprintf(w, `{"iid":2,"source_branch":"release-me/main","detailed_merge_status":"mergeable",`+
				`"sha":%q,"state":%q,"merge_commit_sha":%q}`, sha, state, commit)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	address, err := url.Parse(server.URL)
	if err != nil {
		t.Fatalf("parse the address of the fake API: %v", err)
	}
	g := &instance{port: address.Port(), client: server.Client(), token: "fake-token", password: "fake-password"}

	if merged := g.merge(t, 2); merged.MergeCommitSHA != "c70d5e1" {
		t.Errorf("merge commit = %q, want c70d5e1", merged.MergeCommitSHA)
	}
	if puts != 2 {
		t.Errorf("merge calls = %d, want 2: one answered 405 and one accepted", puts)
	}
}
