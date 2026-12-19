// Copyright 2026 Simon Ostendorf
// SPDX-License-Identifier: Apache-2.0

package gitlab_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"sync/atomic"
	"testing"

	"github.com/ostendorf-cloud/release-me/internal/forge"
	forgegitlab "github.com/ostendorf-cloud/release-me/internal/forge/gitlab"
)

func TestWebURLs(t *testing.T) {
	t.Parallel()
	f := forgegitlab.New("https://gitlab.example.com/", "")

	if got, want := f.CompareURL("group", "project", "v0.1.0", "v0.2.0"), "https://gitlab.example.com/group/project/-/compare/v0.1.0...v0.2.0"; got != want {
		t.Errorf("CompareURL() = %q, want %q", got, want)
	}
	if got, want := f.CommitURL("group", "project", "deadbeef"), "https://gitlab.example.com/group/project/-/commit/deadbeef"; got != want {
		t.Errorf("CommitURL() = %q, want %q", got, want)
	}
	if got, want := f.IssueURL("group", "project", 7), "https://gitlab.example.com/group/project/-/issues/7"; got != want {
		t.Errorf("IssueURL() = %q, want %q", got, want)
	}
}

func TestCreateLabelSendsTheColorWithAHash(t *testing.T) {
	t.Parallel()
	mux := http.NewServeMux()
	var body map[string]string
	mux.HandleFunc("/api/v4/projects/owner%2Frepo/labels", func(w http.ResponseWriter, r *http.Request) {
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("decode body: %v", err)
		}
		w.WriteHeader(http.StatusCreated)
		fmt.Fprint(w, `{"name": "release: pending"}`)
	})
	f, _ := newTestForge(t, mux)

	if err := f.CreateLabel(context.Background(), "owner", "repo", "release: pending", "fbca04", "A release is open"); err != nil {
		t.Fatalf("CreateLabel() error = %v", err)
	}
	want := map[string]string{"name": "release: pending", "color": "#fbca04", "description": "A release is open"}
	if !reflect.DeepEqual(body, want) {
		t.Fatalf("body = %v, want %v", body, want)
	}
}

func TestCreateLabelReportsAnExistingName(t *testing.T) {
	t.Parallel()
	mux := http.NewServeMux()
	mux.HandleFunc("/api/v4/projects/owner%2Frepo/labels", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusConflict)
		fmt.Fprint(w, `{"message": "Label already exists"}`)
	})
	f, _ := newTestForge(t, mux)

	if err := f.CreateLabel(context.Background(), "owner", "repo", "x", "ffffff", ""); err == nil {
		t.Fatal("CreateLabel() error = nil, want an error")
	}
}

func TestTagExists(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name    string
		status  int
		want    bool
		wantErr bool
	}{
		{name: "tag present", status: http.StatusOK, want: true},
		{name: "tag absent", status: http.StatusNotFound, want: false},
		{name: "server error", status: http.StatusInternalServerError, wantErr: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			mux := http.NewServeMux()
			mux.HandleFunc("/api/v4/projects/owner%2Frepo/repository/tags/v0.1.0", func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(tc.status)
				fmt.Fprint(w, `{"name": "v0.1.0"}`)
			})
			f, _ := newTestForge(t, mux)

			got, err := f.TagExists(context.Background(), "owner", "repo", "v0.1.0")
			if tc.wantErr {
				if err == nil {
					t.Fatal("TagExists() error = nil, want an error")
				}
				return
			}
			if err != nil || got != tc.want {
				t.Fatalf("TagExists() = %v, %v, want %v", got, err, tc.want)
			}
		})
	}
}

func TestCreateTagMapsAConflictToErrTagExists(t *testing.T) {
	t.Parallel()
	mux := http.NewServeMux()
	mux.HandleFunc("/api/v4/projects/owner%2Frepo/repository/tags", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusConflict)
	})
	f, _ := newTestForge(t, mux)

	if err := f.CreateTag(context.Background(), "owner", "repo", "v0.1.0", "deadbeef"); !errors.Is(err, forge.ErrTagExists) {
		t.Fatalf("CreateTag() error = %v, want %v", err, forge.ErrTagExists)
	}
}

