// Copyright 2026 Simon Ostendorf
// SPDX-License-Identifier: Apache-2.0

package config_test

import (
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/ostendorf-cloud/release-me/internal/config"
	"github.com/ostendorf-cloud/release-me/internal/version"
)

func writeFile(t *testing.T, content string) string {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "release-me.yaml")
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("write fixture: %v", err)
	}
	return path
}

func TestLoadReturnsDefaultsWhenTheFileIsMissing(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "release-me.yaml")

	got, err := config.Load(path)
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if !reflect.DeepEqual(got, config.Default()) {
		t.Fatalf("Load() = %+v, want %+v", got, config.Default())
	}
}

func TestDefaultSetsTheChangelogPathAndLabels(t *testing.T) {
	t.Parallel()
	got := config.Default()
	if got.ChangelogPath != "CHANGELOG.md" {
		t.Fatalf("ChangelogPath = %q, want %q", got.ChangelogPath, "CHANGELOG.md")
	}
	want := config.Labels{
		Pending: []string{"release: pending"}, Tagged: []string{"release: tagged"},
		PreRelease: []config.PreReleaseType{
			{Type: "alpha", Label: "release: alpha"}, {Type: "beta", Label: "release: beta"}, {Type: "rc", Label: "release: rc"},
		},
		CreateMissing: true,
	}
	if !reflect.DeepEqual(got.Labels, want) {
		t.Fatalf("Labels = %+v, want %+v", got.Labels, want)
	}
}

func TestDefaultSetsTheAuthor(t *testing.T) {
	t.Parallel()
	got := config.Default().Author
	want := config.Author{Name: "release-me", Email: "release-me[bot]@users.noreply.github.com"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("Author = %+v, want %+v", got, want)
	}
}

func TestDefaultSetsTheCommentMention(t *testing.T) {
	t.Parallel()
	got := config.Default().CommentMention
	if got != "@release-me" {
		t.Fatalf("CommentMention = %q, want %q", got, "@release-me")
	}
}

func TestLoadReadsACustomCommentMention(t *testing.T) {
	t.Parallel()
	path := writeFile(t, "comment-mention: \"@my-release-bot\"\n")

	got, err := config.Load(path)
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if got.CommentMention != "@my-release-bot" {
		t.Fatalf("CommentMention = %q, want %q", got.CommentMention, "@my-release-bot")
	}
}

func TestLoadMarksAnExplicitTokenEnv(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name    string
		content string
		wantSet bool
	}{
		{name: "left out is not explicit", content: "initial-version: 0.1.0\n", wantSet: false},
		{name: "a custom variable is explicit", content: "token-env: RELEASE_TOKEN\n", wantSet: true},
		{name: "the GitHub default named in the file is explicit", content: "token-env: GITHUB_TOKEN\n", wantSet: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, err := config.Load(writeFile(t, tc.content))
			if err != nil {
				t.Fatalf("Load() error = %v", err)
			}
			if got.TokenEnvSet != tc.wantSet {
				t.Fatalf("TokenEnvSet = %v, want %v", got.TokenEnvSet, tc.wantSet)
			}
		})
	}
}

