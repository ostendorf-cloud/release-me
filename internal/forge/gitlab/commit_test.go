// Copyright 2026 Simon Ostendorf
// SPDX-License-Identifier: Apache-2.0

package gitlab_test

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"strings"
	"testing"

	"github.com/ostendorf-cloud/release-me/internal/forge"
)

// commitCall is the body of one create commit request the fake received.
type commitCall struct {
	Branch        string `json:"branch"`
	StartSHA      string `json:"start_sha"`
	CommitMessage string `json:"commit_message"`
	Actions       []struct {
		Action          string  `json:"action"`
		FilePath        string  `json:"file_path"`
		Content         *string `json:"content"`
		Encoding        string  `json:"encoding"`
		ExecuteFilemode bool    `json:"execute_filemode"`
	} `json:"actions"`
}

// commitFake is a GitLab that answers the calls CommitBranch makes and
// records them in order, as "METHOD escaped-path".
type commitFake struct {
	t *testing.T
	// existing lists the escaped file paths the fake has at the parent.
	existing map[string]bool
	// scratchStatus is the status the scratch branch delete answers.
	scratchStatus int
	// commitStatus is the status the create commit call answers.
	commitStatus int
	calls        []string
	commit       commitCall
}

func (c *commitFake) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	c.calls = append(c.calls, r.Method+" "+r.URL.EscapedPath())
	const files = "/api/v4/projects/owner%2Frepo/repository/files/"
	const branches = "/api/v4/projects/owner%2Frepo/repository/branches/"
	path := r.URL.EscapedPath()
	switch {
	case r.Method == http.MethodGet && strings.HasPrefix(path, files):
		if !c.existing[strings.TrimPrefix(path, files)] {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		fmt.Fprint(w, `{"file_name": "x"}`)
	case r.Method == http.MethodDelete && strings.HasPrefix(path, branches):
		w.WriteHeader(c.scratchStatus)
	case r.Method == http.MethodPost && r.URL.EscapedPath() == "/api/v4/projects/owner%2Frepo/repository/commits":
		if err := json.NewDecoder(r.Body).Decode(&c.commit); err != nil {
			c.t.Errorf("decode commit body: %v", err)
		}
		w.WriteHeader(c.commitStatus)
		if c.commitStatus == http.StatusCreated {
			fmt.Fprint(w, `{"id": "c0ffee"}`)
		}
	default:
		c.t.Errorf("unexpected request %s %s", r.Method, r.URL.EscapedPath())
		w.WriteHeader(http.StatusTeapot)
	}
}

