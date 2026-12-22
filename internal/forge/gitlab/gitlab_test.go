// Copyright 2026 Simon Ostendorf
// SPDX-License-Identifier: Apache-2.0

package gitlab_test

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ostendorf-cloud/release-me/internal/forge"
	forgegitlab "github.com/ostendorf-cloud/release-me/internal/forge/gitlab"
	"github.com/ostendorf-cloud/release-me/internal/release"
)

// newTestForge points a Forge at a local httptest server instead of the
// real GitLab API, so the tests never reach the network. It returns the
// server's base URL alongside the Forge, for tests that assert on a web
// URL the Forge builds from it.
func newTestForge(t *testing.T, mux *http.ServeMux) (*forgegitlab.Forge, string) {
	t.Helper()
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return forgegitlab.New(srv.URL, "a-token"), srv.URL
}

func TestPullRequest(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name      string
		number    int
		handler   http.HandlerFunc
		want      forge.PullRequest
		wantErrIs error
		wantErr   bool
	}{
		{
			name:   "reads title, body, labels, URL and head SHA",
			number: 5,
			handler: func(w http.ResponseWriter, _ *http.Request) {
				fmt.Fprint(w, `{
					"iid": 5,
					"title": "feat: add the next command",
					"description": "adds release-me next",
					"web_url": "https://gitlab.example.com/group/project/-/merge_requests/5",
					"labels": ["release: pending", "feature"],
					"state": "opened",
					"sha": "deadbeef",
					"target_branch": "main"
				}`)
			},
			want: forge.PullRequest{
				Number:  5,
				Title:   "feat: add the next command",
				Body:    "adds release-me next",
				Labels:  []string{"release: pending", "feature"},
				URL:     "https://gitlab.example.com/group/project/-/merge_requests/5",
				HeadSHA: "deadbeef",

				TargetBranch: "main",
			},
		},
		{
			name:   "returns not found with a fallback URL",
			number: 9,
			handler: func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusNotFound)
				fmt.Fprint(w, `{"message": "404 Not found"}`)
			},
			wantErrIs: forge.ErrNotFound,
		},
		{
			name:   "wraps a server error",
			number: 3,
			handler: func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusInternalServerError)
			},
			wantErr: true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			mux := http.NewServeMux()
			mux.HandleFunc(fmt.Sprintf("/api/v4/projects/owner%%2Frepo/merge_requests/%d", tc.number), tc.handler)
			f, baseURL := newTestForge(t, mux)

			got, err := f.PullRequest(context.Background(), "owner", "repo", tc.number)
			switch {
			case tc.wantErr:
				if err == nil {
					t.Fatal("PullRequest() error = nil, want an error")
				}
				if errors.Is(err, forge.ErrNotFound) {
					t.Fatal("PullRequest() error wraps forge.ErrNotFound, want a plain error")
				}
			case tc.wantErrIs != nil:
				if !errors.Is(err, tc.wantErrIs) {
					t.Fatalf("PullRequest() error = %v, want %v", err, tc.wantErrIs)
				}
				wantURL := fmt.Sprintf("%s/owner/repo/-/merge_requests/%d", baseURL, tc.number)
				if got.URL != wantURL {
					t.Fatalf("PullRequest() URL = %q, want %q", got.URL, wantURL)
				}
			default:
				if err != nil {
					t.Fatalf("PullRequest() error = %v", err)
				}
				if !reflect.DeepEqual(got, tc.want) {
					t.Fatalf("PullRequest() = %+v, want %+v", got, tc.want)
				}
			}
		})
	}
}

func TestPullRequests(t *testing.T) {
	t.Parallel()
	mux := http.NewServeMux()
	mux.HandleFunc("/api/v4/projects/owner%2Frepo/merge_requests", func(w http.ResponseWriter, r *http.Request) {
		if got := r.URL.Query().Get("source_branch"); got != "release-me/main" {
			t.Errorf("source_branch query = %q, want %q", got, "release-me/main")
		}
		if got := r.URL.Query().Get("state"); got != "opened" {
			t.Errorf("state query = %q, want %q", got, "opened")
		}
		fmt.Fprint(w, `[{"iid": 9, "title": "chore(main): release v0.2.0", "state": "opened", "target_branch": "main"}]`)
	})
	f, _ := newTestForge(t, mux)

	got, err := f.PullRequests(context.Background(), "owner", "repo", "release-me/main", "open")
	if err != nil {
		t.Fatalf("PullRequests() error = %v", err)
	}
	want := []forge.PullRequest{{Number: 9, Title: "chore(main): release v0.2.0", TargetBranch: "main"}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("PullRequests() = %+v, want %+v", got, want)
	}
}