func TestMoveTagDeletesAndRecreatesTheTag(t *testing.T) {
	t.Parallel()
	mux := http.NewServeMux()
	var calls []string
	var created map[string]string
	mux.HandleFunc("/api/v4/projects/owner%2Frepo/repository/tags/v0.1.0", func(w http.ResponseWriter, r *http.Request) {
		calls = append(calls, r.Method)
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("/api/v4/projects/owner%2Frepo/repository/tags", func(w http.ResponseWriter, r *http.Request) {
		calls = append(calls, r.Method)
		if err := json.NewDecoder(r.Body).Decode(&created); err != nil {
			t.Errorf("decode body: %v", err)
		}
		w.WriteHeader(http.StatusCreated)
		fmt.Fprint(w, `{"name": "v0.1.0"}`)
	})
	f, _ := newTestForge(t, mux)

	if err := f.MoveTag(context.Background(), "owner", "repo", "v0.1.0", "deadbeef"); err != nil {
		t.Fatalf("MoveTag() error = %v", err)
	}
	if want := []string{http.MethodDelete, http.MethodPost}; !reflect.DeepEqual(calls, want) {
		t.Fatalf("calls = %v, want %v", calls, want)
	}
	if created["tag_name"] != "v0.1.0" || created["ref"] != "deadbeef" {
		t.Fatalf("created = %v", created)
	}
}

func TestMoveTagFailures(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name         string
		deleteStatus int
		createStatus int
		wantPosts    int
	}{
		{name: "delete refused", deleteStatus: http.StatusForbidden, createStatus: http.StatusCreated, wantPosts: 0},
		{name: "create refused after the delete", deleteStatus: http.StatusNoContent, createStatus: http.StatusBadRequest, wantPosts: 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			mux := http.NewServeMux()
			var posts atomic.Int32
			mux.HandleFunc("/api/v4/projects/owner%2Frepo/repository/tags/v0.1.0", func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(tc.deleteStatus)
			})
			mux.HandleFunc("/api/v4/projects/owner%2Frepo/repository/tags", func(w http.ResponseWriter, _ *http.Request) {
				posts.Add(1)
				w.WriteHeader(tc.createStatus)
			})
			f, _ := newTestForge(t, mux)

			err := f.MoveTag(context.Background(), "owner", "repo", "v0.1.0", "deadbeef")
			if err == nil {
				t.Fatal("MoveTag() error = nil, want an error")
			}
			// The error is part of the message: a connection that fails before the
			// server sees the request leaves no create call and looks like a wrong answer.
			if got := int(posts.Load()); got != tc.wantPosts {
				t.Fatalf("create calls = %d, want %d, MoveTag() error = %v", got, tc.wantPosts, err)
			}
		})
	}
}

func TestRelease(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name      string
		status    int
		body      string
		want      forge.Release
		wantErrIs error
		wantErr   bool
	}{
		{
			name:   "release with a self link",
			status: http.StatusOK,
			body:   `{"tag_name": "v0.1.0", "_links": {"self": "https://gitlab.example.com/owner/repo/-/releases/v0.1.0"}}`,
			want:   forge.Release{HTMLURL: "https://gitlab.example.com/owner/repo/-/releases/v0.1.0"},
		},
		{
			name:      "tag without a release",
			status:    http.StatusNotFound,
			body:      `{"message": "404 Not found"}`,
			wantErrIs: forge.ErrReleaseNotFound,
		},
		{name: "server error", status: http.StatusInternalServerError, wantErr: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			mux := http.NewServeMux()
			mux.HandleFunc("/api/v4/projects/owner%2Frepo/releases/v0.1.0", func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(tc.status)
				fmt.Fprint(w, tc.body)
			})
			f, _ := newTestForge(t, mux)

			got, err := f.Release(context.Background(), "owner", "repo", "v0.1.0")
			switch {
			case tc.wantErrIs != nil:
				if !errors.Is(err, tc.wantErrIs) {
					t.Fatalf("Release() error = %v, want %v", err, tc.wantErrIs)
				}
			case tc.wantErr:
				if err == nil {
					t.Fatal("Release() error = nil, want an error")
				}
			default:
				if err != nil || got != tc.want {
					t.Fatalf("Release() = %+v, %v, want %+v", got, err, tc.want)
				}
			}
		})
	}
}