func TestLoadReadsConfiguredKeys(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name    string
		content string
		want    config.Config
	}{
		{
			name:    "applies defaults for keys left out",
			content: "initial-version: 0.5.0\n",
			want: config.Config{
				InitialVersion:  "0.5.0",
				HiddenTypes:     config.DefaultHiddenTypes,
				FallbackType:    config.DefaultFallbackType,
				TokenEnv:        config.DefaultTokenEnv,
				ChangelogPath:   config.DefaultChangelogPath,
				ChangelogSource: config.DefaultChangelogSource,
				Labels: config.Labels{
					Pending: []string{config.DefaultPendingLabel}, Tagged: []string{config.DefaultTaggedLabel},
					PreRelease: []config.PreReleaseType{
						{Type: "alpha", Label: config.DefaultAlphaLabel},
						{Type: "beta", Label: config.DefaultBetaLabel},
						{Type: "rc", Label: config.DefaultRcLabel},
					},
					CreateMissing: true,
				},
				Author:                   config.Author{Name: config.DefaultAuthorName, Email: config.DefaultAuthorEmail},
				Versioning:               config.DefaultVersioning,
				ReleasePullRequest:       config.ReleasePullRequestPerComponent,
				ReleasePullRequestLayout: config.DefaultReleasePullRequestLayout,
				ReleasePullRequestGuide:  true,
				CommentMention:           config.DefaultCommentMention,
				ForceTagCreation:         true,
				SignoffTokenIdentity:     true,
				IncludeVInReleaseName:    true,
				DeleteReleaseBranch:      true,
				AlwaysLinkLocal:          true,
			},
		},
		{
			name: "reads every known key",
			content: `initial-version: 0.2.0
bump-minor-pre-major: true
bump-patch-for-minor-pre-major: true
release-as: 1.0.0
versioning-strategy: always-bump-patch
hidden-types: [chore, docs]
fallback-type: misc
token-env: RELEASE_TOKEN
forge: gitlab
base-url: https://gitlab.example.com
changelog-path: HISTORY.md
changelog-source: all
labels:
  pending: needs-release
  tagged: released
  prerelease:
    alpha: needs-alpha
    beta: needs-beta
    rc: needs-rc
author:
  name: renovate
  email: renovate@example.com
signoff: "Release Bot <release-bot@example.com>"
signoff-token-identity: false
major-tag: true
release-pull-request: shared
release-pull-request-layout: details
release-pull-request-guide: false
github-release-draft-until-assets-attach: true
delete-release-branch: false
files:
  - path: cmd/cli/version.go
  - path: deploy/values.yaml
    updater: marker
  - path: internal/version/version.go
    updater: go
    key: Version
`,
			want: config.Config{
				InitialVersion:            "0.2.0",
				BumpMinorPreMajor:         true,
				BumpPatchForMinorPreMajor: true,
				ReleaseAs:                 "1.0.0",
				VersioningStrategy:        version.StrategyAlwaysBumpPatch,
				HiddenTypes:               []string{"chore", "docs"},
				FallbackType:              "misc",
				TokenEnv:                  "RELEASE_TOKEN",
				TokenEnvSet:               true,
				Forge:                     "gitlab",
				BaseURL:                   "https://gitlab.example.com",
				ChangelogPath:             "HISTORY.md",
				ChangelogSource:           "all",
				Labels: config.Labels{
					Pending: []string{"needs-release"}, Tagged: []string{"released"},
					PreRelease: []config.PreReleaseType{
						{Type: "alpha", Label: "needs-alpha"}, {Type: "beta", Label: "needs-beta"}, {Type: "rc", Label: "needs-rc"},
					},
					CreateMissing: true,
				},
				Author:                              config.Author{Name: "renovate", Email: "renovate@example.com", Set: []string{"author.name", "author.email"}},
				MajorTag:                            true,
				Versioning:                          config.DefaultVersioning,
				ReleasePullRequest:                  config.ReleasePullRequestShared,
				ReleasePullRequestLayout:            config.LayoutDetails,
				GitHubReleaseDraftUntilAssetsAttach: true,
				CommentMention:                      config.DefaultCommentMention,
				ForceTagCreation:                    true,
				Signoff:                             "Release Bot <release-bot@example.com>",
				SignoffTokenIdentity:                false,
				IncludeVInReleaseName:               true,
				DeleteReleaseBranch:                 false,
				AlwaysLinkLocal:                     true,
				Files: []config.File{
					{Path: "cmd/cli/version.go", Updater: "marker"},
					{Path: "deploy/values.yaml", Updater: "marker"},
					{Path: "internal/version/version.go", Updater: "go", Key: "Version"},
				},
			},
		},
		{
			name:    "reads the fallback type alone",
			content: "fallback-type: misc\n",
			want: config.Config{
				InitialVersion:  config.DefaultInitialVersion,
				HiddenTypes:     config.DefaultHiddenTypes,
				FallbackType:    "misc",
				TokenEnv:        config.DefaultTokenEnv,
				ChangelogPath:   config.DefaultChangelogPath,
				ChangelogSource: config.DefaultChangelogSource,
				Labels: config.Labels{
					Pending: []string{config.DefaultPendingLabel}, Tagged: []string{config.DefaultTaggedLabel},
					PreRelease: []config.PreReleaseType{
						{Type: "alpha", Label: config.DefaultAlphaLabel},
						{Type: "beta", Label: config.DefaultBetaLabel},
						{Type: "rc", Label: config.DefaultRcLabel},
					},
					CreateMissing: true,
				},
				Author:                   config.Author{Name: config.DefaultAuthorName, Email: config.DefaultAuthorEmail},
				Versioning:               config.DefaultVersioning,
				ReleasePullRequest:       config.ReleasePullRequestPerComponent,
				ReleasePullRequestLayout: config.DefaultReleasePullRequestLayout,
				ReleasePullRequestGuide:  true,
				CommentMention:           config.DefaultCommentMention,
				ForceTagCreation:         true,
				SignoffTokenIdentity:     true,
				IncludeVInReleaseName:    true,
				DeleteReleaseBranch:      true,
				AlwaysLinkLocal:          true,
			},
		},
		{
			name:    "defaults a label left out of the labels block",
			content: "labels:\n  pending: needs-release\n",
			want: config.Config{
				InitialVersion:  config.DefaultInitialVersion,
				HiddenTypes:     config.DefaultHiddenTypes,
				FallbackType:    config.DefaultFallbackType,
				TokenEnv:        config.DefaultTokenEnv,
				ChangelogPath:   config.DefaultChangelogPath,
				ChangelogSource: config.DefaultChangelogSource,
				Labels: config.Labels{
					Pending: []string{"needs-release"}, Tagged: []string{config.DefaultTaggedLabel},
					PreRelease: []config.PreReleaseType{
						{Type: "alpha", Label: config.DefaultAlphaLabel},
						{Type: "beta", Label: config.DefaultBetaLabel},
						{Type: "rc", Label: config.DefaultRcLabel},
					},
					CreateMissing: true,
				},
				Author:                   config.Author{Name: config.DefaultAuthorName, Email: config.DefaultAuthorEmail},
				Versioning:               config.DefaultVersioning,
				ReleasePullRequest:       config.ReleasePullRequestPerComponent,
				ReleasePullRequestLayout: config.DefaultReleasePullRequestLayout,
				ReleasePullRequestGuide:  true,
				CommentMention:           config.DefaultCommentMention,
				ForceTagCreation:         true,
				SignoffTokenIdentity:     true,
				IncludeVInReleaseName:    true,
				DeleteReleaseBranch:      true,
				AlwaysLinkLocal:          true,
			},
		},
		{
			name:    "defaults the author email left out of the author block",
			content: "author:\n  name: renovate\n",
			want: config.Config{
				InitialVersion:  config.DefaultInitialVersion,
				HiddenTypes:     config.DefaultHiddenTypes,
				FallbackType:    config.DefaultFallbackType,
				TokenEnv:        config.DefaultTokenEnv,
				ChangelogPath:   config.DefaultChangelogPath,
				ChangelogSource: config.DefaultChangelogSource,
				Labels: config.Labels{
					Pending: []string{config.DefaultPendingLabel}, Tagged: []string{config.DefaultTaggedLabel},
					PreRelease: []config.PreReleaseType{
						{Type: "alpha", Label: config.DefaultAlphaLabel},
						{Type: "beta", Label: config.DefaultBetaLabel},
						{Type: "rc", Label: config.DefaultRcLabel},
					},
					CreateMissing: true,
				},
				Author:                   config.Author{Name: "renovate", Email: config.DefaultAuthorEmail, Set: []string{"author.name"}},
				Versioning:               config.DefaultVersioning,
				ReleasePullRequest:       config.ReleasePullRequestPerComponent,
				ReleasePullRequestLayout: config.DefaultReleasePullRequestLayout,
				ReleasePullRequestGuide:  true,
				CommentMention:           config.DefaultCommentMention,
				ForceTagCreation:         true,
				SignoffTokenIdentity:     true,
				IncludeVInReleaseName:    true,
				DeleteReleaseBranch:      true,
				AlwaysLinkLocal:          true,
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			path := writeFile(t, tc.content)

			got, err := config.Load(path)
			if err != nil {
				t.Fatalf("Load() error = %v", err)
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("Load() = %+v, want %+v", got, tc.want)
			}
		})
	}
}

func TestLoadAcceptsAnExplicitEmptyHiddenTypesList(t *testing.T) {
	t.Parallel()
	path := writeFile(t, "hidden-types: []\n")

	got, err := config.Load(path)
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if got.HiddenTypes == nil || len(got.HiddenTypes) != 0 {
		t.Fatalf("HiddenTypes = %v, want an empty slice", got.HiddenTypes)
	}
}