func TestPullRequestsLeavesOutMergeRequestsFromForks(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name   string
		source string
		want   []int
	}{
		{name: "from the project itself", source: "42", want: []int{9}},
		{name: "from a fork", source: "77"},
		{name: "from a deleted fork", source: "null"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			mux := http.NewServeMux()
			mux.HandleFunc("/api/v4/projects/owner%2Frepo/merge_requests", func(w http.ResponseWriter, _ *http.Request) {
				fmt.Fprintf(w, `[{"iid": 9, "state": "opened", "source_project_id": %s, "target_project_id": 42}]`, tc.source)
			})
			f, _ := newTestForge(t, mux)

			prs, err := f.PullRequests(context.Background(), "owner", "repo", "release-me/main", "open")
			if err != nil {
				t.Fatalf("PullRequests() error = %v", err)
			}
			var got []int
			for _, pr := range prs {
				got = append(got, pr.Number)
			}
			if !slices.Equal(got, tc.want) {
				t.Fatalf("PullRequests() numbers = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestPullRequestsFollowsPagination(t *testing.T) {
	t.Parallel()
	mux := http.NewServeMux()
	calls := 0
	mux.HandleFunc("/api/v4/projects/owner%2Frepo/merge_requests", func(w http.ResponseWriter, r *http.Request) {
		calls++
		switch r.URL.Query().Get("page") {
		case "1":
			w.Header().Set("X-Next-Page", "2")
			fmt.Fprint(w, `[{"iid": 1, "title": "first"}]`)
		default:
			fmt.Fprint(w, `[{"iid": 2, "title": "second"}]`)
		}
	})
	f, _ := newTestForge(t, mux)

	got, err := f.PullRequests(context.Background(), "owner", "repo", "head", "open")
	if err != nil {
		t.Fatalf("PullRequests() error = %v", err)
	}
	if calls != 2 {
		t.Fatalf("calls = %d, want 2", calls)
	}
	want := []forge.PullRequest{{Number: 1, Title: "first"}, {Number: 2, Title: "second"}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("PullRequests() = %+v, want %+v", got, want)
	}
}

// retryServer answers every merge request creation with the status and body
// of its first element, one element per call, and the last element for every
// call after. It counts the calls.
func retryServer(t *testing.T, answers []retryAnswer) (*forgegitlab.Forge, func() int) {
	t.Helper()
	var mu sync.Mutex
	calls := 0
	mux := http.NewServeMux()
	mux.HandleFunc("/api/v4/projects/owner%2Frepo/merge_requests", func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		answer := answers[min(calls, len(answers)-1)]
		calls++
		mu.Unlock()
		w.WriteHeader(answer.status)
		fmt.Fprint(w, answer.body)
	})
	f, _ := newTestForge(t, mux)
	forgegitlab.SetBranchLagDelay(f, 0)
	return f, func() int {
		mu.Lock()
		defer mu.Unlock()
		return calls
	}
}

type retryAnswer struct {
	status int
	body   string
}

const (
	noBranchJSON = `{"message":{"source_branch":["does not exist"]}}`
	createdJSON  = `{"iid": 7, "title": "chore(main): release v0.1.0"}`
)

func TestCreatePullRequestWaitsForABranchTheAPIDoesNotListYet(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name      string
		answers   []retryAnswer
		wantCalls int
		wantErr   bool
	}{
		{
			name:      "the structured answer is retried until the merge request exists",
			answers:   []retryAnswer{{400, noBranchJSON}, {400, noBranchJSON}, {201, createdJSON}},
			wantCalls: 3,
		},
		{
			name:      "an answer that is plain text still counts as the same one",
			answers:   []retryAnswer{{400, `source_branch does not exist`}, {201, createdJSON}},
			wantCalls: 2,
		},
		{
			name:      "the tries are bounded",
			answers:   []retryAnswer{{400, noBranchJSON}},
			wantCalls: forgegitlab.BranchLagAttempts,
			wantErr:   true,
		},
		{
			name:      "another complaint about the same branch is returned at once",
			answers:   []retryAnswer{{400, `{"message":{"source_branch":["is invalid"]}}`}},
			wantCalls: 1,
			wantErr:   true,
		},
		{
			name:      "another bad request is returned at once",
			answers:   []retryAnswer{{400, `{"message":{"title":["is too long"]}}`}},
			wantCalls: 1,
			wantErr:   true,
		},
		{
			name:      "a missing branch named in another field is not retried",
			answers:   []retryAnswer{{400, `{"message":{"target_branch":["does not exist"]}}`}},
			wantCalls: 1,
			wantErr:   true,
		},
		{
			name:      "a status other than 400 is returned at once",
			answers:   []retryAnswer{{500, noBranchJSON}},
			wantCalls: 1,
			wantErr:   true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f, calls := retryServer(t, tc.answers)

			got, err := f.CreatePullRequest(context.Background(), "owner", "repo", "main", "release-me/main",
				"chore(main): release v0.1.0", "body", nil, false)
			if (err != nil) != tc.wantErr {
				t.Fatalf("CreatePullRequest() error = %v, want error: %v", err, tc.wantErr)
			}
			if !tc.wantErr && got.Number != 7 {
				t.Fatalf("number = %d, want 7", got.Number)
			}
			if calls() != tc.wantCalls {
				t.Fatalf("calls = %d, want %d", calls(), tc.wantCalls)
			}
		})
	}
}

