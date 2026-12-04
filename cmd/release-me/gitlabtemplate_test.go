// Copyright 2026 Simon Ostendorf
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"os"
	"strings"
	"testing"

	"github.com/ostendorf-cloud/release-me/internal/config"
	"github.com/ostendorf-cloud/release-me/internal/updater"
)

// TestGitLabTemplateVersionIsBumpedWithEveryRelease covers the template's
// self pinning: the include URL names a tag, and the binary the job
// downloads must be that tag's release, which holds only while the release
// bumps RELEASE_ME_VERSION in ci/gitlab-ci.yaml together with VERSION.
func TestGitLabTemplateVersionIsBumpedWithEveryRelease(t *testing.T) {
	t.Parallel()
	template, err := os.ReadFile("../../ci/gitlab-ci.yaml")
	if err != nil {
		t.Fatalf("read the template: %v", err)
	}
	versionFile, err := os.ReadFile("../../VERSION")
	if err != nil {
		t.Fatalf("read VERSION: %v", err)
	}
	cfg, err := config.Load("../../release-me.yaml")
	if err != nil {
		t.Fatalf("config.Load() error = %v", err)
	}

	listed := false
	for _, f := range cfg.Files {
		if f.Path == "ci/gitlab-ci.yaml" {
			listed = true
		}
	}
	if !listed {
		t.Fatal("release-me.yaml does not list ci/gitlab-ci.yaml under files, so a release leaves its version behind")
	}

	updated, err := updater.UpdateMarker(string(template), "9.8.7")
	if err != nil {
		t.Fatalf("UpdateMarker() error = %v", err)
	}
	if !strings.Contains(updated, "RELEASE_ME_VERSION: \"9.8.7\"") {
		t.Fatalf("the marker does not bump RELEASE_ME_VERSION:\n%s", updated)
	}

	current := strings.Fields(string(versionFile))[0]
	if !strings.Contains(string(template), "RELEASE_ME_VERSION: \""+current+"\"") {
		t.Fatalf("the template's RELEASE_ME_VERSION is not the VERSION file's %q", current)
	}
}