func TestLoadRejectsInvalidInput(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name    string
		content string
	}{
		{name: "rejects an unknown key", content: "release-tag: v1\n"},
		{name: "rejects the renamed top-level changelog key", content: "changelog: HISTORY.md\n"},
		{
			name:    "rejects the renamed changelog key on a component",
			content: "components:\n  web:\n    path: web\n    changelog: CHANGELOG.md\n",
		},
		{name: "rejects the renamed top-level draft key", content: "draft: true\n"},
		{name: "rejects the renamed draft-until-assets-attach key", content: "draft-until-assets-attach: true\n"},
		{
			name:    "rejects the renamed draft key on a component",
			content: "components:\n  web:\n    path: web\n    draft: true\n",
		},
		{
			name:    "rejects the renamed top-level prerelease-types key",
			content: "prerelease-types:\n  next: \"release: next\"\n",
		},
		{name: "rejects the renamed labels.alpha key", content: "labels:\n  alpha: \"release: a\"\n"},
		{name: "rejects malformed YAML", content: "initial-version: [0.1.0\n"},
		{name: "rejects a fallback type that bumps the version", content: "fallback-type: feat\n"},
		{name: "rejects a forge that is neither github nor gitlab", content: "forge: bitbucket\n"},
		{name: "rejects an unknown changelog source", content: "changelog-source: rebase\n"},
		{name: "rejects a release-as that is no version", content: "release-as: next\n"},
		{name: "rejects a pre-release release-as", content: "release-as: 2.0.0-rc.1\n"},
		{
			name:    "rejects a pre-release release-as on a component",
			content: "components:\n  api:\n    path: api\n    release-as: 2.0.0-beta.1\n",
		},
		{
			name:    "rejects a component's release-as in a linked family",
			content: "versioning: linked\ncomponents:\n  api:\n    path: api\n    release-as: 2.0.0\n",
		},
		{
			name:    "rejects a component's release-as in a locked family",
			content: "versioning: locked\ncomponents:\n  api:\n    path: api\n    release-as: 2.0.0\n",
		},
		{name: "rejects an unknown versioning strategy", content: "versioning-strategy: calendar\n"},
		{
			name:    "rejects an unknown versioning strategy on a component",
			content: "components:\n  frontend:\n    path: frontend\n    versioning-strategy: always-bump-build\n",
		},
		{
			name:    "rejects a service pack for a linked family",
			content: "versioning: linked\nversioning-strategy: service-pack\ncomponents:\n  api:\n    path: api\n",
		},
		{
			name:    "rejects a service pack for a locked family",
			content: "versioning: locked\nversioning-strategy: service-pack\ncomponents:\n  api:\n    path: api\n",
		},
		{
			name:    "rejects an unknown changelog source on a component",
			content: "components:\n  frontend:\n    path: frontend\n    changelog-source: rebase\n",
		},
		{name: "rejects an unknown updater", content: "files:\n  - path: cmd/cli/version.go\n    updater: xml\n"},
		{
			name:    "rejects a file whose updater requires a key but carries none",
			content: "files:\n  - path: cmd/cli/version.go\n    updater: go\n",
		},
		{
			name:    "rejects a file key on an updater that takes none",
			content: "files:\n  - path: cmd/cli/version.go\n    key: Version\n",
		},
		{name: "rejects an empty comment-mention", content: "comment-mention: \"\"\n"},
		{name: "rejects an empty pending label", content: "labels:\n  pending: \"\"\n"},
		{name: "rejects an empty tagged label", content: "labels:\n  tagged: \"\"\n"},
		{
			name:    "rejects one label for two pre-release types",
			content: "labels:\n  prerelease:\n    alpha: \"release: pre\"\n    rc: \"release: pre\"\n",
		},
		{
			name:    "rejects a pre-release label equal to a default one",
			content: "labels:\n  prerelease:\n    alpha: \"release: rc\"\n",
		},
		{name: "rejects a pre-release label set to true", content: "labels:\n  prerelease:\n    beta: true\n"},
		{name: "rejects a component without a path", content: "components:\n  frontend:\n    initial-version: 0.1.0\n"},
		{name: "rejects an unknown key inside a component", content: "components:\n  frontend:\n    path: frontend\n    release-tag: v1\n"},
		{
			name:    "rejects two components with the same path",
			content: "components:\n  frontend:\n    path: app\n  frontend2:\n    path: app\n",
		},
		{
			name:    "rejects a component nested inside another",
			content: "components:\n  app:\n    path: app\n  web:\n    path: app/web\n",
		},
		{
			name:    "rejects two root components",
			content: "components:\n  main:\n    path: .\n  site:\n    path: ./\n    tag-prefix: site@v\n    changelog-path: SITE.md\n",
		},
		{name: "rejects an empty tag prefix", content: "components:\n  web:\n    path: web\n    tag-prefix: \"\"\n"},
		{name: "rejects a tag prefix with a glob character", content: "components:\n  web:\n    path: web\n    tag-prefix: web*v\n"},
		{name: "rejects a tag prefix with whitespace", content: "components:\n  web:\n    path: web\n    tag-prefix: \"web v\"\n"},
		{name: "rejects a tag prefix with a double dot", content: "components:\n  web:\n    path: web\n    tag-prefix: web..v\n"},
		{name: "rejects a tag prefix starting with a dash", content: "components:\n  web:\n    path: web\n    tag-prefix: -web@v\n"},
		{name: "rejects a tag prefix with an opening parenthesis", content: "components:\n  api:\n    path: api\n    tag-prefix: \"(api@v\"\n"},
		{name: "rejects a tag prefix with parentheses", content: "components:\n  api:\n    path: api\n    tag-prefix: \"(api)v\"\n"},
		{name: "rejects a tag prefix with a hash", content: "components:\n  pkg:\n    path: pkg\n    tag-prefix: \"pkg#v\"\n"},
		{name: "rejects a tag prefix with a percent sign", content: "components:\n  web:\n    path: web\n    tag-prefix: \"web%20v\"\n"},
		{
			name:    "rejects two components configured with the same tag prefix",
			content: "components:\n  web:\n    path: web\n    tag-prefix: app@v\n  api:\n    path: api\n    tag-prefix: app@v\n",
		},
		{
			name:    "rejects a tag prefix equal to another component's derived one",
			content: "components:\n  web:\n    path: web\n    tag-prefix: api/v\n  api:\n    path: api\n",
		},
		{name: "rejects an empty changelog path", content: "components:\n  web:\n    path: web\n    changelog-path: \"\"\n"},
		{name: "rejects an absolute changelog path", content: "components:\n  web:\n    path: web\n    changelog-path: /tmp/CHANGELOG.md\n"},
		{
			name:    "rejects a changelog path outside the repository",
			content: "components:\n  web:\n    path: web\n    changelog-path: web/../../CHANGELOG.md\n",
		},
		{name: "rejects the repository root as a changelog path", content: "components:\n  web:\n    path: web\n    changelog-path: ./\n"},
		{
			name:    "rejects two components configured with the same changelog",
			content: "components:\n  web:\n    path: web\n    changelog-path: CHANGELOG.md\n  api:\n    path: api\n    changelog-path: ./CHANGELOG.md\n",
		},
		{
			name:    "rejects a changelog equal to another component's derived one",
			content: "components:\n  web:\n    path: web\n    changelog-path: api/CHANGELOG.md\n  api:\n    path: api\n",
		},
		{name: "rejects a changelog path with a backslash", content: "components:\n  web:\n    path: web\n    changelog-path: 'web\\CHANGELOG.md'\n"},
		{
			name:    "rejects an unknown workspace package manager",
			content: "release-pull-request: shared\nworkspaces: [gradle]\ncomponents:\n  web:\n    path: web\n",
		},
		{
			name:    "rejects a workspace package manager listed twice",
			content: "release-pull-request: shared\nworkspaces: [node, node]\ncomponents:\n  web:\n    path: web\n",
		},
		{name: "rejects workspaces without components", content: "workspaces: [node]\n"},
		{name: "rejects always-link-local without node workspaces", content: "always-link-local: false\n"},
		{
			name:    "rejects workspaces with one release pull request per component",
			content: "workspaces: [node]\ncomponents:\n  core:\n    path: packages/core\n  web:\n    path: packages/web\n",
		},
		{name: "rejects an empty excluded path", content: "components:\n  web:\n    path: web\n    exclude-paths: [\"\"]\n"},
		{name: "rejects an absolute excluded path", content: "components:\n  web:\n    path: web\n    exclude-paths: [/web/docs]\n"},
		{name: "rejects an excluded path outside its component", content: "components:\n  web:\n    path: web\n    exclude-paths: [docs]\n"},
		{
			name:    "rejects an excluded path relative to the component instead of the repository root",
			content: "components:\n  web:\n    path: packages/web\n    exclude-paths: [docs]\n",
		},
		{name: "rejects an excluded path equal to its component", content: "components:\n  web:\n    path: web\n    exclude-paths: [web/]\n"},
		{name: "rejects an excluded path climbing out of the repository", content: "exclude-paths: [../docs]\n"},
		{name: "rejects the repository root as an excluded path", content: "exclude-paths: [.]\n"},
		{
			name:    "rejects top-level excluded paths beside components",
			content: "exclude-paths: [web/docs]\ncomponents:\n  web:\n    path: web\n",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			path := writeFile(t, tc.content)

			if _, err := config.Load(path); err == nil {
				t.Fatal("Load() error = nil, want an error")
			}
		})
	}
}

func TestLoadRefusesAComponentServicePackOutsideIndependentVersioning(t *testing.T) {
	t.Parallel()
	for _, mode := range []string{"independent", "linked", "locked"} {
		t.Run(mode, func(t *testing.T) {
			t.Parallel()
			path := writeFile(t, "versioning: "+mode+"\n"+`components:
  api:
    path: api
    versioning-strategy: service-pack
`)

			got, err := config.Load(path)
			if mode == "independent" {
				if err != nil {
					t.Fatalf("Load() error = %v", err)
				}
				if strategy := got.Resolve()[0].VersioningStrategy; strategy != version.StrategyServicePack {
					t.Fatalf("component strategy = %q, want service-pack", strategy)
				}
				return
			}
			if err == nil {
				t.Fatal("Load() error = nil, want service-pack to be refused for a version family")
			}
			for _, want := range []string{"component api", "versioning-strategy service-pack", mode} {
				if !strings.Contains(err.Error(), want) {
					t.Fatalf("Load() error = %q, want it to name %q", err, want)
				}
			}
		})
	}
}