func TestCreatePullRequestStopsWaitingWhenTheContextEnds(t *testing.T) {
	t.Parallel()
	var mu sync.Mutex
	calls := 0
	ctx, cancel := context.WithCancel(context.Background())
	mux := http.NewServeMux()
	mux.HandleFunc("/api/v4/projects/owner%2Frepo/merge_requests", func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		calls++
		mu.Unlock()
		// The caller gives up after the first answer, while the wait before
		// the second try is an hour long.
		cancel()
		w.WriteHeader(http.StatusBadRequest)
		fmt.Fprint(w, noBranchJSON)
	})
	f, _ := newTestForge(t, mux)
	forgegitlab.SetBranchLagDelay(f, time.Hour)

	_, err := f.CreatePullRequest(ctx, "owner", "repo", "main", "release-me/main", "t", "b", nil, false)
	if err == nil {
		t.Fatal("CreatePullRequest() error = nil, want the answer of the first try")
	}
	mu.Lock()
	defer mu.Unlock()
	if calls != 1 {
		t.Fatalf("calls = %d, want 1: a canceled context ends the wait", calls)
	}
}

func TestCreatePullRequestCreatesAndLabelsIt(t *testing.T) {
	t.Parallel()
	mux := http.NewServeMux()
	mux.HandleFunc("/api/v4/projects/owner%2Frepo/merge_requests", func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			fmt.Fprint(w, `{"iid": 12, "title": "chore(main): release v0.1.0", "description": "Release v0.1.0"}`)
			return
		}
		t.Fatalf("unexpected method %s", r.Method)
	})
	var labeled string
	mux.HandleFunc("/api/v4/projects/owner%2Frepo/merge_requests/12", func(w http.ResponseWriter, r *http.Request) {
		var body map[string]string
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Fatalf("decode labels body: %v", err)
		}
		labeled = body["add_labels"]
		fmt.Fprint(w, `{"iid": 12}`)
	})
	f, _ := newTestForge(t, mux)

	got, err := f.CreatePullRequest(context.Background(), "owner", "repo", "main", "release-me/main",
		"chore(main): release v0.1.0", "Release v0.1.0", []string{"release: pending"}, false)
	if err != nil {
		t.Fatalf("CreatePullRequest() error = %v", err)
	}
	want := forge.PullRequest{Number: 12, Title: "chore(main): release v0.1.0", Body: "Release v0.1.0", Labels: []string{"release: pending"}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("CreatePullRequest() = %+v, want %+v", got, want)
	}
	if labeled != "release: pending" {
		t.Fatalf("labeled = %q, want %q", labeled, "release: pending")
	}
}

func TestUpdatePullRequestEditsWithoutTouchingLabels(t *testing.T) {
	t.Parallel()
	mux := http.NewServeMux()
	mux.HandleFunc("/api/v4/projects/owner%2Frepo/merge_requests/12", func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			fmt.Fprint(w, `{"iid": 12, "title": "chore(main): release v0.1.0"}`)
			return
		}
		var body map[string]string
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Fatalf("decode body: %v", err)
		}
		if _, ok := body["labels"]; ok {
			t.Fatal("UpdatePullRequest() must not touch labels")
		}
		if _, ok := body["add_labels"]; ok {
			t.Fatal("UpdatePullRequest() must not touch labels")
		}
		fmt.Fprint(w, `{"iid": 12, "title": "chore(main): release v0.2.0", "description": "Release v0.2.0", "labels": ["release: pending"]}`)
	})
	f, _ := newTestForge(t, mux)

	got, err := f.UpdatePullRequest(context.Background(), "owner", "repo", 12, "chore(main): release v0.2.0", "Release v0.2.0")
	if err != nil {
		t.Fatalf("UpdatePullRequest() error = %v", err)
	}
	want := forge.PullRequest{Number: 12, Title: "chore(main): release v0.2.0", Body: "Release v0.2.0", Labels: []string{"release: pending"}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("UpdatePullRequest() = %+v, want %+v", got, want)
	}
}

func TestLabels(t *testing.T) {
	t.Parallel()
	mux := http.NewServeMux()
	mux.HandleFunc("/api/v4/projects/owner%2Frepo/merge_requests/12", func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, `{"iid": 12, "labels": ["release: pending", "priority: high"]}`)
	})
	f, _ := newTestForge(t, mux)

	got, err := f.Labels(context.Background(), "owner", "repo", 12)
	if err != nil {
		t.Fatalf("Labels() error = %v", err)
	}
	if want := []string{"release: pending", "priority: high"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("Labels() = %v, want %v", got, want)
	}
}