func TestCommitBranchBuildsTheCommitOnAScratchBranch(t *testing.T) {
	t.Parallel()
	fake := &commitFake{
		t:             t,
		existing:      map[string]bool{"CHANGELOG.md": true},
		scratchStatus: http.StatusNoContent,
		commitStatus:  http.StatusCreated,
	}
	mux := http.NewServeMux()
	mux.Handle("/", fake)
	f, _ := newTestForge(t, mux)

	sha, err := f.CommitBranch(context.Background(), "owner", "repo", forge.BranchCommit{
		Branch:  "release-me/main",
		Parent:  "deadbeef",
		Message: "chore(main): release v0.2.0",
		Files: []forge.CommitFile{
			{Path: "CHANGELOG.md", Content: []byte("# Changelog\n")},
			{Path: "scripts/new.sh", Content: []byte("#!/bin/sh\n"), Executable: true},
		},
	})
	if err != nil {
		t.Fatalf("CommitBranch() error = %v", err)
	}
	if sha != "c0ffee" {
		t.Fatalf("CommitBranch() = %q, want %q", sha, "c0ffee")
	}

	wantCalls := []string{
		"GET /api/v4/projects/owner%2Frepo/repository/files/CHANGELOG.md",
		"GET /api/v4/projects/owner%2Frepo/repository/files/scripts%2Fnew.sh",
		"DELETE /api/v4/projects/owner%2Frepo/repository/branches/release-me-scratch%2Frelease-me%2Fmain",
		"POST /api/v4/projects/owner%2Frepo/repository/commits",
	}
	if !reflect.DeepEqual(fake.calls, wantCalls) {
		t.Fatalf("calls = %q, want %q", fake.calls, wantCalls)
	}

	got := fake.commit
	if got.Branch != "release-me-scratch/release-me/main" || got.StartSHA != "deadbeef" || got.CommitMessage != "chore(main): release v0.2.0" {
		t.Fatalf("commit = %+v", got)
	}
	if len(got.Actions) != 3 {
		t.Fatalf("actions = %+v, want update, create and chmod", got.Actions)
	}
	if a := got.Actions[0]; a.Action != "update" || a.FilePath != "CHANGELOG.md" || a.Encoding != "base64" || a.ExecuteFilemode ||
		a.Content == nil || *a.Content != base64.StdEncoding.EncodeToString([]byte("# Changelog\n")) {
		t.Fatalf("action 0 = %+v", a)
	}
	// GitLab reads execute_filemode only for a chmod action, so the create
	// itself must not carry it and a chmod must follow.
	if a := got.Actions[1]; a.Action != "create" || a.FilePath != "scripts/new.sh" || a.ExecuteFilemode {
		t.Fatalf("action 1 = %+v, want a create without execute_filemode", a)
	}
	if a := got.Actions[2]; a.Action != "chmod" || a.FilePath != "scripts/new.sh" || !a.ExecuteFilemode || a.Content != nil {
		t.Fatalf("action 2 = %+v, want a chmod with execute_filemode and no content", a)
	}
}

func TestCommitBranchNeverTouchesTheTargetBranch(t *testing.T) {
	t.Parallel()
	fake := &commitFake{t: t, existing: map[string]bool{}, scratchStatus: http.StatusNotFound, commitStatus: http.StatusCreated}
	mux := http.NewServeMux()
	mux.Handle("/", fake)
	f, _ := newTestForge(t, mux)

	_, err := f.CommitBranch(context.Background(), "owner", "repo", forge.BranchCommit{
		Branch: "release-me/main", Parent: "deadbeef", Message: "m", Files: []forge.CommitFile{{Path: "VERSION", Content: []byte("1\n")}},
	})
	if err != nil {
		t.Fatalf("CommitBranch() error = %v, want a missing scratch branch to be fine", err)
	}
	for _, call := range fake.calls {
		if call == "DELETE /api/v4/projects/owner%2Frepo/repository/branches/release-me%2Fmain" {
			t.Fatalf("calls = %q, the target branch was deleted", fake.calls)
		}
	}
	if fake.commit.Branch == "release-me/main" {
		t.Fatalf("commit went onto the target branch")
	}
}

func TestCommitBranchFailures(t *testing.T) {
	t.Parallel()
	files := []forge.CommitFile{{Path: "VERSION", Content: []byte("1\n")}}
	cases := []struct {
		name          string
		files         []forge.CommitFile
		scratchStatus int
		commitStatus  int
		wantCalls     int
	}{
		{name: "no file change", files: nil, scratchStatus: http.StatusNoContent, commitStatus: http.StatusCreated, wantCalls: 0},
		{name: "scratch branch delete refused", files: files, scratchStatus: http.StatusForbidden, commitStatus: http.StatusCreated, wantCalls: 2},
		{name: "commit refused", files: files, scratchStatus: http.StatusNoContent, commitStatus: http.StatusBadRequest, wantCalls: 3},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			fake := &commitFake{t: t, existing: map[string]bool{}, scratchStatus: tc.scratchStatus, commitStatus: tc.commitStatus}
			mux := http.NewServeMux()
			mux.Handle("/", fake)
			f, _ := newTestForge(t, mux)

			sha, err := f.CommitBranch(context.Background(), "owner", "repo", forge.BranchCommit{
				Branch: "release-me/main", Parent: "deadbeef", Message: "m", Files: tc.files,
			})
			if err == nil {
				t.Fatalf("CommitBranch() = %q, nil, want an error", sha)
			}
			if len(fake.calls) != tc.wantCalls {
				t.Fatalf("calls = %q, want %d", fake.calls, tc.wantCalls)
			}
		})
	}
}