// TestLoadRefusesADeferredTagWithoutAGitHubRelease covers the one
// combination that can only ever lose a release: force-tag-creation off
// leaves the tag to the release's publish step, skip-github-release creates
// no release, so nothing creates the tag while the merged release pull
// request is relabelled as tagged anyway. Both ways of reaching it are
// refused, the top-level keys and a component's own overrides, and the
// combinations that keep one of the two safe still load.
func TestLoadRefusesADeferredTagWithoutAGitHubRelease(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name     string
		content  string
		wantErr  bool
		wantName string
	}{
		{
			name:    "the top-level keys",
			content: "force-tag-creation: false\nskip-github-release: true\n",
			wantErr: true,
		},
		{
			name: "a component's own keys",
			content: "components:\n  api:\n    path: api\n" +
				"    force-tag-creation: false\n    skip-github-release: true\n",
			wantErr: true, wantName: "component api",
		},
		{
			name: "a component inheriting the deferred tag and skipping its release",
			content: "force-tag-creation: false\ncomponents:\n  api:\n    path: api\n" +
				"    skip-github-release: true\n",
			wantErr: true, wantName: "component api",
		},
		{
			name: "a component inheriting the skipped release and deferring its tag",
			content: "skip-github-release: true\ncomponents:\n  api:\n    path: api\n" +
				"    force-tag-creation: false\n",
			wantErr: true, wantName: "component api",
		},
		{name: "a deferred tag with its release", content: "force-tag-creation: false\n"},
		{name: "a skipped release with its own tag", content: "skip-github-release: true\n"},
		{
			name: "a component deferring its tag beside one skipping its release",
			content: "components:\n  api:\n    path: api\n    force-tag-creation: false\n" +
				"  web:\n    path: web\n    skip-github-release: true\n",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			path := writeFile(t, tc.content)

			_, err := config.Load(path)
			if !tc.wantErr {
				if err != nil {
					t.Fatalf("Load() error = %v, want the configuration to load", err)
				}
				return
			}
			if err == nil {
				t.Fatal("Load() error = nil, want the combination refused")
			}
			want := []string{"force-tag-creation", "skip-github-release"}
			if tc.wantName != "" {
				want = append(want, tc.wantName)
			}
			for _, w := range want {
				if !strings.Contains(err.Error(), w) {
					t.Fatalf("Load() error = %q, want it to name %q", err, w)
				}
			}
		})
	}
}

func TestLoadReadsComponentsInConfigOrder(t *testing.T) {
	t.Parallel()
	path := writeFile(t, `components:
  backend:
    path: backend
    hidden-types: [chore]
  frontend:
    path: frontend
    initial-version: 0.2.0
    bump-minor-pre-major: true
    files:
      - path: frontend/package.json
`)

	got, err := config.Load(path)
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if len(got.Components) != 2 {
		t.Fatalf("Components = %+v, want two entries in declaration order", got.Components)
	}
	if got.Components[0].Name != "backend" || got.Components[1].Name != "frontend" {
		t.Fatalf("Components order = [%s, %s], want [backend, frontend]", got.Components[0].Name, got.Components[1].Name)
	}
	if got.Components[0].Path != "backend" || got.Components[1].Path != "frontend" {
		t.Fatalf("Components paths = [%s, %s], want [backend, frontend]", got.Components[0].Path, got.Components[1].Path)
	}
}

func TestLoadAcceptsARootComponentBesideOthers(t *testing.T) {
	t.Parallel()
	path := writeFile(t, `components:
  acme:
    path: ./
    tag-prefix: v
  web:
    path: packages/web
  api:
    path: packages/api
`)

	cfg, err := config.Load(path)
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	got := cfg.Resolve()
	if len(got) != 3 || got[0].Path != "." || got[0].TagPrefix != "v" || got[0].ChangelogPath != "CHANGELOG.md" {
		t.Fatalf("Resolve() = %+v, want the root component at \".\" first, tagged v, changelog CHANGELOG.md", got)
	}
	if !reflect.DeepEqual(got[0].OtherPaths, []string{"packages/web", "packages/api"}) {
		t.Fatalf("OtherPaths = %q, want the other components' paths, which the root does not own", got[0].OtherPaths)
	}
	if got[1].OtherPaths != nil || got[2].OtherPaths != nil {
		t.Fatalf("OtherPaths = %q, %q, want none for a component below the root", got[1].OtherPaths, got[2].OtherPaths)
	}
}

func TestLoadReadsAlwaysLinkLocal(t *testing.T) {
	t.Parallel()
	head := "release-pull-request: shared\nworkspaces: [node]\ncomponents:\n  core:\n    path: packages/core\n"
	cases := []struct {
		name    string
		content string
		want    bool
	}{
		{name: "left out, every local dependency links", content: head, want: true},
		{name: "turned off", content: head + "always-link-local: false\n", want: false},
		{name: "turned on", content: head + "always-link-local: true\n", want: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			cfg, err := config.Load(writeFile(t, tc.content))
			if err != nil {
				t.Fatalf("Load() error = %v", err)
			}
			if cfg.AlwaysLinkLocal != tc.want {
				t.Fatalf("AlwaysLinkLocal = %v, want %v", cfg.AlwaysLinkLocal, tc.want)
			}
		})
	}
}

func TestLoadReadsWorkspacesWithASharedReleasePullRequest(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name    string
		content string
		want    []string
	}{
		{
			name:    "a shared release pull request",
			content: "release-pull-request: shared\nworkspaces: [node]\ncomponents:\n  core:\n    path: packages/core\n",
			want:    []string{"node"},
		},
		{
			name:    "locked versioning",
			content: "versioning: locked\nworkspaces: [node]\ncomponents:\n  core:\n    path: packages/core\n",
			want:    []string{"node"},
		},
		{name: "left out", content: "components:\n  core:\n    path: packages/core\n", want: nil},
		{name: "an empty list", content: "workspaces: []\n", want: []string{}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			cfg, err := config.Load(writeFile(t, tc.content))
			if err != nil {
				t.Fatalf("Load() error = %v", err)
			}
			if !reflect.DeepEqual(cfg.Workspaces, tc.want) {
				t.Fatalf("Workspaces = %q, want %q", cfg.Workspaces, tc.want)
			}
		})
	}
}