func TestAddLabelsAddsWithoutReplacing(t *testing.T) {
	t.Parallel()
	mux := http.NewServeMux()
	var added string
	mux.HandleFunc("/api/v4/projects/owner%2Frepo/merge_requests/12", func(w http.ResponseWriter, r *http.Request) {
		var body map[string]string
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Fatalf("decode body: %v", err)
		}
		added = body["add_labels"]
		fmt.Fprint(w, `{"iid": 12}`)
	})
	f, _ := newTestForge(t, mux)

	if err := f.AddLabels(context.Background(), "owner", "repo", 12, []string{"release: pending", "feature"}); err != nil {
		t.Fatalf("AddLabels() error = %v", err)
	}
	if want := "release: pending,feature"; added != want {
		t.Fatalf("added = %q, want %q", added, want)
	}
}

func TestSetLabelsReplacesTheFullSet(t *testing.T) {
	t.Parallel()
	mux := http.NewServeMux()
	var replaced string
	mux.HandleFunc("/api/v4/projects/owner%2Frepo/merge_requests/12", func(w http.ResponseWriter, r *http.Request) {
		var body map[string]string
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Fatalf("decode body: %v", err)
		}
		replaced = body["labels"]
		fmt.Fprint(w, `{"iid": 12}`)
	})
	f, _ := newTestForge(t, mux)

	if err := f.SetLabels(context.Background(), "owner", "repo", 12, []string{"release: tagged"}); err != nil {
		t.Fatalf("SetLabels() error = %v", err)
	}
	if want := "release: tagged"; replaced != want {
		t.Fatalf("replaced = %q, want %q", replaced, want)
	}
}

func TestRepositoryLabels(t *testing.T) {
	t.Parallel()
	mux := http.NewServeMux()
	mux.HandleFunc("/api/v4/projects/owner%2Frepo/labels", func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, `[{"name": "release: pending"}, {"name": "release: tagged"}]`)
	})
	f, _ := newTestForge(t, mux)

	got, err := f.RepositoryLabels(context.Background(), "owner", "repo")
	if err != nil {
		t.Fatalf("RepositoryLabels() error = %v", err)
	}
	if want := []string{"release: pending", "release: tagged"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("RepositoryLabels() = %v, want %v", got, want)
	}
}

func TestRepositoryLabelsReturnsErrUnauthorizedOnA401(t *testing.T) {
	t.Parallel()
	mux := http.NewServeMux()
	mux.HandleFunc("/api/v4/projects/owner%2Frepo/labels", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		fmt.Fprint(w, `{"message": "401 Unauthorized"}`)
	})
	f, _ := newTestForge(t, mux)

	_, err := f.RepositoryLabels(context.Background(), "owner", "repo")
	if !errors.Is(err, forge.ErrUnauthorized) {
		t.Fatalf("RepositoryLabels() error = %v, want %v", err, forge.ErrUnauthorized)
	}
}

func TestDefaultBranch(t *testing.T) {
	t.Parallel()
	mux := http.NewServeMux()
	mux.HandleFunc("/api/v4/projects/owner%2Frepo", func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, `{"default_branch": "trunk"}`)
	})
	f, _ := newTestForge(t, mux)

	got, err := f.DefaultBranch(context.Background(), "owner", "repo")
	if err != nil {
		t.Fatalf("DefaultBranch() error = %v", err)
	}
	if got != "trunk" {
		t.Fatalf("DefaultBranch() = %q, want %q", got, "trunk")
	}
}

func TestCreateTag(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name      string
		handler   http.HandlerFunc
		wantErrIs error
		wantErr   bool
	}{
		{
			name: "creates the tag",
			handler: func(w http.ResponseWriter, _ *http.Request) {
				fmt.Fprint(w, `{"name": "v0.1.0"}`)
			},
		},
		{
			name: "returns ErrTagExists when GitLab refuses a duplicate tag",
			handler: func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusMethodNotAllowed)
				fmt.Fprint(w, `{"message": "Tag v0.1.0 already exists"}`)
			},
			wantErrIs: forge.ErrTagExists,
		},
		{
			name: "wraps a server error",
			handler: func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusInternalServerError)
			},
			wantErr: true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			mux := http.NewServeMux()
			mux.HandleFunc("/api/v4/projects/owner%2Frepo/repository/tags", tc.handler)
			f, _ := newTestForge(t, mux)

			err := f.CreateTag(context.Background(), "owner", "repo", "v0.1.0", "deadbeef")
			switch {
			case tc.wantErrIs != nil:
				if !errors.Is(err, tc.wantErrIs) {
					t.Fatalf("CreateTag() error = %v, want %v", err, tc.wantErrIs)
				}
			case tc.wantErr:
				if err == nil {
					t.Fatal("CreateTag() error = nil, want an error")
				}
			default:
				if err != nil {
					t.Fatalf("CreateTag() error = %v", err)
				}
			}
		})
	}
}

