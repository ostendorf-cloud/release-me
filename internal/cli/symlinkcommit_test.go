// Copyright 2026 Simon Ostendorf
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"bytes"
	"io"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ostendorf-cloud/release-me/internal/config"
	"github.com/ostendorf-cloud/release-me/internal/forge"
	"github.com/ostendorf-cloud/release-me/internal/forge/forgetest"
)

func TestAPIReleaseCommitPreservesTrackedSymlinks(t *testing.T) {
	for _, tc := range []struct {
		name, target                       string
		executable, symlinkedTemp, wantErr bool
	}{
		{name: "relative tracked version target", target: "internal/VERSION"},
		{name: "executable tracked target", target: "internal/VERSION", executable: true},
		{name: "target outside the repository", target: "../outside-version", wantErr: true},
		{name: "relative tracked target under symlinked temp root", target: "internal/VERSION", symlinkedTemp: true},
		{name: "executable target under symlinked temp root", target: "internal/VERSION", executable: true, symlinkedTemp: true},
		{name: "escaping target under symlinked temp root", target: "../outside-version", symlinkedTemp: true, wantErr: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.symlinkedTemp {
				serial(t)
				tempRoot := t.TempDir()
				link := filepath.Join(t.TempDir(), "temp-root")
				if err := os.Symlink(tempRoot, link); err != nil {
					t.Fatal(err)
				}
				t.Setenv("TMPDIR", link)
			}
			dir, remote := newPRRepo(t)
			// Git for Windows turns symlinks on in its system config, which
			// TestMain hides, so the repository turns them on itself.
			runGit(t, dir, "config", "core.symlinks", "true")
			content := "VERSION=0.0.1 # release-me: version\n"
			if tc.wantErr {
				if err := os.WriteFile(filepath.Join(dir, tc.target), []byte(content), 0o644); err != nil {
					t.Fatal(err)
				}
			} else {
				if err := os.MkdirAll(filepath.Join(dir, "internal"), 0o755); err != nil {
					t.Fatal(err)
				}
				writeAndCommit(t, dir, tc.target, content, "chore: add version")
				if tc.executable {
					runGit(t, dir, "update-index", "--chmod=+x", tc.target)
					runGit(t, dir, "commit", "-qm", "chore: make executable")
				}
			}
			if err := os.Symlink(tc.target, filepath.Join(dir, "VERSION")); err != nil {
				t.Fatal(err)
			}
			runGit(t, dir, "add", "VERSION")
			runGit(t, dir, "commit", "-qm", "feat: add version link")
			f := newPRFake(remote)
			cfg := config.Default()
			cfg.Files = []config.File{{Path: "VERSION", Updater: "marker"}}
			var out bytes.Buffer
			err := doPR(t.Context(), dir, cfg, "", f, discardLogger(), false, &out)
			if tc.wantErr {
				if err == nil {
					t.Fatal("escaping symlink accepted")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got := gitOut(t, remote, "ls-tree", mainBranch, "--", "VERSION"); !strings.HasPrefix(got, "120000 ") {
				t.Fatalf("link replaced: %s", got)
			}
			if got := showBareBranchFile(t, remote, "VERSION"); got != tc.target {
				t.Fatalf("link = %q", got)
			}
			if got := showBareBranchFile(t, remote, tc.target); got != "VERSION=0.1.0 # release-me: version\n" {
				t.Fatalf("target = %q", got)
			}
			mode := "100644 "
			if tc.executable {
				mode = "100755 "
			}
			if got := gitOut(t, remote, "ls-tree", mainBranch, "--", tc.target); !strings.HasPrefix(got, mode) {
				t.Fatalf("target mode: %s", got)
			}
		})
	}
}

// TestAPIReleaseCommitWritesASymlinkAndItsTargetOnce covers both listed
// under files: they resolve to one path, which must reach the tree once.
func TestAPIReleaseCommitWritesASymlinkAndItsTargetOnce(t *testing.T) {
	dir, remote := newPRRepo(t)
	runGit(t, dir, "config", "core.symlinks", "true")
	if err := os.MkdirAll(filepath.Join(dir, "internal"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeAndCommit(t, dir, "internal/VERSION", "VERSION=0.0.1 # release-me: version\n", "chore: add version")
	if err := os.Symlink("internal/VERSION", filepath.Join(dir, "VERSION")); err != nil {
		t.Fatal(err)
	}
	runGit(t, dir, "add", "VERSION")
	runGit(t, dir, "commit", "-qm", "feat: add version link")
	f := newPRFake(remote)
	cfg := config.Default()
	cfg.Files = []config.File{{Path: "VERSION", Updater: "marker"}, {Path: "internal/VERSION", Updater: "marker"}}

	var stdout bytes.Buffer
	if err := doPR(t.Context(), dir, cfg, "", f, discardLogger(), false, &stdout); err != nil {
		t.Fatalf("doPR() error = %v", err)
	}

	var targets int
	for _, file := range f.CommitBranchCalls[0].Commit.Files {
		if file.Path == "internal/VERSION" {
			targets++
		}
	}
	if targets != 1 {
		t.Fatalf("files = %+v, want internal/VERSION once", f.CommitBranchCalls[0].Commit.Files)
	}
}

// commitLink commits a symlink at path without os.Symlink and checks it out
// as core.symlinks says: false leaves a plain file holding the target.
func commitLink(t *testing.T, dir, path, target string) {
	t.Helper()
	blob := filepath.Join(t.TempDir(), "link")
	if err := os.WriteFile(blob, []byte(target), 0o644); err != nil {
		t.Fatal(err)
	}
	sha := gitOut(t, dir, "hash-object", "-w", "--no-filters", blob)
	// A path already in the checkout gives way to the link.
	if err := os.RemoveAll(filepath.Join(dir, path)); err != nil {
		t.Fatal(err)
	}
	runGit(t, dir, "rm", "-rq", "--cached", "--ignore-unmatch", path)
	runGit(t, dir, "update-index", "--add", "--cacheinfo", "120000,"+sha+","+path)
	runGit(t, dir, "commit", "-qm", "feat: add link "+path)
	runGit(t, dir, "checkout", "--", path)
}

// eachSymlinkSetting runs test with core.symlinks true and false.
func eachSymlinkSetting(t *testing.T, test func(t *testing.T, symlinks string)) {
	t.Helper()
	for _, symlinks := range []string{"true", "false"} {
		t.Run("core.symlinks="+symlinks, func(t *testing.T) { test(t, symlinks) })
	}
}

func TestReleaseCommitFollowsLinkedReleaseFiles(t *testing.T) {
	const versionFile, bumped = "VERSION=0.0.1 # release-me: version\n", "VERSION=0.1.0 # release-me: version\n"
	for _, tc := range []struct {
		name, listed, updater, target, content, want string
		links                                        [][2]string
		executable                                   bool
	}{
		{
			name: "marker updater", listed: "VERSION", updater: "marker", links: [][2]string{{"VERSION", "internal/VERSION"}},
			target: "internal/VERSION", content: versionFile, want: bumped,
		},
		{
			name: "plain updater", listed: "VERSION", updater: "plain", links: [][2]string{{"VERSION", "internal/VERSION"}},
			target: "internal/VERSION", content: "0.0.1\n", want: "0.1.0\n",
		},
		{
			name: "changelog", listed: "CHANGELOG.md", links: [][2]string{{"CHANGELOG.md", "internal/CHANGELOG.md"}},
			target: "internal/CHANGELOG.md", content: "# Changelog\n\nolder entries\n", want: "older entries",
		},
		{
			name: "executable target", listed: "VERSION", updater: "marker", links: [][2]string{{"VERSION", "internal/VERSION"}},
			target: "internal/VERSION", content: versionFile, want: bumped, executable: true,
		},
		{
			name: "link to a link", listed: "VERSION", updater: "marker",
			links:  [][2]string{{"VERSION", "current"}, {"current", "internal/VERSION"}},
			target: "internal/VERSION", content: versionFile, want: bumped,
		},
		{
			name: "file below a linked directory", listed: "current/VERSION", updater: "marker",
			links: [][2]string{{"current", "internal"}}, target: "internal/VERSION", content: versionFile, want: bumped,
		},
		{
			name: "target with dot dot", listed: "meta/VERSION", updater: "marker",
			links: [][2]string{{"meta/VERSION", "../internal/VERSION"}}, target: "internal/VERSION", content: versionFile, want: bumped,
		},
		{
			// As text, "current/../VERSION" is the VERSION at the root.
			name: "dot dot behind a linked directory", listed: "VERSION", updater: "marker",
			links:  [][2]string{{"current", "internal/deep"}, {"VERSION", "current/../VERSION"}},
			target: "internal/VERSION", content: versionFile, want: bumped,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			eachSymlinkSetting(t, func(t *testing.T, symlinks string) {
				dir, remote := newPRRepo(t)
				runGit(t, dir, "config", "core.symlinks", symlinks)
				writeFiles(t, dir, "chore: add the release file", map[string]string{
					tc.target: tc.content, "internal/deep/keep": "keep\n",
				})
				if tc.executable {
					runGit(t, dir, "update-index", "--chmod=+x", tc.target)
					runGit(t, dir, "commit", "-qm", "chore: make executable")
				}
				for _, link := range tc.links {
					commitLink(t, dir, link[0], link[1])
				}
				cfg := config.Default()
				if tc.updater != "" {
					cfg.Files = []config.File{{Path: tc.listed, Updater: tc.updater}}
				}
				var out bytes.Buffer
				if err := doPR(t.Context(), dir, cfg, "", newPRFake(remote), discardLogger(), false, &out); err != nil {
					t.Fatal(err)
				}
				for _, link := range tc.links {
					if got := gitOut(t, remote, "ls-tree", "release-me/main", "--", link[0]); !strings.HasPrefix(got, "120000 ") {
						t.Errorf("link %s replaced: %s", link[0], got)
					}
					if got := showBareFile(t, remote, "release-me/main", link[0]); got != link[1] {
						t.Errorf("link %s = %q, want %q", link[0], got, link[1])
					}
				}
				got := showBareFile(t, remote, "release-me/main", tc.target)
				if tc.updater == "" {
					if !strings.Contains(got, "0.1.0") || !strings.Contains(got, tc.want) {
						t.Errorf("changelog = %q, want the new section above the old ones", got)
					}
				} else if got != tc.want {
					t.Errorf("target = %q, want %q", got, tc.want)
				}
				mode := "100644 "
				if tc.executable {
					mode = "100755 "
				}
				if got := gitOut(t, remote, "ls-tree", "release-me/main", "--", tc.target); !strings.HasPrefix(got, mode) {
					t.Errorf("target mode: %s", got)
				}
			})
		})
	}
}

func TestReleaseRefusesALinkItCannotFollowSafely(t *testing.T) {
	const escapes, untracked = "symlink target escapes the repository", "is not a tracked regular file"
	for _, tc := range []struct{ name, listed, target, want string }{
		{name: "absolute target", listed: "VERSION", target: "/etc/version", want: escapes + ": /etc/version"},
		{name: "target outside the repository", listed: "VERSION", target: "../outside-version", want: escapes},
		{name: "missing target", listed: "VERSION", target: "internal/gone", want: "internal/gone " + untracked},
		{name: "dot dot behind a missing directory", listed: "VERSION", target: "gone/../internal/VERSION", want: untracked},
		{name: "directory as target", listed: "VERSION", target: "internal", want: "internal " + untracked},
		{name: "path through a file", listed: "VERSION", target: "internal/VERSION/x", want: "internal/VERSION is not a directory"},
		{name: "loop", listed: "VERSION", target: "VERSION", want: "a loop"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			eachSymlinkSetting(t, func(t *testing.T, symlinks string) {
				dir, remote := newPRRepo(t)
				runGit(t, dir, "config", "core.symlinks", symlinks)
				writeFiles(t, dir, "chore: add version", map[string]string{"internal/VERSION": "0.0.1\n"})
				commitLink(t, dir, tc.listed, tc.target)
				cfg := config.Default()
				cfg.Files = []config.File{{Path: tc.listed, Updater: "plain"}}
				var out bytes.Buffer
				err := doPR(t.Context(), dir, cfg, "", newPRFake(remote), discardLogger(), false, &out)
				if err == nil || !strings.Contains(err.Error(), tc.want) || !strings.Contains(err.Error(), "release file "+tc.listed) {
					t.Fatalf("doPR() error = %v, want one naming %s and %q", err, tc.listed, tc.want)
				}
				if bareRefExists(t, remote, "refs/heads/release-me/main") {
					t.Fatal("release branch written")
				}
			})
		})
	}
}

func TestReleaseCreatesAMissingChangelog(t *testing.T) {
	eachSymlinkSetting(t, func(t *testing.T, symlinks string) {
		dir, remote := newPRRepo(t)
		runGit(t, dir, "config", "core.symlinks", symlinks)
		writeAndCommit(t, dir, "main.go", "package main\n", "feat: add the command")
		var out bytes.Buffer
		if err := doPR(t.Context(), dir, config.Default(), "", newPRFake(remote), discardLogger(), false, &out); err != nil {
			t.Fatal(err)
		}
		if got := showBareFile(t, remote, "release-me/main", "CHANGELOG.md"); !strings.Contains(got, "add the command") {
			t.Errorf("CHANGELOG.md = %q", got)
		}
	})
}

func TestDoPRLeavesTheReleaseBranchAloneWithLinkedReleaseFiles(t *testing.T) {
	const versionFile, bumped = "VERSION=0.0.1 # release-me: version\n", "VERSION=0.2.0 # release-me: version\n"
	const older = "# Changelog\n\n## v0.1.0 (2026-10-01)\n\n- older entries\n"
	// shared has two components in one pull request, api without a changelog.
	const shared = "release-pull-request: shared\ncomponents:\n" +
		"  api:\n    path: api\n    skip-changelog: true\n  web:\n    path: web\n"
	for _, tc := range []struct {
		name string
		// configYAML is release-me.yaml.
		configYAML string
		files      map[string]string
		links      [][2]string
		// want maps a path on the release branch to what it must contain.
		want map[string][]string
	}{
		{
			name: "version file", configYAML: "files:\n  - path: VERSION\n",
			files: map[string]string{"internal/VERSION": versionFile},
			links: [][2]string{{"VERSION", "internal/VERSION"}},
			want:  map[string][]string{"internal/VERSION": {bumped}},
		},
		{
			name:  "changelog",
			files: map[string]string{"internal/CHANGELOG.md": older},
			links: [][2]string{{"CHANGELOG.md", "internal/CHANGELOG.md"}},
			want:  map[string][]string{"internal/CHANGELOG.md": {"- add the widget", "older entries"}},
		},
		{
			name: "link and target listed with different keys",
			configYAML: "files:\n  - path: v.json\n    updater: json\n    key: a\n" +
				"  - path: internal/v.json\n    updater: json\n    key: b\n",
			files: map[string]string{"internal/v.json": "{\n  \"a\": \"0.0.1\",\n  \"b\": \"0.0.1\"\n}\n"},
			links: [][2]string{{"v.json", "internal/v.json"}},
			want:  map[string][]string{"internal/v.json": {`"a": "0.2.0"`, `"b": "0.2.0"`}},
		},
		{
			name: "skipped changelog linked to a written one", configYAML: shared,
			files: map[string]string{"web/CHANGELOG.md": older},
			links: [][2]string{{"api/CHANGELOG.md", "../web/CHANGELOG.md"}},
			want:  map[string][]string{"web/CHANGELOG.md": {"- add the page", "older entries"}},
		},
		{
			name: "written changelog linked to a skipped one", configYAML: shared,
			files: map[string]string{"api/CHANGELOG.md": older},
			links: [][2]string{{"web/CHANGELOG.md", "../api/CHANGELOG.md"}},
			want:  map[string][]string{"api/CHANGELOG.md": {"- add the page", "older entries"}},
		},
		{
			name: "skipped changelog as a dangling link", configYAML: "skip-changelog: true\n",
			links: [][2]string{{"CHANGELOG.md", "internal/gone"}},
		},
		{
			name: "skipped changelog as a link out of the repository", configYAML: "skip-changelog: true\n",
			links: [][2]string{{"CHANGELOG.md", "../outside"}},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			eachSymlinkSetting(t, func(t *testing.T, symlinks string) {
				dir, origin := newPRRepo(t)
				runGit(t, dir, "config", "core.symlinks", symlinks)
				writeConfig(t, dir, tc.configYAML)
				files := map[string]string{"api/main.go": "package api\n", "web/index.html": "<html></html>\n"}
				maps.Copy(files, tc.files)
				writeFiles(t, dir, "chore: scaffold", files)
				for _, link := range tc.links {
					commitLink(t, dir, link[0], link[1])
				}
				tagRepo(t, dir)
				writeFiles(t, dir, "feat: add the endpoint", map[string]string{"api/endpoint.go": "package api\n"})
				writeFiles(t, dir, "feat: add the page", map[string]string{"web/page.html": "<p></p>\n"})
				commitEntry(t, dir, "feat: add the widget")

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
				commits := len(f.CommitBranchCalls)
				var second bytes.Buffer
				if err := doPR(t.Context(), dir, cfg, "", f, discardLogger(), false, &second); err != nil {
					t.Fatalf("doPR() second run error = %v", err)
				}
				if !strings.Contains(second.String(), "release pull request up to date") || len(f.CommitBranchCalls) != commits {
					t.Errorf("stdout = %q with %d more commits, want the pull request up to date",
						second.String(), len(f.CommitBranchCalls)-commits)
				}
				for path, wants := range tc.want {
					got := showBareBranchFile(t, origin, path)
					for _, want := range wants {
						if !strings.Contains(got, want) {
							t.Errorf("%s = %q, want it to contain %q", path, got, want)
						}
					}
				}
			})
		})
	}
}