func TestResolveCarriesExcludedPathsCleaned(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name    string
		content string
		want    map[string][]string
	}{
		{
			name:    "a component's own excluded paths, cleaned and deduplicated",
			content: "components:\n  web:\n    path: packages/web\n    exclude-paths: [packages/web/docs/, ./packages/web/docs, packages/web/package-lock.json]\n  api:\n    path: api\n",
			want:    map[string][]string{"web": {"packages/web/docs", "packages/web/package-lock.json"}, "api": nil},
		},
		{
			name:    "the top-level excluded paths for the implicit main component",
			content: "exclude-paths: [docs, examples/]\n",
			want:    map[string][]string{"main": {"docs", "examples"}},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			cfg, err := config.Load(writeFile(t, tc.content))
			if err != nil {
				t.Fatalf("Load() error = %v", err)
			}
			got := map[string][]string{}
			for _, c := range cfg.Resolve() {
				got[c.Name] = c.ExcludePaths
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("ExcludePaths = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestResolveReturnsTheImplicitMainComponentWithoutAComponentsKey(t *testing.T) {
	t.Parallel()
	cfg := config.Default()

	got := cfg.Resolve()
	want := []config.ResolvedComponent{{
		Name: "main", Path: ".", TagPrefix: "v", Branch: "release-me/main",
		ChangelogPath: "CHANGELOG.md", Multi: false,
		InitialVersion: config.DefaultInitialVersion, HiddenTypes: config.DefaultHiddenTypes,
		ChangelogSource: config.DefaultChangelogSource, ForceTagCreation: true,
		IncludeVInReleaseName: true,
	}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("Resolve() = %+v, want %+v", got, want)
	}
}

func TestResolveMergesComponentOverridesWithTheTopLevel(t *testing.T) {
	t.Parallel()
	path := writeFile(t, `initial-version: 0.5.0
bump-minor-pre-major: true
bump-patch-for-minor-pre-major: true
versioning-strategy: always-bump-minor
hidden-types: [chore, docs]
components:
  backend:
    path: backend
  frontend:
    path: frontend
    initial-version: 0.2.0
    bump-minor-pre-major: false
    bump-patch-for-minor-pre-major: false
    release-as: v1.0.0
    versioning-strategy: default
    hidden-types: [chore]
    files:
      - path: frontend/package.json
`)
	cfg, err := config.Load(path)
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}

	got := cfg.Resolve()
	want := []config.ResolvedComponent{
		{
			Name: "backend", Path: "backend", TagPrefix: "backend/v", Branch: "release-me/backend",
			ChangelogPath: "backend/CHANGELOG.md", Multi: true,
			InitialVersion: "0.5.0", BumpMinorPreMajor: true, BumpPatchForMinorPreMajor: true,
			VersioningStrategy: version.StrategyAlwaysBumpMinor,
			HiddenTypes:        []string{"chore", "docs"},
			ChangelogSource:    config.DefaultChangelogSource, ForceTagCreation: true,
			IncludeVInReleaseName: true,
		},
		{
			Name: "frontend", Path: "frontend", TagPrefix: "frontend/v", Branch: "release-me/frontend",
			ChangelogPath: "frontend/CHANGELOG.md", Multi: true,
			InitialVersion: "0.2.0", BumpMinorPreMajor: false, BumpPatchForMinorPreMajor: false, ReleaseAs: "v1.0.0",
			VersioningStrategy: version.StrategyDefault,
			HiddenTypes:        []string{"chore"},
			Files:              []config.File{{Path: "frontend/package.json", Updater: "marker"}},
			ChangelogSource:    config.DefaultChangelogSource, ForceTagCreation: true,
			IncludeVInReleaseName: true,
		},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("Resolve() = %+v, want %+v", got, want)
	}
}

func TestResolveAppliesMajorTagFromTheTopLevelAndPerComponentOverride(t *testing.T) {
	t.Parallel()
	path := writeFile(t, `major-tag: true
components:
  backend:
    path: backend
  frontend:
    path: frontend
    major-tag: false
`)
	cfg, err := config.Load(path)
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}

	got := cfg.Resolve()
	if len(got) != 2 || got[0].Name != "backend" || got[1].Name != "frontend" {
		t.Fatalf("Resolve() = %+v, want [backend, frontend]", got)
	}
	if !got[0].MajorTag {
		t.Fatalf("backend MajorTag = %v, want true from the top level", got[0].MajorTag)
	}
	if got[1].MajorTag {
		t.Fatalf("frontend MajorTag = %v, want false from its own override", got[1].MajorTag)
	}
}

// releaseKeysConfig carries two components, neither overriding a
// top-level setting.
const releaseKeysConfig = `components:
  api:
    path: services/api
  web:
    path: web
`

func TestResolveAppliesTheGitHubReleaseKeysFromTheTopLevelAndPerComponentOverride(t *testing.T) {
	t.Parallel()
	forceTag := func(c config.ResolvedComponent) bool { return c.ForceTagCreation }
	skip := func(c config.ResolvedComponent) bool { return c.SkipGitHubRelease }
	draft := func(c config.ResolvedComponent) bool { return c.GitHubReleaseDraft }
	cases := []struct {
		name    string
		content string
		get     func(config.ResolvedComponent) bool
		want    []bool
	}{
		{name: "force-tag-creation is on by default", get: forceTag, want: []bool{true}},
		{
			name: "force-tag-creation turns off for the implicit main component", content: "force-tag-creation: false\n",
			get: forceTag, want: []bool{false},
		},
		{
			name:    "a component turns force-tag-creation off for itself alone",
			content: releaseKeysConfig + "    force-tag-creation: false\n",
			get:     forceTag, want: []bool{true, false},
		},
		{name: "skip-github-release is off by default", get: skip, want: []bool{false}},
		{
			name: "skip-github-release applies to the implicit main component", content: "skip-github-release: true\n",
			get: skip, want: []bool{true},
		},
		{
			name:    "a component overrides the top-level skip-github-release",
			content: "skip-github-release: true\n" + releaseKeysConfig + "    skip-github-release: false\n",
			get:     skip, want: []bool{true, false},
		},
		{
			name:    "a component turns skip-github-release on for itself alone",
			content: releaseKeysConfig + "    skip-github-release: true\n",
			get:     skip, want: []bool{false, true},
		},
		{name: "github-release-draft is off by default", get: draft, want: []bool{false}},
		{
			name: "github-release-draft applies to the implicit main component", content: "github-release-draft: true\n",
			get: draft, want: []bool{true},
		},
		{
			name:    "a component overrides the top-level github-release-draft",
			content: "github-release-draft: true\n" + releaseKeysConfig + "    github-release-draft: false\n",
			get:     draft, want: []bool{true, false},
		},
		{
			name:    "a component turns github-release-draft on for itself alone",
			content: releaseKeysConfig + "    github-release-draft: true\n",
			get:     draft, want: []bool{false, true},
		},
		{
			name:    "github-release-draft-until-assets-attach leaves github-release-draft off",
			content: "github-release-draft-until-assets-attach: true\n",
			get:     draft, want: []bool{false},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			cfg, err := config.Load(writeFile(t, tc.content))
			if err != nil {
				t.Fatalf("Load() error = %v", err)
			}
			resolved := cfg.Resolve()
			got := make([]bool, 0, len(resolved))
			for _, c := range resolved {
				got = append(got, tc.get(c))
			}
			if !slices.Equal(got, tc.want) {
				t.Fatalf("resolved per component = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestResolveAppliesIncludeVInReleaseNameFromTheTopLevelAndPerComponentOverride(t *testing.T) {
	t.Parallel()
	includeV := func(c config.ResolvedComponent) bool { return c.IncludeVInReleaseName }
	cases := []struct {
		name    string
		content string
		get     func(config.ResolvedComponent) bool
		want    []bool
	}{
		{name: "include-v-in-release-name is on by default", get: includeV, want: []bool{true}},
		{
			name: "include-v-in-release-name turns off for the implicit main component", content: "include-v-in-release-name: false\n",
			get: includeV, want: []bool{false},
		},
		{
			name:    "a component keeps the v the top level drops",
			content: "include-v-in-release-name: false\n" + releaseKeysConfig + "    include-v-in-release-name: true\n",
			get:     includeV, want: []bool{false, true},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			cfg, err := config.Load(writeFile(t, tc.content))
			if err != nil {
				t.Fatalf("Load() error = %v", err)
			}
			resolved := cfg.Resolve()
			got := make([]bool, 0, len(resolved))
			for _, c := range resolved {
				got = append(got, tc.get(c))
			}
			if !slices.Equal(got, tc.want) {
				t.Fatalf("resolved per component = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestResolveAppliesChangelogSourceFromTheTopLevelAndPerComponentOverride(t *testing.T) {
	t.Parallel()
	path := writeFile(t, `changelog-source: squash
components:
  backend:
    path: backend
  frontend:
    path: frontend
    changelog-source: nested
`)
	cfg, err := config.Load(path)
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}

	got := cfg.Resolve()
	if len(got) != 2 || got[0].Name != "backend" || got[1].Name != "frontend" {
		t.Fatalf("Resolve() = %+v, want [backend, frontend]", got)
	}
	if got[0].ChangelogSource != "squash" {
		t.Fatalf("backend ChangelogSource = %q, want %q from the top level", got[0].ChangelogSource, "squash")
	}
	if got[1].ChangelogSource != "nested" {
		t.Fatalf("frontend ChangelogSource = %q, want %q from its own override", got[1].ChangelogSource, "nested")
	}
}

func TestDefaultSetsVersioningToIndependent(t *testing.T) {
	t.Parallel()
	if got := config.Default().Versioning; got != config.VersioningIndependent {
		t.Fatalf("Versioning = %q, want %q", got, config.VersioningIndependent)
	}
}

func TestLoadReadsVersioning(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name    string
		content string
		want    config.Versioning
	}{
		{name: "defaults to independent", content: "", want: config.VersioningIndependent},
		{name: "reads locked", content: "versioning: locked\n", want: config.VersioningLocked},
		{name: "reads linked", content: "versioning: linked\n", want: config.VersioningLinked},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			path := writeFile(t, tc.content)

			got, err := config.Load(path)
			if err != nil {
				t.Fatalf("Load() error = %v", err)
			}
			if got.Versioning != tc.want {
				t.Fatalf("Versioning = %q, want %q", got.Versioning, tc.want)
			}
		})
	}
}

func TestLoadRejectsAnUnknownVersioningValue(t *testing.T) {
	t.Parallel()
	path := writeFile(t, "versioning: mixed\n")

	if _, err := config.Load(path); err == nil {
		t.Fatal("Load() error = nil, want an error")
	}
}

func TestLoadReadsDeleteReleaseBranch(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name    string
		content string
		want    bool
	}{
		{name: "left out defaults to deleting the released branch", content: "", want: true},
		{name: "explicit true keeps deleting it", content: "delete-release-branch: true\n", want: true},
		{name: "explicit false keeps the branch", content: "delete-release-branch: false\n", want: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			path := writeFile(t, tc.content)

			got, err := config.Load(path)
			if err != nil {
				t.Fatalf("Load() error = %v", err)
			}
			if got.DeleteReleaseBranch != tc.want {
				t.Fatalf("DeleteReleaseBranch = %v, want %v", got.DeleteReleaseBranch, tc.want)
			}
		})
	}
	if !config.Default().DeleteReleaseBranch {
		t.Fatal("Default().DeleteReleaseBranch = false, want true for a repository without release-me.yaml")
	}
}

func TestDefaultSetsGitHubReleaseDraftUntilAssetsAttachToFalse(t *testing.T) {
	t.Parallel()
	if got := config.Default().GitHubReleaseDraftUntilAssetsAttach; got {
		t.Fatalf("GitHubReleaseDraftUntilAssetsAttach = %v, want false", got)
	}
}

func TestLoadReadsGitHubReleaseDraftUntilAssetsAttach(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name    string
		content string
		want    bool
	}{
		{name: "left out defaults to false", content: "", want: false},
		{name: "explicit false stays off", content: "github-release-draft-until-assets-attach: false\n", want: false},
		{name: "explicit true turns it on", content: "github-release-draft-until-assets-attach: true\n", want: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			path := writeFile(t, tc.content)

			got, err := config.Load(path)
			if err != nil {
				t.Fatalf("Load() error = %v", err)
			}
			if got.GitHubReleaseDraftUntilAssetsAttach != tc.want {
				t.Fatalf("GitHubReleaseDraftUntilAssetsAttach = %v, want %v", got.GitHubReleaseDraftUntilAssetsAttach, tc.want)
			}
		})
	}
}

func TestDefaultRendersTheReleasePullRequestGuide(t *testing.T) {
	t.Parallel()
	if got := config.Default().ReleasePullRequestGuide; !got {
		t.Fatalf("ReleasePullRequestGuide = %v, want true", got)
	}
}

func TestLoadReadsReleasePullRequestGuide(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name    string
		content string
		want    bool
	}{
		{name: "left out defaults to true", content: "initial-version: 0.1.0\n", want: true},
		{name: "explicit true keeps the guide", content: "release-pull-request-guide: true\n", want: true},
		{name: "explicit false leaves the guide out", content: "release-pull-request-guide: false\n", want: false},
		{
			name:    "false applies to a locked family as well",
			content: "versioning: locked\nrelease-pull-request-guide: false\ncomponents:\n  api:\n    path: services/api\n",
			want:    false,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			path := writeFile(t, tc.content)

			got, err := config.Load(path)
			if err != nil {
				t.Fatalf("Load() error = %v", err)
			}
			if got.ReleasePullRequestGuide != tc.want {
				t.Fatalf("ReleasePullRequestGuide = %v, want %v", got.ReleasePullRequestGuide, tc.want)
			}
		})
	}
}

