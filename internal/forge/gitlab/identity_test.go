// Copyright 2026 Simon Ostendorf
// SPDX-License-Identifier: Apache-2.0

package gitlab_test

import (
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/ostendorf-cloud/release-me/internal/forge"
)

func TestIdentityIsTheNameAndCommitEmailOfTheTokensUser(t *testing.T) {
	t.Parallel()
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v4/user", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"id":77,"username":"project_9_bot","name":"release bot","commit_email":"77-project_9_bot@users.noreply.gitlab.example.com","email":"bot@example.com"}`))
	})
	f, _ := newTestForge(t, mux)
	got, err := f.Identity(t.Context())
	if err != nil {
		t.Fatalf("Identity() error = %v", err)
	}
	want := forge.Identity{Name: "release bot", Email: "77-project_9_bot@users.noreply.gitlab.example.com"}
	if got != want {
		t.Fatalf("Identity() = %+v, want %+v", got, want)
	}
}

func TestIdentityFallsBackToTheEmailAndThenTheNoreplyAddress(t *testing.T) {
	t.Parallel()
	for name, body := range map[string]string{
		"email":   `{"id":77,"username":"jdoe","name":"Jane Doe","commit_email":"","email":"jane@example.com"}`,
		"noreply": `{"id":77,"username":"jdoe","name":"Jane Doe"}`,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			mux := http.NewServeMux()
			mux.HandleFunc("GET /api/v4/user", func(w http.ResponseWriter, _ *http.Request) {
				_, _ = w.Write([]byte(body))
			})
			f, base := newTestForge(t, mux)
			got, err := f.Identity(t.Context())
			if err != nil {
				t.Fatalf("Identity() error = %v", err)
			}
			want := "jane@example.com"
			if name == "noreply" {
				want = "77-jdoe@users.noreply." + strings.TrimPrefix(strings.Split(base, ":")[1], "//")
			}
			if got.Email != want || got.Name != "Jane Doe" {
				t.Fatalf("Identity() = %+v, want Jane Doe <%s>", got, want)
			}
		})
	}
}

func TestIdentityReportsRejectedCredentials(t *testing.T) {
	t.Parallel()
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v4/user", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"message":"401 Unauthorized"}`))
	})
	f, _ := newTestForge(t, mux)
	if _, err := f.Identity(t.Context()); !errors.Is(err, forge.ErrUnauthorized) {
		t.Fatalf("Identity() error = %v, want forge.ErrUnauthorized", err)
	}
}