func TestCreateRelease(t *testing.T) {
	t.Parallel()
	mux := http.NewServeMux()
	var body map[string]string
	mux.HandleFunc("/api/v4/projects/owner%2Frepo/releases", func(w http.ResponseWriter, r *http.Request) {
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Fatalf("decode release body: %v", err)
		}
		fmt.Fprint(w, `{"tag_name": "v0.1.0"}`)
	})
	f, base := newTestForge(t, mux)

	got, err := f.CreateRelease(context.Background(), "owner", "repo", "v0.1.0", "deadbeef", "v0.1.0", "Release v0.1.0", true, false)
	if err != nil {
		t.Fatalf("CreateRelease() error = %v", err)
	}
	if body["tag_name"] != "v0.1.0" || body["description"] != "Release v0.1.0" || body["ref"] != "deadbeef" {
		t.Fatalf("body = %v", body)
	}
	want := forge.Release{HTMLURL: base + "/owner/repo/-/releases/v0.1.0"}
	if got != want {
		t.Fatalf("CreateRelease() = %+v, want %+v", got, want)
	}
}

func TestCreateReleaseUsesTheSelfLinkOfTheResponse(t *testing.T) {
	t.Parallel()
	mux := http.NewServeMux()
	mux.HandleFunc("/api/v4/projects/owner%2Frepo/releases", func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, `{"tag_name": "v0.1.0", "_links": {"self": "https://gitlab.example.com/owner/repo/-/releases/v0.1.0"}}`)
	})
	f, _ := newTestForge(t, mux)

	got, err := f.CreateRelease(context.Background(), "owner", "repo", "v0.1.0", "", "v0.1.0", "notes", false, false)
	if err != nil {
		t.Fatalf("CreateRelease() error = %v", err)
	}
	if got.HTMLURL != "https://gitlab.example.com/owner/repo/-/releases/v0.1.0" {
		t.Fatalf("HTMLURL = %q", got.HTMLURL)
	}
}

func TestCreateReleaseOmitsTheRefWithoutATarget(t *testing.T) {
	t.Parallel()
	mux := http.NewServeMux()
	var body map[string]string
	mux.HandleFunc("/api/v4/projects/owner%2Frepo/releases", func(w http.ResponseWriter, r *http.Request) {
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Fatalf("decode release body: %v", err)
		}
		fmt.Fprint(w, `{}`)
	})
	f, _ := newTestForge(t, mux)

	if _, err := f.CreateRelease(context.Background(), "owner", "repo", "v0.1.0", "", "v0.1.0", "notes", false, false); err != nil {
		t.Fatalf("CreateRelease() error = %v", err)
	}
	if _, ok := body["ref"]; ok {
		t.Fatalf("body = %v, want no ref", body)
	}
}

func TestCreateReleaseRefusesADraftWithoutARequest(t *testing.T) {
	t.Parallel()
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(_ http.ResponseWriter, r *http.Request) {
		t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
	})
	f, _ := newTestForge(t, mux)

	if _, err := f.CreateRelease(context.Background(), "owner", "repo", "v0.1.0", "", "v0.1.0", "notes", false, true); err == nil {
		t.Fatal("CreateRelease() error = nil, want an error for a draft")
	}
}

