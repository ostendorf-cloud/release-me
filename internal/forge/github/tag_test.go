// Copyright 2026 Simon Ostendorf
// SPDX-License-Identifier: Apache-2.0

package github_test

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/ostendorf-cloud/release-me/internal/forge"
)

// reply answers a request with status and body.
func reply(status int, body string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(status)
		fmt.Fprint(w, body)
	}
}

func TestTagCommit(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name      string
		routes    map[string]http.HandlerFunc
		want      string
		wantErrIs error
		wantErr   string
	}{
		{
			name: "reads the commit of a plain tag",
			routes: map[string]http.HandlerFunc{
				"/git/ref/tags/v1.0.0": reply(http.StatusOK, `{"ref": "refs/tags/v1.0.0", "object": {"type": "commit", "sha": "deadbeef"}}`),
			},
			want: "deadbeef",
		},
		{
			name: "follows an annotated tag to its commit",
			routes: map[string]http.HandlerFunc{
				"/git/ref/tags/v1.0.0": reply(http.StatusOK, `{"ref": "refs/tags/v1.0.0", "object": {"type": "tag", "sha": "0a1b2c3"}}`),
				"/git/tags/0a1b2c3":    reply(http.StatusOK, `{"object": {"type": "commit", "sha": "deadbeef"}}`),
			},
			want: "deadbeef",
		},
		{
			name: "refuses a tag on a tree",
			routes: map[string]http.HandlerFunc{
				"/git/ref/tags/v1.0.0": reply(http.StatusOK, `{"object": {"type": "tree", "sha": "0a1b2c3"}}`),
			},
			wantErr: "points at a tree",
		},
		{
			name: "reports an absent tag",
			routes: map[string]http.HandlerFunc{
				"/git/ref/tags/v1.0.0": reply(http.StatusNotFound, `{"message": "Not Found"}`),
			},
			wantErrIs: forge.ErrTagNotFound,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			mux := http.NewServeMux()
			for path, handler := range tc.routes {
				mux.HandleFunc("/api/v3/repos/owner/repo"+path, handler)
			}
			f := newTestForge(t, mux)

			got, err := f.TagCommit(context.Background(), "owner", "repo", "v1.0.0")
			switch {
			case tc.wantErrIs != nil:
				if !errors.Is(err, tc.wantErrIs) {
					t.Fatalf("TagCommit() error = %v, want %v", err, tc.wantErrIs)
				}
			case tc.wantErr != "":
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("TagCommit() error = %v, want %q", err, tc.wantErr)
				}
			case err != nil || got != tc.want:
				t.Fatalf("TagCommit() = %q, %v; want %q", got, err, tc.want)
			}
		})
	}
}

func TestTagsListsTheTagsWithThePrefix(t *testing.T) {
	t.Parallel()
	mux := http.NewServeMux()
	mux.HandleFunc("/api/v3/repos/owner/repo/git/matching-refs/tags/api/v1.", reply(http.StatusOK,
		`[{"ref": "refs/tags/api/v1.0.0"}, {"ref": "refs/tags/api/v1.1.0"}]`))
	f := newTestForge(t, mux)

	got, err := f.Tags(context.Background(), "owner", "repo", "api/v1.")
	if want := []string{"api/v1.0.0", "api/v1.1.0"}; err != nil || !slices.Equal(got, want) {
		t.Fatalf("Tags() = %q, %v; want %q", got, err, want)
	}
}

func TestCreateTagKeepsTheForgeMessageOfAConflict(t *testing.T) {
	t.Parallel()
	mux := http.NewServeMux()
	mux.HandleFunc("/api/v3/repos/owner/repo/git/refs",
		reply(http.StatusUnprocessableEntity, `{"message": "Reference already exists"}`))
	f := newTestForge(t, mux)

	err := f.CreateTag(context.Background(), "owner", "repo", "v1.0.0", "deadbeef")
	if !errors.Is(err, forge.ErrTagExists) || !strings.Contains(err.Error(), "Reference already exists") {
		t.Fatalf("CreateTag() error = %v, want ErrTagExists with the forge's message", err)
	}
}
