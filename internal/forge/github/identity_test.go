// Copyright 2026 Simon Ostendorf
// SPDX-License-Identifier: Apache-2.0

package github_test

import (
	"errors"
	"net/http"
	"testing"

	"github.com/ostendorf-cloud/release-me/internal/forge"
)

func TestIdentityOfAUserToken(t *testing.T) {
	t.Parallel()
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v3/user", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"login":"jdoe","id":4711,"name":"Jane Doe"}`))
	})
	got, err := newTestForge(t, mux).Identity(t.Context())
	if err != nil {
		t.Fatalf("Identity() error = %v", err)
	}
	want := forge.Identity{Name: "Jane Doe", Email: "4711+jdoe@users.noreply.github.com"}
	if got != want {
		t.Fatalf("Identity() = %+v, want %+v", got, want)
	}
}

func TestIdentityOfAUserWithoutADisplayNameIsTheLogin(t *testing.T) {
	t.Parallel()
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v3/user", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"login":"jdoe","id":4711,"name":null}`))
	})
	got, err := newTestForge(t, mux).Identity(t.Context())
	if err != nil {
		t.Fatalf("Identity() error = %v", err)
	}
	if got.Name != "jdoe" {
		t.Fatalf("Identity().Name = %q, want the login", got.Name)
	}
}

// An App installation token cannot read the user: GitHub answers 403. The
// GraphQL viewer names the bot, and the bot's id comes from its user page.
func TestIdentityOfAnAppInstallationToken(t *testing.T) {
	t.Parallel()
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v3/user", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte(`{"message":"Resource not accessible by integration"}`))
	})
	mux.HandleFunc("POST /api/graphql", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"data":{"viewer":{"login":"release-me-app[bot]"}}}`))
	})
	mux.HandleFunc("GET /api/v3/users/{login}", func(w http.ResponseWriter, r *http.Request) {
		if r.PathValue("login") != "release-me-app[bot]" {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte(`{"login":"release-me-app[bot]","id":123456,"type":"Bot"}`))
	})
	got, err := newTestForge(t, mux).Identity(t.Context())
	if err != nil {
		t.Fatalf("Identity() error = %v", err)
	}
	want := forge.Identity{Name: "release-me-app[bot]", Email: "123456+release-me-app[bot]@users.noreply.github.com"}
	if got != want {
		t.Fatalf("Identity() = %+v, want %+v", got, want)
	}
}

func TestIdentityRefusesAViewerAnswerWithoutALogin(t *testing.T) {
	t.Parallel()
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v3/user", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusForbidden)
	})
	mux.HandleFunc("POST /api/graphql", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"errors":[{"message":"nope"}]}`))
	})
	if _, err := newTestForge(t, mux).Identity(t.Context()); err == nil {
		t.Fatal("Identity() succeeded without a viewer login")
	}
}

func TestIdentityReportsRejectedCredentials(t *testing.T) {
	t.Parallel()
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v3/user", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"message":"Bad credentials"}`))
	})
	_, err := newTestForge(t, mux).Identity(t.Context())
	if !errors.Is(err, forge.ErrUnauthorized) {
		t.Fatalf("Identity() error = %v, want forge.ErrUnauthorized", err)
	}
}