func TestLoadRejectsAReleasePullRequestGuideThatIsNotABoolean(t *testing.T) {
	t.Parallel()
	path := writeFile(t, "release-pull-request-guide: sometimes\n")

	if _, err := config.Load(path); err == nil {
		t.Fatal("Load() error = nil, want an error")
	}
}

func TestResolveSharesOneBranchAcrossEveryComponentWhenLocked(t *testing.T) {
	t.Parallel()
	path := writeFile(t, `versioning: locked
components:
  backend:
    path: backend
  frontend:
    path: frontend
`)
	cfg, err := config.Load(path)
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}

	got := cfg.Resolve()
	for _, c := range got {
		if c.Branch != "release-me/main" {
			t.Fatalf("component %s Branch = %q, want the shared %q", c.Name, c.Branch, "release-me/main")
		}
		if c.TagPrefix != c.Name+"/v" {
			t.Fatalf("component %s TagPrefix = %q, want %q", c.Name, c.TagPrefix, c.Name+"/v")
		}
	}
}

func TestResolveKeepsOneBranchPerComponentWhenLinked(t *testing.T) {
	t.Parallel()
	path := writeFile(t, `versioning: linked
components:
  backend:
    path: backend
  frontend:
    path: frontend
`)
	cfg, err := config.Load(path)
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}

	got := cfg.Resolve()
	want := []string{"release-me/backend", "release-me/frontend"}
	for i, c := range got {
		if c.Branch != want[i] {
			t.Fatalf("component %s Branch = %q, want %q", c.Name, c.Branch, want[i])
		}
	}
}

func TestLoadReadsReleasePullRequest(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		content string
		want    config.ReleasePullRequest
	}{
		{name: "defaults to per-component in independent", content: "", want: config.ReleasePullRequestPerComponent},
		{name: "defaults to per-component in linked", content: "versioning: linked\n", want: config.ReleasePullRequestPerComponent},
		{name: "defaults to shared in locked", content: "versioning: locked\n", want: config.ReleasePullRequestShared},
		{name: "reads shared in independent", content: "release-pull-request: shared\n", want: config.ReleasePullRequestShared},
		{
			name: "reads shared in linked", content: "versioning: linked\nrelease-pull-request: shared\n",
			want: config.ReleasePullRequestShared,
		},
		{
			name: "accepts an explicit shared in locked", content: "versioning: locked\nrelease-pull-request: shared\n",
			want: config.ReleasePullRequestShared,
		},
		{
			name: "reads an explicit per-component in linked", content: "versioning: linked\nrelease-pull-request: per-component\n",
			want: config.ReleasePullRequestPerComponent,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, err := config.Load(writeFile(t, tc.content))
			if err != nil {
				t.Fatalf("Load() error = %v", err)
			}
			if got.ReleasePullRequest != tc.want {
				t.Fatalf("ReleasePullRequest = %q, want %q", got.ReleasePullRequest, tc.want)
			}
		})
	}
}