func TestCommitSignature(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name    string
		status  int
		body    string
		want    forge.Signature
		wantErr bool
	}{
		{
			name:   "verified signature",
			status: http.StatusOK,
			body:   `{"signature_type": "PGP", "verification_status": "verified"}`,
			want:   forge.Signature{Verified: true, Reason: "verified"},
		},
		{
			name:   "signature GitLab cannot verify",
			status: http.StatusOK,
			body:   `{"signature_type": "PGP", "verification_status": "unverified_key"}`,
			want:   forge.Signature{Reason: "unverified_key"},
		},
		{
			name:   "no signature at all",
			status: http.StatusNotFound,
			body:   `{"message": "404 GPG Signature Not Found"}`,
			want:   forge.Signature{Reason: "unsigned"},
		},
		{name: "server error", status: http.StatusInternalServerError, wantErr: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			mux := http.NewServeMux()
			mux.HandleFunc("/api/v4/projects/owner%2Frepo/repository/commits/c0ffee/signature", func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(tc.status)
				fmt.Fprint(w, tc.body)
			})
			f, _ := newTestForge(t, mux)

			got, err := f.CommitSignature(context.Background(), "owner", "repo", "c0ffee")
			if tc.wantErr {
				if err == nil {
					t.Fatal("CommitSignature() error = nil, want an error")
				}
				return
			}
			if err != nil {
				t.Fatalf("CommitSignature() error = %v", err)
			}
			if got != tc.want {
				t.Fatalf("CommitSignature() = %+v, want %+v", got, tc.want)
			}
		})
	}
}

func TestGenerateReleaseNotes(t *testing.T) {
	t.Parallel()
	mux := http.NewServeMux()
	mux.HandleFunc("/api/v4/projects/owner%2Frepo/repository/tags/v0.1.0", func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, `{"name": "v0.1.0", "commit": {"id": "aaaa1111"}}`)
	})
	var query map[string][]string
	mux.HandleFunc("/api/v4/projects/owner%2Frepo/repository/changelog", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Errorf("method = %s, want GET: the call must not store a changelog", r.Method)
		}
		query = r.URL.Query()
		fmt.Fprint(w, `{"notes": "## 0.2.0 (2026-12-04)\n\n### Added (1 change)\n"}`)
	})
	f, _ := newTestForge(t, mux)

	got, err := f.GenerateReleaseNotes(context.Background(), "owner", "repo", "v0.2.0", "v0.1.0", "bbbb2222")
	if err != nil {
		t.Fatalf("GenerateReleaseNotes() error = %v", err)
	}
	if want := "## 0.2.0 (2026-12-04)\n\n### Added (1 change)\n"; got != want {
		t.Fatalf("GenerateReleaseNotes() = %q, want %q", got, want)
	}
	want := map[string][]string{"version": {"0.2.0"}, "from": {"aaaa1111"}, "to": {"bbbb2222"}}
	if !reflect.DeepEqual(query, want) {
		t.Fatalf("query = %v, want %v", query, want)
	}
}

func TestGenerateReleaseNotesWithoutAPreviousTagSendsNoFrom(t *testing.T) {
	t.Parallel()
	mux := http.NewServeMux()
	var query map[string][]string
	mux.HandleFunc("/api/v4/projects/owner%2Frepo/repository/changelog", func(w http.ResponseWriter, r *http.Request) {
		query = r.URL.Query()
		fmt.Fprint(w, `{"notes": "notes"}`)
	})
	f, _ := newTestForge(t, mux)

	if _, err := f.GenerateReleaseNotes(context.Background(), "owner", "repo", "1.0.0", "", "bbbb2222"); err != nil {
		t.Fatalf("GenerateReleaseNotes() error = %v", err)
	}
	if _, ok := query["from"]; ok {
		t.Fatalf("query = %v, want no from", query)
	}
	if query["version"][0] != "1.0.0" {
		t.Fatalf("version = %v, want 1.0.0", query["version"])
	}
}

