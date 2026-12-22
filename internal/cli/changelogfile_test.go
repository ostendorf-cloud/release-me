// Copyright 2026 Simon Ostendorf
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"bytes"
	"io"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ostendorf-cloud/release-me/internal/config"
	"github.com/ostendorf-cloud/release-me/internal/forge"
	"github.com/ostendorf-cloud/release-me/internal/forge/forgetest"
)

const (
	markerSuffix = " // release-me: version\n"
	markedLine   = "Current version: 0.1.0" + markerSuffix
	olderSection = "## v0.1.0 (2026-10-01)\n\n- older entries\n"
	// footerChangelog carries its version marker below every section,
	// headerChangelog above the first one.
	footerChangelog = "# Changelog\n\n" + olderSection + "\n" + markedLine
	headerChangelog = "# Changelog\n\n" + markedLine + "\n" + olderSection
)

// openChangelogPR runs pr once on the configuration in dir and reports its
// pull request as open, so that a later run compares against it.
func openChangelogPR(t *testing.T, dir, origin string) (config.Config, *forgetest.Fake) {
	t.Helper()
	cfg, err := config.Load(filepath.Join(dir, "release-me.yaml"))
	if err != nil {
		t.Fatalf("config.Load() error = %v", err)
	}
	f := newPRFake(origin)
	if err := doPR(t.Context(), dir, cfg, "", f, discardLogger(), false, io.Discard); err != nil {
		t.Fatalf("doPR() error = %v", err)
	}
	created := f.CreatedPullRequests[0]
	f.ListResponses = []forgetest.ListResponse{{Head: mainBranch, State: "open", PullRequests: []forge.PullRequest{
		{Number: 1, Title: created.Title, Body: created.Body, HeadSHA: bareBranchSHA(t, origin)},
	}}}
	return cfg, f
}

// assertUpToDate runs pr again and fails unless it commits nothing.
func assertUpToDate(t *testing.T, dir string, cfg config.Config, f *forgetest.Fake) {
	t.Helper()
	commits := len(f.CommitBranchCalls)
	var out bytes.Buffer
	if err := doPR(t.Context(), dir, cfg, "", f, discardLogger(), false, &out); err != nil {
		t.Fatalf("doPR() second run error = %v", err)
	}
	if !strings.Contains(out.String(), "release pull request up to date") || len(f.CommitBranchCalls) != commits {
		t.Errorf("stdout = %q with %d more commits, want the pull request up to date",
			out.String(), len(f.CommitBranchCalls)-commits)
	}
}

func TestDoPRWritesBothEditsToAChangelogListedUnderFiles(t *testing.T) {
	const own = "files:\n  - path: CHANGELOG.md\n"
	const twoComponents = "components:\n  api:\n    path: api\n  web:\n    path: web\n"
	for _, tc := range []struct {
		name string
		// configYAML is release-me.yaml.
		configYAML string
		// path is the changelog as stored, content what it holds.
		path, content string
		// link and target commit a symlink, "" for none.
		link, target string
		// tags are set before the changes, "v0.1.0" when empty.
		tags []string
		// section is the version of the new section, marked the one the
		// marker line moves to.
		section, marked string
	}{
		{name: "marker in a footer", configYAML: own, path: "CHANGELOG.md", content: footerChangelog, section: "0.2.0", marked: "0.2.0"},
		{name: "marker above the first section", configYAML: own, path: "CHANGELOG.md", content: headerChangelog, section: "0.2.0", marked: "0.2.0"},
		{
			name: "CRLF", configYAML: own, path: "CHANGELOG.md", content: strings.ReplaceAll(footerChangelog, "\n", "\r\n"),
			section: "0.2.0", marked: "0.2.0",
		},
		{
			name: "listed through a link", configYAML: "files:\n  - path: LINK.md\n", path: "CHANGELOG.md", content: footerChangelog,
			link: "LINK.md", target: "CHANGELOG.md", section: "0.2.0", marked: "0.2.0",
		},
		{
			name: "changelog is a link", configYAML: "files:\n  - path: HISTORY.md\n", path: "HISTORY.md", content: footerChangelog,
			link: "CHANGELOG.md", target: "HISTORY.md", section: "0.2.0", marked: "0.2.0",
		},
		{
			name:       "locked versions",
			configYAML: "versioning: locked\n" + twoComponents + "    files:\n      - path: web/CHANGELOG.md\n",
			path:       "web/CHANGELOG.md", content: footerChangelog, tags: []string{"api/v0.1.0", "web/v0.1.0"},
			section: "0.2.0", marked: "0.2.0",
		},
		{
			name: "shared, other component's changelog",
			configYAML: "release-pull-request: shared\ncomponents:\n" +
				"  api:\n    path: api\n    files:\n      - path: web/CHANGELOG.md\n  web:\n    path: web\n",
			path: "web/CHANGELOG.md", content: footerChangelog, tags: []string{"api/v0.1.0", "web/v0.1.0"},
			section: "0.2.0", marked: "0.1.1",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir, origin := newPRRepo(t)
			writeConfig(t, dir, tc.configYAML)
			writeFiles(t, dir, "chore: scaffold", map[string]string{
				tc.path: tc.content, "api/main.go": "package api\n", "web/index.html": "<html></html>\n",
			})
			if tc.link != "" {
				commitLink(t, dir, tc.link, tc.target)
			}
			tags := tc.tags
			if len(tags) == 0 {
				tags = []string{"v0.1.0"}
			}
			for _, tag := range tags {
				runGit(t, dir, "tag", tag)
			}
			writeFiles(t, dir, "fix: handle the empty request", map[string]string{"api/endpoint.go": "package api\n"})
			writeFiles(t, dir, "feat: add the widget", map[string]string{"web/widget.html": "<p></p>\n"})

			cfg, f := openChangelogPR(t, dir, origin)

			got := showBareBranchFile(t, origin, tc.path)
			if strings.Contains(tc.content, "\r\n") {
				if !isCRLF(got) {
					t.Errorf("%s = %q, want every line ending CRLF", tc.path, got)
				}
				got = strings.ReplaceAll(got, "\r\n", "\n")
			}
			for _, want := range []string{
				"v" + tc.section, "- add the widget", olderSection, "Current version: " + tc.marked + markerSuffix,
			} {
				if !strings.Contains(got, want) {
					t.Errorf("%s = %q, want it to contain %q", tc.path, got, want)
				}
			}
			if strings.Contains(got, markedLine) {
				t.Errorf("%s = %q, want the old version gone from the marker line", tc.path, got)
			}
			var entries int
			for _, file := range f.CommitBranchCalls[0].Commit.Files {
				if file.Path == tc.path {
					entries++
				}
			}
			if entries != 1 {
				t.Errorf("files = %+v, want %s once", f.CommitBranchCalls[0].Commit.Files, tc.path)
			}
			assertUpToDate(t, dir, cfg, f)
		})
	}
}