func TestLoadRejectsAnInvalidReleasePullRequest(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		content string
		want    string
	}{
		{name: "an unknown value", content: "release-pull-request: grouped\n", want: `release-pull-request "grouped" is not per-component or shared`},
		{
			name: "per-component in locked", content: "versioning: locked\nrelease-pull-request: per-component\n",
			want: "release-pull-request per-component does not apply to versioning locked",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			_, err := config.Load(writeFile(t, tc.content))
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("Load() error = %v, want it to contain %q", err, tc.want)
			}
		})
	}
}

func TestLoadReadsReleasePullRequestLayout(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		content string
		want    config.ReleasePullRequestLayout
	}{
		{name: "defaults to headings", content: "", want: config.LayoutHeadings},
		{name: "defaults to headings in locked", content: "versioning: locked\n", want: config.LayoutHeadings},
		{name: "reads headings", content: "release-pull-request-layout: headings\n", want: config.LayoutHeadings},
		{name: "reads details", content: "release-pull-request-layout: details\n", want: config.LayoutDetails},
		{name: "reads compact", content: "release-pull-request-layout: compact\n", want: config.LayoutCompact},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, err := config.Load(writeFile(t, tc.content))
			if err != nil {
				t.Fatalf("Load() error = %v", err)
			}
			if got.ReleasePullRequestLayout != tc.want {
				t.Fatalf("ReleasePullRequestLayout = %q, want %q", got.ReleasePullRequestLayout, tc.want)
			}
		})
	}
}

func TestLoadRejectsAnUnknownReleasePullRequestLayout(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		content string
	}{
		{name: "an unknown value", content: "release-pull-request-layout: tabs\n"},
		{name: "a value in the wrong case", content: "release-pull-request-layout: Headings\n"},
		{name: "an empty value", content: "release-pull-request-layout: \"\"\n"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			_, err := config.Load(writeFile(t, tc.content))
			if err == nil || !strings.Contains(err.Error(), "is not headings, details or compact") {
				t.Fatalf("Load() error = %v, want an unknown layout refused", err)
			}
		})
	}
}

func TestResolveSharesOneBranchAcrossEveryComponentWithASharedReleasePullRequest(t *testing.T) {
	t.Parallel()
	for _, versioning := range []string{"independent", "linked"} {
		t.Run(versioning, func(t *testing.T) {
			t.Parallel()
			cfg, err := config.Load(writeFile(t, "versioning: "+versioning+`
release-pull-request: shared
components:
  backend:
    path: backend
  frontend:
    path: frontend
`))
			if err != nil {
				t.Fatalf("Load() error = %v", err)
			}
			if !cfg.SharedPullRequest() {
				t.Fatalf("SharedPullRequest() = false, want true")
			}
			for _, c := range cfg.Resolve() {
				if c.Branch != "release-me/main" {
					t.Fatalf("component %s Branch = %q, want the shared %q", c.Name, c.Branch, "release-me/main")
				}
			}
		})
	}
}

func TestSharedPullRequestChangesNothingWithoutComponents(t *testing.T) {
	t.Parallel()
	cfg, err := config.Load(writeFile(t, "release-pull-request: shared\n"))
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if cfg.SharedPullRequest() {
		t.Fatal("SharedPullRequest() = true, want false: the implicit main component's own pull request is the only one")
	}
	if got := cfg.Resolve()[0].Branch; got != "release-me/main" {
		t.Fatalf("Branch = %q, want release-me/main", got)
	}
}

func TestResolveUsesAConfiguredTagPrefixAndDerivesTheRest(t *testing.T) {
	t.Parallel()
	path := writeFile(t, `components:
  duxt:
    path: packages/duxt
    tag-prefix: duxt@v
  duxt-typesense:
    path: packages/duxt-typesense
`)
	cfg, err := config.Load(path)
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}

	got := cfg.Resolve()
	if got[0].TagPrefix != "duxt@v" || got[1].TagPrefix != "duxt-typesense/v" {
		t.Fatalf("TagPrefix = [%q, %q], want [%q, %q]", got[0].TagPrefix, got[1].TagPrefix, "duxt@v", "duxt-typesense/v")
	}
}

func TestLoadAcceptsATagPrefixThatStartsWithAnother(t *testing.T) {
	t.Parallel()
	// "web/v" and "web/v2/v" share a start, but a "web/v2/v1.0.0" tag never
	// parses as a version of web, so the two cannot read each other's tags.
	path := writeFile(t, "components:\n  web:\n    path: web\n  web-v2:\n    path: web-v2\n    tag-prefix: web/v2/v\n")

	if _, err := config.Load(path); err != nil {
		t.Fatalf("Load() error = %v, want nil", err)
	}
}

func TestLoadNamesTheComponentAndTheCharacterThatBreaksTheCompareLink(t *testing.T) {
	t.Parallel()
	path := writeFile(t, "components:\n  api:\n    path: api\n    tag-prefix: \"(api)v\"\n")

	_, err := config.Load(path)
	if err == nil {
		t.Fatal("Load() error = nil, want an error")
	}
	for _, want := range []string{"component api", `"("`, "compare link"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("Load() error = %q, want it to contain %q", err, want)
		}
	}
}

func TestLoadRejectsAComponentNameReleaseMeCannotReadBack(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name, component, want string
	}{
		{name: "a space breaks the shared release pull request title", component: `"my api"`, want: `" "`},
		{name: "a comma breaks the Release-Component footer", component: `"api,web"`, want: `","`},
		{name: "a parenthesis breaks the compare link", component: `"api(v2)"`, want: `"("`},
		{name: "a hash breaks the compare link", component: `"api#2"`, want: `"#"`},
		{name: "a slash nests the derived tag prefix", component: `"services/api"`, want: `"/"`},
		{name: "a non-ASCII letter", component: `"büro"`, want: `"ü"`},
		{name: "an empty name", component: `""`, want: "is empty"},
		{name: "a leading dot", component: `".api"`, want: `starts with "."`},
		{name: "a leading dash", component: `"-api"`, want: `starts with "."`},
		{name: "a double dot", component: `"api..v2"`, want: `".."`},
		{name: "a trailing dot", component: `"api."`, want: `ends with "."`},
		{name: "a trailing .lock breaks the derived tag prefix", component: `"api.lock"`, want: `".lock"`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			path := writeFile(t, "components:\n  "+tc.component+":\n    path: services/api\n")

			_, err := config.Load(path)
			if err == nil {
				t.Fatal("Load() error = nil, want an error")
			}
			for _, want := range []string{"component " + tc.component, tc.want} {
				if !strings.Contains(err.Error(), want) {
					t.Fatalf("Load() error = %q, want it to contain %q", err, want)
				}
			}
		})
	}
}

func TestLoadRejectsTwoIndependentComponentsBumpingTheSameVersion(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name, content, want string
	}{
		{
			name: "the same key in one json file",
			content: "components:\n  api:\n    path: api\n    files:\n      - path: deploy/versions.json\n        updater: json\n        key: version\n" +
				"  web:\n    path: web\n    files:\n      - path: ./deploy/versions.json\n        updater: json\n        key: version\n",
			want: `component "api" and "web" bump the same version in "deploy/versions.json" at key "version"`,
		},
		{
			name: "one marker file",
			content: "components:\n  api:\n    path: api\n    files:\n      - path: VERSION\n" +
				"  web:\n    path: web\n    files:\n      - path: VERSION\n",
			want: `component "api" and "web" bump the same version in "VERSION"`,
		},
		{
			name:    "the top-level files both inherit",
			content: "files:\n  - path: VERSION\ncomponents:\n  api:\n    path: api\n  web:\n    path: web\n",
			want:    `component "api" and "web" bump the same version in "VERSION"`,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			_, err := config.Load(writeFile(t, tc.content))
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("Load() error = %v, want one containing %q", err, tc.want)
			}
		})
	}
}