func TestDoPRRefusesChangelogsThatAreLinksToOneFile(t *testing.T) {
	const components = "components:\n  a:\n    path: a\n  b:\n    path: b\n"
	const older = "# Changelog\n\nolder entries\n"
	twoLinks := [][2]string{{"a/CHANGELOG.md", "../shared.md"}, {"b/CHANGELOG.md", "../shared.md"}}
	for _, tc := range []struct {
		name, versioning, component string
		links                       [][2]string
		target                      string
		onlyA                       bool
	}{
		{name: "two links, locked", versioning: "locked", links: twoLinks, target: "shared.md"},
		{
			name: "a regular file and a link to it, locked", versioning: "locked",
			links: [][2]string{{"b/CHANGELOG.md", "../a/CHANGELOG.md"}}, target: "a/CHANGELOG.md",
		},
		{name: "independent, one pull request per component", versioning: "independent", links: twoLinks, target: "shared.md"},
		{name: "linked, one pull request per component", versioning: "linked", links: twoLinks, target: "shared.md"},
		{name: "one component chosen", versioning: "independent", component: "a", links: twoLinks, target: "shared.md"},
		{name: "only one component releases", versioning: "independent", links: twoLinks, target: "shared.md", onlyA: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			eachSymlinkSetting(t, func(t *testing.T, symlinks string) {
				dir, origin := newPRRepo(t)
				runGit(t, dir, "config", "core.symlinks", symlinks)
				writeConfig(t, dir, "versioning: "+tc.versioning+"\n"+components)
				writeFiles(t, dir, "chore: scaffold", map[string]string{
					"shared.md": older, "a/CHANGELOG.md": older, "a/main.go": "package a\n", "b/main.go": "package b\n",
				})
				for _, link := range tc.links {
					commitLink(t, dir, link[0], link[1])
				}
				tagRepo(t, dir)
				writeFiles(t, dir, "feat: add to a", map[string]string{"a/new.go": "package a\n"})
				if !tc.onlyA {
					writeFiles(t, dir, "feat: add to b", map[string]string{"b/new.go": "package b\n"})
				}
				cfg, err := config.Load(filepath.Join(dir, "release-me.yaml"))
				if err != nil {
					t.Fatalf("config.Load() error = %v", err)
				}
				f := newPRFake(origin)
				// A missing label is created before anything else is written.
				f.RepoLabels = nil

				err = doPR(t.Context(), dir, cfg, tc.component, f, discardLogger(), false, io.Discard)

				want := `component "a" and "b" write the same changelog: ` +
					"a/CHANGELOG.md and b/CHANGELOG.md both lead to " + tc.target
				if err == nil || !strings.Contains(err.Error(), want) {
					t.Fatalf("doPR() error = %v, want %q", err, want)
				}
				if len(f.CreateLabelCalls) != 0 || len(f.CommitBranchCalls) != 0 || len(f.CreatedPullRequests) != 0 {
					t.Errorf("labels %+v, commits %+v, pull requests %+v, want nothing written",
						f.CreateLabelCalls, f.CommitBranchCalls, f.CreatedPullRequests)
				}
				if bareRefExists(t, origin, "refs/heads/release-me/a") || bareRefExists(t, origin, "refs/heads/release-me/main") {
					t.Error("release branch written")
				}
			})
		})
	}
}

