// Copyright 2026 Simon Ostendorf
// SPDX-License-Identifier: Apache-2.0

package config_test

import (
	"testing"

	"github.com/ostendorf-cloud/release-me/internal/config"
)

func TestLoadReadsReleasePullRequestRebase(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name    string
		content string
		want    bool
	}{
		{name: "left out keeps a branch that is only behind", content: "initial-version: 0.1.0\n", want: false},
		{name: "true rebuilds a branch that is only behind", content: "release-pull-request-rebase: true\n", want: true},
		{name: "false keeps a branch that is only behind", content: "release-pull-request-rebase: false\n", want: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, err := config.Load(writeFile(t, tc.content))
			if err != nil {
				t.Fatalf("Load() error = %v", err)
			}
			if got.ReleasePullRequestRebase != tc.want {
				t.Fatalf("ReleasePullRequestRebase = %v, want %v", got.ReleasePullRequestRebase, tc.want)
			}
		})
	}
	if _, err := config.Load(writeFile(t, "release-pull-request-rebase: sometimes\n")); err == nil {
		t.Fatal("Load() error = nil, want an error for a value that is not a boolean")
	}
}
