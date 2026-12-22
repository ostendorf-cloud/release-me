// Copyright 2026 Simon Ostendorf
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ostendorf-cloud/release-me/internal/config"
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