func TestDoPRCommitsAVersionChangeBelowTheTopSection(t *testing.T) {
	dir, origin := newPRRepo(t)
	// api writes no changelog of its own, so only web's footer can tell that
	// its version moved.
	writeConfig(t, dir, "release-pull-request: shared\ncomponents:\n"+
		"  api:\n    path: api\n    skip-changelog: true\n    files:\n      - path: web/CHANGELOG.md\n  web:\n    path: web\n")
	writeFiles(t, dir, "chore: scaffold", map[string]string{
		"web/CHANGELOG.md": footerChangelog, "api/main.go": "package api\n", "web/index.html": "<html></html>\n",
	})
	runGit(t, dir, "tag", "api/v0.1.0")
	runGit(t, dir, "tag", "web/v0.1.0")
	writeFiles(t, dir, "fix: handle the empty request", map[string]string{"api/endpoint.go": "package api\n"})
	writeFiles(t, dir, "feat: add the widget", map[string]string{"web/widget.html": "<p></p>\n"})

	cfg, f := openChangelogPR(t, dir, origin)
	if got := showBareBranchFile(t, origin, "web/CHANGELOG.md"); !strings.Contains(got, "Current version: 0.1.1"+markerSuffix) {
		t.Fatalf("web/CHANGELOG.md = %q, want the footer at 0.1.1", got)
	}

	writeFiles(t, dir, "feat: add the endpoint", map[string]string{"api/list.go": "package api\n"})
	if err := doPR(t.Context(), dir, cfg, "", f, discardLogger(), false, io.Discard); err != nil {
		t.Fatalf("doPR() second run error = %v", err)
	}
	if got := showBareBranchFile(t, origin, "web/CHANGELOG.md"); !strings.Contains(got, "Current version: 0.2.0"+markerSuffix) {
		t.Errorf("web/CHANGELOG.md = %q, want the footer at 0.2.0", got)
	}
}

func TestDoPROnlyUpdatesTheVersionOfASkippedChangelogListedUnderFiles(t *testing.T) {
	dir, origin := newPRRepo(t)
	writeConfig(t, dir, "skip-changelog: true\nfiles:\n  - path: CHANGELOG.md\n")
	writeAndCommit(t, dir, "CHANGELOG.md", footerChangelog, "chore: initial commit")
	tagRepo(t, dir)
	commitEntry(t, dir, "feat: add the widget")

	cfg, f := openChangelogPR(t, dir, origin)

	want := strings.Replace(footerChangelog, markedLine, "Current version: 0.2.0"+markerSuffix, 1)
	if got := showBareBranchFile(t, origin, "CHANGELOG.md"); got != want {
		t.Errorf("CHANGELOG.md = %q, want %q", got, want)
	}
	assertUpToDate(t, dir, cfg, f)
}
