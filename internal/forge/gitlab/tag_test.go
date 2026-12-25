// Copyright 2026 Simon Ostendorf
// SPDX-License-Identifier: Apache-2.0

package gitlab_test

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

func TestTagCommit(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name      string
		status    int
		body      string
		want      string
		wantErrIs error
		wantErr   string
	}{
		{
			name: "reads the commit of a plain tag", status: http.StatusOK,
			body: `{"name": "v1.0.0", "target": "deadbeef", "commit": {"id": "deadbeef"}}`, want: "deadbeef",
		},
		{
			name: "reads the commit, not the tag object, of an annotated tag", status: http.StatusOK,
			body: `{"name": "v1.0.0", "target": "0a1b2c3", "commit": {"id": "deadbeef"}}`, want: "deadbeef",
		},
		{
			name: "reports an absent tag", status: http.StatusNotFound,
			body: `{"message": "404 Tag Not Found"}`, wantErrIs: forge.ErrTagNotFound,
		},
		{name: "refuses a response without a commit", status: http.StatusOK, body: `{"name": "v1.0.0"}`, wantErr: "names no commit"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			mux := http.NewServeMux()
			mux.HandleFunc("/api/v4/projects/owner%2Frepo/repository/tags/v1.0.0", func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(tc.status)
				fmt.Fprint(w, tc.body)
			})
			f, _ := newTestForge(t, mux)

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

func TestTagsFollowsEveryPageAndKeepsThePrefixInItsLetterCase(t *testing.T) {
	t.Parallel()
	mux := http.NewServeMux()
	mux.HandleFunc("/api/v4/projects/owner%2Frepo/repository/tags", func(w http.ResponseWriter, r *http.Request) {
		if got := r.URL.Query().Get("search"); got != "^api/v1." {
			t.Errorf("search = %q, want ^api/v1.", got)
		}
		if r.URL.Query().Get("page") == "1" {
			w.Header().Set("X-Next-Page", "2")
			fmt.Fprint(w, `[{"name": "api/v1.0.0"}, {"name": "API/v1.5.0"}]`)
			return
		}
		fmt.Fprint(w, `[{"name": "api/v1.1.0"}]`)
	})
	f, _ := newTestForge(t, mux)

	got, err := f.Tags(context.Background(), "owner", "repo", "api/v1.")
	if want := []string{"api/v1.0.0", "api/v1.1.0"}; err != nil || !slices.Equal(got, want) {
		t.Fatalf("Tags() = %q, %v; want %q", got, err, want)
	}
}

func TestCreateTagTellsADuplicateFromAnotherRefusal(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name         string
		status       int
		message      string
		wantConflict bool
	}{
		{name: "400 for a duplicate is a conflict", status: http.StatusBadRequest, message: "Tag v1.0.0 already exists", wantConflict: true},
		{name: "400 for an invalid ref is not", status: http.StatusBadRequest, message: "Target x is invalid"},
		{name: "409 is a conflict", status: http.StatusConflict, message: "Conflict", wantConflict: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			mux := http.NewServeMux()
			mux.HandleFunc("/api/v4/projects/owner%2Frepo/repository/tags", func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(tc.status)
				fmt.Fprintf(w, `{"message": %q}`, tc.message)
			})
			f, _ := newTestForge(t, mux)

			err := f.CreateTag(context.Background(), "owner", "repo", "v1.0.0", "x")
			if err == nil || errors.Is(err, forge.ErrTagExists) != tc.wantConflict || !strings.Contains(err.Error(), tc.message) {
				t.Fatalf("CreateTag() error = %v, want conflict %v with the forge's message", err, tc.wantConflict)
			}
		})
	}
}