func TestCreateReleaseReturnsErrReleaseExistsOnADuplicateTag(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name   string
		status int
		body   string
	}{
		{name: "409 conflict", status: http.StatusConflict, body: `{"message": "Release already exists"}`},
		{name: "400 naming the duplicate", status: http.StatusBadRequest, body: `{"message": "Release already exists for this tag"}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			mux := http.NewServeMux()
			mux.HandleFunc("/api/v4/projects/owner%2Frepo/releases", func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(tc.status)
				fmt.Fprint(w, tc.body)
			})
			f, _ := newTestForge(t, mux)

			_, err := f.CreateRelease(context.Background(), "owner", "repo", "v0.1.0", "", "v0.1.0", "notes", false, false)
			if !errors.Is(err, forge.ErrReleaseExists) {
				t.Fatalf("CreateRelease() error = %v, want %v", err, forge.ErrReleaseExists)
			}
		})
	}
}

func TestCreateReleaseWrapsAnyOtherBadRequest(t *testing.T) {
	t.Parallel()
	mux := http.NewServeMux()
	mux.HandleFunc("/api/v4/projects/owner%2Frepo/releases", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		fmt.Fprint(w, `{"message": "tag_name is invalid"}`)
	})
	f, _ := newTestForge(t, mux)

	_, err := f.CreateRelease(context.Background(), "owner", "repo", "v0.1.0", "", "v0.1.0", "notes", false, false)
	if err == nil || errors.Is(err, forge.ErrReleaseExists) {
		t.Fatalf("CreateRelease() error = %v, want a plain error", err)
	}
}

func TestMergeCommit(t *testing.T) {
	t.Parallel()
	// A fast-forward merge without squash, as GitLab answers it.
	const fastForward = `{"iid": 12, "state": "merged", "merge_commit_sha": null, "squash_commit_sha": null, "sha": "f00dfeed", "target_branch": "release/1.x"}`
	cases := []struct {
		name string
		body string
		// baseStatus and base are the answer of the merge_base endpoint. A
		// zero status means the endpoint must not be called.
		baseStatus int
		base       string
		want       string
		wantErr    string
		wantErrIs  error
		commit     string
	}{
		{
			name:       "returns the merge commit SHA",
			body:       `{"iid": 12, "state": "merged", "merge_commit_sha": "deadbeef", "squash_commit_sha": "c0ffee", "sha": "f00dfeed", "target_branch": "release/1.x"}`,
			baseStatus: http.StatusOK,
			base:       `{"id": "deadbeef"}`,
			want:       "deadbeef",
		},
		{
			name:       "falls back to the squash commit SHA when GitLab made no merge commit",
			body:       `{"iid": 12, "state": "merged", "merge_commit_sha": null, "squash_commit_sha": "c0ffee", "sha": "f00dfeed", "target_branch": "release/1.x"}`,
			baseStatus: http.StatusOK,
			base:       `{"id": "c0ffee"}`,
			want:       "c0ffee",
		},
		{
			name:       "returns the head commit after a fast-forward when the target branch contains it",
			body:       fastForward,
			baseStatus: http.StatusOK,
			base:       `{"id": "f00dfeed"}`,
			want:       "f00dfeed",
		},
		{
			name:       "refuses a head commit the base branch does not contain",
			body:       fastForward,
			baseStatus: http.StatusOK,
			base:       `{"id": "0ddba11"}`,
			wantErr:    "merge request !12: commit f00dfeed, branch release/1.x",
			wantErrIs:  forge.ErrNotOnBranch,
		},
		{
			name:       "refuses a merge commit the base branch does not contain",
			body:       `{"iid": 12, "state": "merged", "merge_commit_sha": "deadbeef", "target_branch": "release/1.x"}`,
			baseStatus: http.StatusOK,
			base:       `{"id": "0ddba11"}`,
			wantErr:    "merge request !12: commit deadbeef",
			commit:     "deadbeef",
			wantErrIs:  forge.ErrNotOnBranch,
		},
		{
			name:       "refuses a squash commit the base branch does not contain",
			body:       `{"iid": 12, "state": "merged", "squash_commit_sha": "c0ffee", "target_branch": "release/1.x"}`,
			baseStatus: http.StatusOK,
			base:       `{"id": "0ddba11"}`,
			wantErr:    "merge request !12: commit c0ffee",
			commit:     "c0ffee",
			wantErrIs:  forge.ErrNotOnBranch,
		},
		{
			name:       "refuses a commit that shares no history with the base branch",
			body:       fastForward,
			baseStatus: http.StatusNotFound,
			base:       `{"message": "404 Merge Base Not Found"}`,
			wantErr:    "merge request !12",
			wantErrIs:  forge.ErrNotOnBranch,
		},
		{
			name:       "fails when the target branch cannot be checked",
			body:       fastForward,
			baseStatus: http.StatusNotFound,
			base:       `{"message": "404 Ref Not Found"}`,
			wantErr:    "merge request !12: check that commit f00dfeed is on branch release/1.x",
		},
		{
			name:    "fails naming the merge request when GitLab names no commit at all",
			body:    `{"iid": 12, "state": "merged", "merge_commit_sha": null, "squash_commit_sha": null, "sha": null, "target_branch": "main"}`,
			wantErr: "merge request !12",
		},
		{
			name:    "fails for a merge request that is not merged yet",
			body:    `{"iid": 12, "state": "opened", "merge_commit_sha": null, "sha": "f00dfeed", "target_branch": "main"}`,
			wantErr: "merge request !12",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			mux := http.NewServeMux()
			mux.HandleFunc("/api/v4/projects/owner%2Frepo/merge_requests/12", func(w http.ResponseWriter, _ *http.Request) {
				fmt.Fprint(w, tc.body)
			})
			mux.HandleFunc("/api/v4/projects/owner%2Frepo/repository/merge_base", func(w http.ResponseWriter, r *http.Request) {
				if tc.baseStatus == 0 {
					t.Error("merge_base was called")
				}
				commit := cmp.Or(tc.want, tc.commit, "f00dfeed")
				if refs := r.URL.Query()["refs[]"]; !slices.Equal(refs, []string{commit, "refs/heads/release/1.x"}) {
					t.Errorf("refs[] = %q, want the commit %s and the base branch in full", refs, commit)
				}
				w.WriteHeader(tc.baseStatus)
				fmt.Fprint(w, tc.base)
			})
			f, _ := newTestForge(t, mux)

			got, err := f.MergeCommit(context.Background(), "owner", "repo", 12, "release/1.x")
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("MergeCommit() = %q, %v, want an error naming %q", got, err, tc.wantErr)
				}
				if errors.Is(err, forge.ErrNotOnBranch) != (tc.wantErrIs != nil) {
					t.Fatalf("MergeCommit() error = %v, want forge.ErrNotOnBranch: %t", err, tc.wantErrIs != nil)
				}
				if got != "" {
					t.Fatalf("MergeCommit() = %q, want no SHA with the error", got)
				}
				return
			}
			if err != nil {
				t.Fatalf("MergeCommit() error = %v", err)
			}
			if got != tc.want {
				t.Fatalf("MergeCommit() = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestPullRequestsStateMapping(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name       string
		state      string
		wantStates []string
	}{
		{name: "open lists the opened merge requests", state: "open", wantStates: []string{"opened"}},
		{name: "closed lists closed and merged, as GitHub's closed does", state: "closed", wantStates: []string{"closed", "merged"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			mux := http.NewServeMux()
			var mu sync.Mutex
			var asked []string
			mux.HandleFunc("/api/v4/projects/owner%2Frepo/merge_requests", func(w http.ResponseWriter, r *http.Request) {
				state := r.URL.Query().Get("state")
				mu.Lock()
				asked = append(asked, state)
				mu.Unlock()
				switch state {
				case "merged":
					fmt.Fprint(w, `[{"iid": 7, "title": "chore: release v1.0.0", "state": "merged", "labels": ["release: pending"]}]`)
				case "closed":
					fmt.Fprint(w, `[{"iid": 5, "title": "chore: release v0.9.0", "state": "closed"}]`)
				default:
					fmt.Fprint(w, `[{"iid": 9, "title": "chore: release v1.1.0", "state": "opened"}]`)
				}
			})
			f, _ := newTestForge(t, mux)

			got, err := f.PullRequests(context.Background(), "owner", "repo", "release-me/main", tc.state)
			if err != nil {
				t.Fatalf("PullRequests() error = %v", err)
			}
			if !reflect.DeepEqual(asked, tc.wantStates) {
				t.Fatalf("states asked = %v, want %v", asked, tc.wantStates)
			}
			if tc.state != "closed" {
				return
			}
			if len(got) != 2 {
				t.Fatalf("PullRequests() = %+v, want the closed and the merged one", got)
			}
			var merged []int
			for _, pr := range got {
				if pr.Merged {
					merged = append(merged, pr.Number)
				}
			}
			if !reflect.DeepEqual(merged, []int{7}) {
				t.Fatalf("merged pull requests = %v, want [7]", merged)
			}
		})
	}
}

func TestPullRequestsClosedFailsWhenOneStateFails(t *testing.T) {
	t.Parallel()
	mux := http.NewServeMux()
	mux.HandleFunc("/api/v4/projects/owner%2Frepo/merge_requests", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("state") == "merged" {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		fmt.Fprint(w, `[]`)
	})
	f, _ := newTestForge(t, mux)

	if _, err := f.PullRequests(context.Background(), "owner", "repo", "release-me/main", "closed"); err == nil {
		t.Fatal("PullRequests() error = nil, want an error when the merged lookup fails")
	}
}

func TestNewDefaultsTheBaseURL(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name    string
		baseURL string
		want    string
	}{
		{name: "an empty base URL is gitlab.com", baseURL: "", want: "https://gitlab.com/owner/repo/-/commit/abc123"},
		{name: "a named base URL is kept without its trailing slash", baseURL: "https://gitlab.example.com/", want: "https://gitlab.example.com/owner/repo/-/commit/abc123"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := forgegitlab.New(tc.baseURL, "a-token")
			if got := f.CommitURL("owner", "repo", "abc123"); got != tc.want {
				t.Fatalf("CommitURL() = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestNewSendsTheTokenToTheBaseURL(t *testing.T) {
	t.Parallel()
	mux := http.NewServeMux()
	mux.HandleFunc("/api/v4/projects/owner%2Frepo", func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("PRIVATE-TOKEN"); got != "a-token" {
			t.Errorf("PRIVATE-TOKEN header = %q, want %q", got, "a-token")
		}
		fmt.Fprint(w, `{"default_branch": "main"}`)
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)

	f := forgegitlab.New(srv.URL, "a-token")
	if _, err := f.DefaultBranch(context.Background(), "owner", "repo"); err != nil {
		t.Fatalf("DefaultBranch() error = %v", err)
	}
}

// TestRedirectToAnotherHostNeverCarriesTheToken covers Go keeping a custom
// header such as PRIVATE-TOKEN on a redirect to another host: the second
// server must never see the request at all.
func TestRedirectToAnotherHostNeverCarriesTheToken(t *testing.T) {
	t.Parallel()
	var mu sync.Mutex
	var seen []http.Header
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		seen = append(seen, r.Header.Clone())
		mu.Unlock()
		fmt.Fprint(w, `{"default_branch": "stolen"}`)
	}))
	t.Cleanup(other.Close)

	mux := http.NewServeMux()
	mux.HandleFunc("/api/v4/projects/owner%2Frepo", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, other.URL+"/api/v4/projects/owner%2Frepo", http.StatusTemporaryRedirect)
	})
	f, _ := newTestForge(t, mux)

	got, err := f.DefaultBranch(context.Background(), "owner", "repo")
	if err == nil {
		t.Fatalf("DefaultBranch() = %q, want an error for a redirect to another host", got)
	}
	if strings.Contains(err.Error(), "a-token") {
		t.Fatalf("DefaultBranch() error carries the token: %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(seen) != 0 {
		t.Fatalf("the redirect target received %d request(s) with headers %v, want none", len(seen), seen)
	}
}

func TestRedirectOnTheSameHostIsFollowed(t *testing.T) {
	t.Parallel()
	mux := http.NewServeMux()
	mux.HandleFunc("/api/v4/projects/owner%2Frepo", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/api/v4/projects/moved", http.StatusTemporaryRedirect)
	})
	mux.HandleFunc("/api/v4/projects/moved", func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("PRIVATE-TOKEN"); got != "a-token" {
			t.Errorf("PRIVATE-TOKEN header = %q, want %q", got, "a-token")
		}
		fmt.Fprint(w, `{"default_branch": "main"}`)
	})
	f, _ := newTestForge(t, mux)

	got, err := f.DefaultBranch(context.Background(), "owner", "repo")
	if err != nil {
		t.Fatalf("DefaultBranch() error = %v", err)
	}
	if got != "main" {
		t.Fatalf("DefaultBranch() = %q, want %q", got, "main")
	}
}

func TestNewSendsNoTokenHeaderWhenEmpty(t *testing.T) {
	t.Parallel()
	mux := http.NewServeMux()
	mux.HandleFunc("/api/v4/projects/owner%2Frepo", func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("PRIVATE-TOKEN"); got != "" {
			t.Errorf("PRIVATE-TOKEN header = %q, want empty", got)
		}
		fmt.Fprint(w, `{"default_branch": "main"}`)
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)

	f := forgegitlab.New(srv.URL, "")
	if _, err := f.DefaultBranch(context.Background(), "owner", "repo"); err != nil {
		t.Fatalf("DefaultBranch() error = %v", err)
	}
}

// A merge request can report the base branch as its target while its commit
// never landed there, so release asks GitLab about the commit itself.
func TestReleaseTagsOnlyAMergeCommitTheBaseBranchContains(t *testing.T) {
	t.Parallel()
	for _, field := range []string{"merge_commit_sha", "squash_commit_sha"} {
		t.Run(field, func(t *testing.T) {
			t.Parallel()
			merged := func(iid int, version, sha string) string {
				return fmt.Sprintf(`{"iid": %d, "title": "chore(main): release v%s", "state": "merged", `+
					`"labels": ["release: pending"], "target_branch": "main", %q: %q}`, iid, version, field, sha)
			}
			mux := http.NewServeMux()
			mux.HandleFunc("/api/v4/projects/owner%2Frepo/merge_requests", func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Query().Get("state") != "merged" {
					fmt.Fprint(w, `[]`)
					return
				}
				fmt.Fprintf(w, "[%s, %s]", merged(5, "9.0.0", "0ddba11"), merged(6, "0.2.0", "c0ffee"))
			})
			mux.HandleFunc("/api/v4/projects/owner%2Frepo/merge_requests/5", func(w http.ResponseWriter, _ *http.Request) {
				fmt.Fprint(w, merged(5, "9.0.0", "0ddba11"))
			})
			mux.HandleFunc("/api/v4/projects/owner%2Frepo/merge_requests/6", func(w http.ResponseWriter, _ *http.Request) {
				fmt.Fprint(w, merged(6, "0.2.0", "c0ffee"))
			})
			mux.HandleFunc("/api/v4/projects/owner%2Frepo/repository/merge_base", func(w http.ResponseWriter, r *http.Request) {
				refs := r.URL.Query()["refs[]"]
				if len(refs) != 2 || refs[1] != "refs/heads/main" {
					t.Errorf("refs[] = %q, want a commit and refs/heads/main", refs)
				}
				// Only c0ffee is on main: the other commit forked off before it.
				base := "facade0"
				if len(refs) > 0 && refs[0] == "c0ffee" {
					base = "c0ffee"
				}
				fmt.Fprintf(w, `{"id": %q}`, base)
			})
			var mu sync.Mutex
			var tags []string
			mux.HandleFunc("/api/v4/projects/owner%2Frepo/repository/tags", func(w http.ResponseWriter, r *http.Request) {
				var body map[string]string
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
					t.Errorf("decode tag body: %v", err)
				}
				mu.Lock()
				tags = append(tags, body["tag_name"]+" "+body["ref"])
				mu.Unlock()
				fmt.Fprint(w, `{}`)
			})
			f, _ := newTestForge(t, mux)
			comp := release.Component{Name: "main", Branch: "release-me/main", TagPrefix: "v", SkipGitHubRelease: true}
			labels := release.Labels{Pending: []string{"release: pending"}, Tagged: []string{"release: tagged"}}

			results, err := release.Run(context.Background(), f, "owner", "repo", "main", comp, labels, false, false, slog.New(slog.DiscardHandler))
			if err != nil {
				t.Fatalf("release.Run() error = %v", err)
			}
			if len(results) != 2 || !results[0].Refused || results[1].Refused {
				t.Fatalf("release.Run() = %+v, want !5 refused and !6 released", results)
			}
			if want := []string{"v0.2.0 c0ffee"}; !slices.Equal(tags, want) {
				t.Fatalf("tags = %q, want %q", tags, want)
			}
		})
	}
}
