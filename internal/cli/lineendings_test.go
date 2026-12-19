// Copyright 2026 Simon Ostendorf
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"io"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ostendorf-cloud/release-me/internal/config"
)

// TestDoPRKeepsTheLineEndingsTheRepositoryStores covers both directions. A
// repository that stores CRLF on purpose keeps CRLF in the release commit, and a
// repository whose attributes or settings check files out with CRLF while it
// stores LF gets LF. The release commit is what the repository stores plus the
// edit of release-me, whatever the working tree looks like.
func TestDoPRKeepsTheLineEndingsTheRepositoryStores(t *testing.T) {
	const changelogLF = "# Changelog\n\n## v0.1.0 (2026-10-01)\n\n- first\n"
	const versionLF = "0.1.0 # release-me: version\n"
	crlf := func(s string) string { return strings.ReplaceAll(s, "\n", "\r\n") }

	cases := []struct {
		name string
		// attributes is the .gitattributes committed first, "" for none.
		attributes string
		// settings are git config pairs set before the run.
		settings [][2]string
		// stored is the content of the two files as the repository stores them.
		changelog, version string
		// wantCRLF is whether the release commit has CRLF endings in both files.
		wantCRLF bool
	}{
		{name: "CRLF blobs without attributes keep CRLF", changelog: crlf(changelogLF), version: crlf(versionLF), wantCRLF: true},
		{
			name:       "LF blobs with eol=crlf attributes stay LF",
			attributes: "*.txt text eol=crlf\n*.md text eol=crlf\n",
			changelog:  changelogLF, version: versionLF,
		},
		{
			name:       "LF blobs with core.eol=crlf stay LF",
			attributes: "*.txt text\n*.md text\n",
			settings:   [][2]string{{"core.eol", "crlf"}},
			changelog:  changelogLF, version: versionLF,
		},
		{
			name:      "LF blobs with core.autocrlf stay LF",
			settings:  [][2]string{{"core.autocrlf", "true"}},
			changelog: changelogLF, version: versionLF,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir, origin := newPRRepo(t)
			writeConfig(t, dir, "files:\n  - path: version.txt\n")
			// The files are committed as written, whatever the machine sets: git for
			// Windows turns core.autocrlf on, which would store the CRLF files as LF.
			runGit(t, dir, "config", "core.autocrlf", "false")
			if tc.attributes != "" {
				writeAndCommit(t, dir, ".gitattributes", tc.attributes, "chore: add the attributes")
			}
			writeAndCommit(t, dir, "CHANGELOG.md", tc.changelog, "chore: initial commit")
			writeAndCommit(t, dir, "version.txt", tc.version, "chore: add the version file")
			tagRepo(t, dir)
			commitEntry(t, dir, "feat: add the widget")
			for _, kv := range tc.settings {
				runGit(t, dir, "config", kv[0], kv[1])
			}

			cfg, err := config.Load(filepath.Join(dir, "release-me.yaml"))
			if err != nil {
				t.Fatalf("config.Load() error = %v", err)
			}
			if err := doPR(t.Context(), dir, cfg, "", newPRFake(origin), discardLogger(), false, io.Discard); err != nil {
				t.Fatalf("doPR() error = %v", err)
			}

			wantVersion := "0.2.0 # release-me: version\n"
			if tc.wantCRLF {
				wantVersion = crlf(wantVersion)
			}
			if got := showBareBranchFile(t, origin, "version.txt"); got != wantVersion {
				t.Errorf("version.txt = %q, want %q", got, wantVersion)
			}
			got := showBareBranchFile(t, origin, "CHANGELOG.md")
			eol := "\n"
			if tc.wantCRLF {
				eol = "\r\n"
			}
			if !strings.Contains(got, "- add the widget") || !strings.HasSuffix(got, "## v0.1.0 (2026-10-01)"+eol+eol+"- first"+eol) {
				t.Fatalf("CHANGELOG.md = %q, want the new section above the stored text", got)
			}
			bareLF := strings.Contains(strings.ReplaceAll(got, "\r\n", ""), "\n")
			if tc.wantCRLF && (bareLF || !strings.Contains(got, "\r\n")) {
				t.Errorf("CHANGELOG.md = %q, want CRLF endings only", got)
			}
			if !tc.wantCRLF && strings.Contains(got, "\r") {
				t.Errorf("CHANGELOG.md = %q, want LF endings only", got)
			}
		})
	}
}