func TestGenerateReleaseNotesSendsASemanticVersion(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		tag  string
		want string
	}{
		{name: "a bare version is kept", tag: "1.2.3", want: "1.2.3"},
		{name: "a leading v is dropped", tag: "v1.2.3", want: "1.2.3"},
		{name: "a component prefix is dropped", tag: "app-v1.2.3", want: "1.2.3"},
		{name: "a component prefix with a path separator is dropped", tag: "services/api-v10.20.30", want: "10.20.30"},
		{name: "a pre-release suffix is kept", tag: "app-v1.2.3-rc.1", want: "1.2.3-rc.1"},
		{name: "a build suffix is kept", tag: "v1.2.3+build.5", want: "1.2.3+build.5"},
		{name: "a tag without a version loses only a leading v", tag: "vnext", want: "next"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			mux := http.NewServeMux()
			var version string
			mux.HandleFunc("/api/v4/projects/owner%2Frepo/repository/changelog", func(w http.ResponseWriter, r *http.Request) {
				version = r.URL.Query().Get("version")
				fmt.Fprint(w, `{"notes": "notes"}`)
			})
			f, _ := newTestForge(t, mux)

			if _, err := f.GenerateReleaseNotes(context.Background(), "owner", "repo", tc.tag, "", "bbbb2222"); err != nil {
				t.Fatalf("GenerateReleaseNotes() error = %v", err)
			}
			if version != tc.want {
				t.Fatalf("version for tag %q = %q, want %q", tc.tag, version, tc.want)
			}
		})
	}
}

func TestGenerateReleaseNotesFailures(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name         string
		tagStatus    int
		changeStatus int
	}{
		{name: "previous tag missing", tagStatus: http.StatusNotFound, changeStatus: http.StatusOK},
		{name: "changelog API refuses the version", tagStatus: http.StatusOK, changeStatus: http.StatusBadRequest},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			mux := http.NewServeMux()
			mux.HandleFunc("/api/v4/projects/owner%2Frepo/repository/tags/v0.1.0", func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(tc.tagStatus)
				fmt.Fprint(w, `{"commit": {"id": "aaaa1111"}}`)
			})
			mux.HandleFunc("/api/v4/projects/owner%2Frepo/repository/changelog", func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(tc.changeStatus)
				fmt.Fprint(w, `{"notes": "n"}`)
			})
			f, _ := newTestForge(t, mux)

			if _, err := f.GenerateReleaseNotes(context.Background(), "owner", "repo", "v0.2.0", "v0.1.0", "bbbb2222"); err == nil {
				t.Fatal("GenerateReleaseNotes() error = nil, want an error")
			}
		})
	}
}

func TestCreateCommentPostsANoteOnTheMergeRequest(t *testing.T) {
	t.Parallel()
	mux := http.NewServeMux()
	var body map[string]string
	mux.HandleFunc("/api/v4/projects/owner%2Frepo/merge_requests/12/notes", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			t.Errorf("method = %s, want POST", r.Method)
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("decode body: %v", err)
		}
		w.WriteHeader(http.StatusCreated)
		fmt.Fprint(w, `{"id": 1}`)
	})
	f, _ := newTestForge(t, mux)

	if err := f.CreateComment(context.Background(), "owner", "repo", 12, "released as v0.2.0"); err != nil {
		t.Fatalf("CreateComment() error = %v", err)
	}
	if body["body"] != "released as v0.2.0" {
		t.Fatalf("body = %v", body)
	}
}

func TestCreateCommentWrapsAnError(t *testing.T) {
	t.Parallel()
	mux := http.NewServeMux()
	mux.HandleFunc("/api/v4/projects/owner%2Frepo/merge_requests/12/notes", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusForbidden)
	})
	f, _ := newTestForge(t, mux)

	err := f.CreateComment(context.Background(), "owner", "repo", 12, "x")
	if err == nil || errors.Is(err, forge.ErrNotFound) {
		t.Fatalf("CreateComment() error = %v, want a plain error", err)
	}
}