func TestDoPRWritesLinkedChangelogsWithTheirOwnTargets(t *testing.T) {
	eachSymlinkSetting(t, func(t *testing.T, symlinks string) {
		dir, origin := newPRRepo(t)
		runGit(t, dir, "config", "core.symlinks", symlinks)
		writeConfig(t, dir, "versioning: locked\ncomponents:\n  a:\n    path: a\n  b:\n    path: b\n")
		writeFiles(t, dir, "chore: scaffold", map[string]string{
			"notes/a.md": "# Changelog\n", "notes/b.md": "# Changelog\n",
			"a/main.go": "package a\n", "b/main.go": "package b\n",
		})
		commitLink(t, dir, "a/CHANGELOG.md", "../notes/a.md")
		commitLink(t, dir, "b/CHANGELOG.md", "../notes/b.md")
		tagRepo(t, dir)
		writeFiles(t, dir, "feat: add the parser", map[string]string{"a/parser.go": "package a\n"})
		writeFiles(t, dir, "feat: add the printer", map[string]string{"b/printer.go": "package b\n"})
		cfg, err := config.Load(filepath.Join(dir, "release-me.yaml"))
		if err != nil {
			t.Fatalf("config.Load() error = %v", err)
		}

		if err := doPR(t.Context(), dir, cfg, "", newPRFake(origin), discardLogger(), false, io.Discard); err != nil {
			t.Fatalf("doPR() error = %v", err)
		}

		for path, want := range map[string]string{"notes/a.md": "add the parser", "notes/b.md": "add the printer"} {
			if got := showBareFile(t, origin, "release-me/main", path); !strings.Contains(got, want) {
				t.Errorf("%s = %q, want it to contain %q", path, got, want)
			}
		}
	})
}