func TestPullRequestStripsTheDraftMarkerAndNormalizesLineEndings(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name      string
		json      string
		wantTitle string
		wantBody  string
	}{
		{
			name:      "draft prefix",
			json:      `{"iid": 3, "title": "Draft: chore(main): release v0.1.0", "draft": true, "description": "a"}`,
			wantTitle: "chore(main): release v0.1.0",
			wantBody:  "a",
		},
		{
			name:      "bracket draft prefix",
			json:      `{"iid": 3, "title": "[Draft] chore(main): release v0.1.0", "draft": true, "description": "a"}`,
			wantTitle: "chore(main): release v0.1.0",
			wantBody:  "a",
		},
		{
			name:      "a title that starts with Draft but is not a draft",
			json:      `{"iid": 3, "title": "Draft: keep me", "draft": false, "description": "a"}`,
			wantTitle: "Draft: keep me",
			wantBody:  "a",
		},
		{
			name:      "CRLF description from the web editor",
			json:      `{"iid": 3, "title": "t", "description": "line one\r\nline two\r\n"}`,
			wantTitle: "t",
			wantBody:  "line one\nline two\n",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			mux := http.NewServeMux()
			mux.HandleFunc("/api/v4/projects/owner%2Frepo/merge_requests/3", func(w http.ResponseWriter, _ *http.Request) {
				fmt.Fprint(w, tc.json)
			})
			f, _ := newTestForge(t, mux)

			got, err := f.PullRequest(context.Background(), "owner", "repo", 3)
			if err != nil {
				t.Fatalf("PullRequest() error = %v", err)
			}
			if got.Title != tc.wantTitle || got.Body != tc.wantBody {
				t.Fatalf("PullRequest() title %q body %q, want %q and %q", got.Title, got.Body, tc.wantTitle, tc.wantBody)
			}
		})
	}
}

func TestPullRequestReportsTheAuthor(t *testing.T) {
	t.Parallel()
	mux := http.NewServeMux()
	mux.HandleFunc("/api/v4/projects/owner%2Frepo/merge_requests/3", func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, `{"iid": 3, "author": {"username": "octocat"}}`)
	})
	f, _ := newTestForge(t, mux)

	got, err := f.PullRequest(context.Background(), "owner", "repo", 3)
	if err != nil {
		t.Fatalf("PullRequest() error = %v", err)
	}
	if got.Author != "octocat" {
		t.Fatalf("Author = %q, want %q", got.Author, "octocat")
	}
}

func TestCreatePullRequestAsADraftPrefixesTheTitle(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name      string
		draft     bool
		wantTitle string
	}{
		{name: "draft", draft: true, wantTitle: "Draft: chore(main): release v0.1.0"},
		{name: "ready", draft: false, wantTitle: "chore(main): release v0.1.0"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			mux := http.NewServeMux()
			var sent map[string]string
			mux.HandleFunc("/api/v4/projects/owner%2Frepo/merge_requests", func(w http.ResponseWriter, r *http.Request) {
				if err := json.NewDecoder(r.Body).Decode(&sent); err != nil {
					t.Errorf("decode body: %v", err)
				}
				fmt.Fprintf(w, `{"iid": 12, "title": %q, "draft": %t}`, sent["title"], tc.draft)
			})
			f, _ := newTestForge(t, mux)

			got, err := f.CreatePullRequest(context.Background(), "owner", "repo", "main", "release-me/main",
				"chore(main): release v0.1.0", "body", nil, tc.draft)
			if err != nil {
				t.Fatalf("CreatePullRequest() error = %v", err)
			}
			if sent["title"] != tc.wantTitle {
				t.Fatalf("sent title = %q, want %q", sent["title"], tc.wantTitle)
			}
			if got.Title != "chore(main): release v0.1.0" {
				t.Fatalf("Title = %q, want the plain title back", got.Title)
			}
		})
	}
}

func TestUpdatePullRequestKeepsADraftADraft(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name      string
		draft     bool
		wantTitle string
	}{
		{name: "draft stays a draft", draft: true, wantTitle: "Draft: chore(main): release v0.2.0"},
		{name: "ready stays ready", draft: false, wantTitle: "chore(main): release v0.2.0"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			mux := http.NewServeMux()
			var sent map[string]string
			mux.HandleFunc("/api/v4/projects/owner%2Frepo/merge_requests/12", func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodGet {
					fmt.Fprintf(w, `{"iid": 12, "draft": %t}`, tc.draft)
					return
				}
				if err := json.NewDecoder(r.Body).Decode(&sent); err != nil {
					t.Errorf("decode body: %v", err)
				}
				fmt.Fprintf(w, `{"iid": 12, "title": %q, "draft": %t}`, sent["title"], tc.draft)
			})
			f, _ := newTestForge(t, mux)

			if _, err := f.UpdatePullRequest(context.Background(), "owner", "repo", 12, "chore(main): release v0.2.0", "body"); err != nil {
				t.Fatalf("UpdatePullRequest() error = %v", err)
			}
			if sent["title"] != tc.wantTitle {
				t.Fatalf("sent title = %q, want %q", sent["title"], tc.wantTitle)
			}
		})
	}
}