func TestLoadAcceptsComponentsSharingAFileWhereNoVersionCollides(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name, content string
	}{
		{
			name: "independent components bumping their own key of one file",
			content: "components:\n  api:\n    path: api\n    files:\n      - path: deploy/versions.yaml\n        updater: yaml\n        key: api\n" +
				"  web:\n    path: web\n    files:\n      - path: deploy/versions.yaml\n        updater: yaml\n        key: web\n",
		},
		{
			name:    "locked components inheriting one marker file",
			content: "versioning: locked\nfiles:\n  - path: VERSION\ncomponents:\n  api:\n    path: api\n  web:\n    path: web\n",
		},
		{
			name:    "linked components inheriting one marker file",
			content: "versioning: linked\nfiles:\n  - path: VERSION\ncomponents:\n  api:\n    path: api\n  web:\n    path: web\n",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if _, err := config.Load(writeFile(t, tc.content)); err != nil {
				t.Fatalf("Load() error = %v, want nil", err)
			}
		})
	}
}

func TestLoadAcceptsAComponentNameOfLettersDigitsDashUnderscoreAndDot(t *testing.T) {
	t.Parallel()
	path := writeFile(t, "components:\n  api-v2_core.go:\n    path: services/api\n")

	cfg, err := config.Load(path)
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if got := cfg.Components[0].Name; got != "api-v2_core.go" {
		t.Fatalf("Name = %q, want %q", got, "api-v2_core.go")
	}
}

func TestResolveUsesAConfiguredChangelogPathAndDerivesTheRest(t *testing.T) {
	t.Parallel()
	path := writeFile(t, `components:
  duxt:
    path: packages/duxt
    changelog-path: ./CHANGELOG.md
  duxt-typesense:
    path: packages/duxt-typesense
`)
	cfg, err := config.Load(path)
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}

	got := cfg.Resolve()
	want := []string{"CHANGELOG.md", "packages/duxt-typesense/CHANGELOG.md"}
	if got[0].ChangelogPath != want[0] || got[1].ChangelogPath != want[1] {
		t.Fatalf("ChangelogPath = [%q, %q], want %q", got[0].ChangelogPath, got[1].ChangelogPath, want)
	}
}

func TestLoadTurnsAPreReleaseTypeOff(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		content string
	}{
		{name: "with an empty label", content: "labels:\n  prerelease:\n    alpha: \"\"\n    beta: \"\"\n"},
		{name: "with false", content: "labels:\n  prerelease:\n    alpha: false\n    beta: false\n"},
		{name: "with false and an empty label mixed", content: "labels:\n  prerelease:\n    alpha: false\n    beta: \"\"\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got, err := config.Load(writeFile(t, tt.content))
			if err != nil {
				t.Fatalf("Load() error = %v", err)
			}
			want := []config.PreReleaseType{
				{Type: "alpha", Label: ""}, {Type: "beta", Label: ""}, {Type: "rc", Label: config.DefaultRcLabel},
			}
			if !reflect.DeepEqual(got.Labels.PreRelease, want) {
				t.Fatalf("PreRelease = %+v, want alpha and beta off and rc at its default", got.Labels.PreRelease)
			}
		})
	}
}

func TestLoadKeepsAQuotedFalseAsALabelName(t *testing.T) {
	t.Parallel()
	path := writeFile(t, "labels:\n  prerelease:\n    rc: \"false\"\n")

	got, err := config.Load(path)
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	i := slices.IndexFunc(got.Labels.PreRelease, func(p config.PreReleaseType) bool { return p.Type == "rc" })
	if i < 0 || got.Labels.PreRelease[i].Label != "false" {
		t.Fatalf("PreRelease = %+v, want rc labeled %q", got.Labels.PreRelease, "false")
	}
}

func TestLoadAcceptsSeveralPreReleaseTypesTurnedOff(t *testing.T) {
	t.Parallel()
	// Two empty labels are two types turned off, not one name used twice.
	path := writeFile(t, "labels:\n  prerelease:\n    alpha: false\n    beta: \"\"\n    rc: false\n")

	if _, err := config.Load(path); err != nil {
		t.Fatalf("Load() error = %v, want nil", err)
	}
}

func TestLoadReadsPreReleaseTypesInConfigOrderAfterAlphaBetaAndRc(t *testing.T) {
	t.Parallel()
	path := writeFile(t, `labels:
  prerelease:
    beta: false
    next: "release: next"
    preview: "release: preview"
    nightly-build: "release: nightly"
`)

	cfg, err := config.Load(path)
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	want := []config.PreReleaseType{
		{Type: "alpha", Label: config.DefaultAlphaLabel},
		{Type: "beta", Label: ""},
		{Type: "rc", Label: config.DefaultRcLabel},
		{Type: "next", Label: "release: next"},
		{Type: "preview", Label: "release: preview"},
		{Type: "nightly-build", Label: "release: nightly"},
	}
	if got := cfg.Labels.PreRelease; !reflect.DeepEqual(got, want) {
		t.Fatalf("PreRelease = %+v, want %+v", got, want)
	}
}

func TestLoadRenamesABuiltInPreReleaseTypeKeepingItsPosition(t *testing.T) {
	t.Parallel()
	path := writeFile(t, "labels:\n  prerelease:\n    rc: \"release: candidate\"\n")

	cfg, err := config.Load(path)
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	want := []config.PreReleaseType{
		{Type: "alpha", Label: config.DefaultAlphaLabel},
		{Type: "beta", Label: config.DefaultBetaLabel},
		{Type: "rc", Label: "release: candidate"},
	}
	if got := cfg.Labels.PreRelease; !reflect.DeepEqual(got, want) {
		t.Fatalf("PreRelease = %+v, want %+v", got, want)
	}
}

func TestLoadRejectsAnInvalidPreReleaseType(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name    string
		content string
		want    string
	}{
		{
			name:    "rejects a type with a dot",
			content: "labels:\n  prerelease:\n    pre.view: \"release: preview\"\n",
			want:    "is not one pre-release identifier",
		},
		{
			name:    "rejects a type of digits only",
			content: "labels:\n  prerelease:\n    \"2024\": \"release: 2024\"\n",
			want:    "is not one pre-release identifier",
		},
		{
			name:    "rejects an empty label for a new type",
			content: "labels:\n  prerelease:\n    next: \"\"\n",
			want:    "pointless",
		},
		{
			name:    "rejects a label set to false for a new type",
			content: "labels:\n  prerelease:\n    next: false\n",
			want:    "pointless",
		},
		{name: "rejects a list", content: "labels:\n  prerelease:\n    - next\n", want: "must be a mapping of type to label"},
		{
			name:    "rejects a label another type already uses",
			content: "labels:\n  prerelease:\n    next: \"release: rc\"\n",
			want:    `labels.prerelease.rc and labels.prerelease.next are both "release: rc"`,
		},
		{
			name:    "rejects one label for two prerelease types",
			content: "labels:\n  prerelease:\n    next: \"release: pre\"\n    preview: \"release: pre\"\n",
			want:    `labels.prerelease.next and labels.prerelease.preview are both "release: pre"`,
		},
		{
			name:    "rejects a label equal to the pending label",
			content: "labels:\n  prerelease:\n    next: \"release: pending\"\n",
			want:    `labels.pending and labels.prerelease.next are both "release: pending"`,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			_, err := config.Load(writeFile(t, tc.content))
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("Load() error = %v, want one containing %q", err, tc.want)
			}
		})
	}
}
