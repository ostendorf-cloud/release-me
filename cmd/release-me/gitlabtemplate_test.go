// Copyright 2026 Simon Ostendorf
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"

	"github.com/ostendorf-cloud/release-me/internal/config"
	"github.com/ostendorf-cloud/release-me/internal/updater"
)

// templateTokenValue stands in for the project access token. It is not shaped
// like a real token.
const templateTokenValue = "project-token-for-the-template-test"

// gitLabTemplateCommands returns the commands of the template's job script,
// with comment lines dropped and backslash continuations joined.
func gitLabTemplateCommands(t *testing.T) []string {
	t.Helper()
	raw, err := os.ReadFile("../../ci/gitlab-ci.yaml")
	if err != nil {
		t.Fatalf("read the template: %v", err)
	}
	var doc struct {
		Job struct {
			Script []string `yaml:"script"`
		} `yaml:"release-me"`
	}
	if err := yaml.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("parse the template: %v", err)
	}
	if len(doc.Job.Script) == 0 {
		t.Fatal("the template has no release-me job script")
	}

	var commands []string
	var pending string
	for _, script := range doc.Job.Script {
		for line := range strings.SplitSeq(script, "\n") {
			trimmed := strings.TrimSpace(line)
			if pending == "" && strings.HasPrefix(trimmed, "#") {
				continue
			}
			if joined, found := strings.CutSuffix(trimmed, "\\"); found {
				pending += strings.TrimSpace(joined) + " "
				continue
			}
			if command := strings.TrimSpace(pending + trimmed); command != "" {
				commands = append(commands, command)
			}
			pending = ""
		}
	}
	return commands
}

// commandWithPrefix returns the one command of the template that starts with
// prefix.
func commandWithPrefix(t *testing.T, commands []string, prefix string) string {
	t.Helper()
	var found []string
	for _, c := range commands {
		if strings.HasPrefix(c, prefix) {
			found = append(found, c)
		}
	}
	if len(found) != 1 {
		t.Fatalf("the template has %d commands starting with %q, want 1", len(found), prefix)
	}
	return found[0]
}

// TestGitLabTemplateWritesNoTokenToDisk guards the project access token: the
// runner keeps CI_PROJECT_DIR and its .git/config after the job, so the token
// must reach git through a credential helper, never through a remote URL, a
// file or a store helper.
func TestGitLabTemplateWritesNoTokenToDisk(t *testing.T) {
	t.Parallel()
	commands := gitLabTemplateCommands(t)
	userinfo := regexp.MustCompile(`://[^/\s"']*@`)

	helpers := 0
	for _, c := range commands {
		switch {
		case !strings.Contains(c, "GITLAB_TOKEN"):
		case strings.HasPrefix(c, `: "${GITLAB_TOKEN:?`):
		case strings.HasPrefix(c, "git config --global "):
			helpers++
		default:
			t.Errorf("the command hands GITLAB_TOKEN to something other than the guard or a global credential helper: %s", c)
		}
		if userinfo.MatchString(c) {
			t.Errorf("the command puts credentials in a URL: %s", c)
		}
		if strings.HasPrefix(c, "git config") && !strings.HasPrefix(c, "git config --global ") {
			t.Errorf("git config writes outside the global config, which would land in the project: %s", c)
		}
		if strings.Contains(c, "credential-store") || strings.Contains(c, "helper store") || strings.Contains(c, ".netrc") {
			t.Errorf("the command stores credentials in a file: %s", c)
		}
	}
	if helpers != 1 {
		t.Fatalf("the template sets %d global credential helpers that read GITLAB_TOKEN, want 1", helpers)
	}
}

// TestGitLabTemplateHelperAnswersGitWithoutWritingTheProject runs the
// template's own credential commands against a repository that the runner
// cloned with a job token, and checks what git sees and what stays on disk.
func TestGitLabTemplateHelperAnswersGitWithoutWritingTheProject(t *testing.T) {
	t.Parallel()
	commands := gitLabTemplateCommands(t)
	helper := commandWithPrefix(t, commands, "git config --global ")
	setURL := commandWithPrefix(t, commands, "git remote set-url origin ")

	home := t.TempDir()
	project := filepath.Join(t.TempDir(), "project")
	env := append(os.Environ(),
		"HOME="+home,
		"GIT_CONFIG_GLOBAL="+filepath.Join(home, ".gitconfig"),
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_TERMINAL_PROMPT=0",
		"CI_SERVER_URL=https://gitlab.example.com",
		"CI_PROJECT_PATH=group/project",
		"GITLAB_TOKEN="+templateTokenValue,
	)
	run := func(stdin string, name string, args ...string) (string, error) {
		cmd := exec.CommandContext(t.Context(), name, args...)
		cmd.Dir = project
		cmd.Env = env
		cmd.Stdin = strings.NewReader(stdin)
		out, err := cmd.CombinedOutput()
		return string(out), err
	}
	mustRun := func(stdin string, name string, args ...string) string {
		t.Helper()
		out, err := run(stdin, name, args...)
		if err != nil {
			t.Fatalf("%s %v: %v\n%s", name, args, err, out)
		}
		return out
	}

	if err := os.MkdirAll(project, 0o755); err != nil {
		t.Fatalf("create the project directory: %v", err)
	}
	mustRun("", "git", "init", "-q")
	mustRun("", "git", "remote", "add", "origin", "https://gitlab-ci-token:job-token-value@gitlab.example.com/group/project.git")
	mustRun("", "sh", "-c", helper)
	mustRun("", "sh", "-c", setURL)

	// The global config may hold the variable reference, never its value. A
	// double quoted helper would expand the token while the job runs.
	global, err := os.ReadFile(filepath.Join(home, ".gitconfig"))
	if err != nil {
		t.Fatalf("read the global git config: %v", err)
	}
	if strings.Contains(string(global), templateTokenValue) {
		t.Error("the global git config holds the token value")
	}
	if !strings.Contains(string(global), "${GITLAB_TOKEN}") {
		t.Error("the global git config does not hold the literal ${GITLAB_TOKEN} reference")
	}

	err = filepath.WalkDir(project, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		content, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if strings.Contains(string(content), templateTokenValue) || strings.Contains(string(content), "job-token-value") {
			t.Errorf("%s holds a credential after the template's git setup", path)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk the project directory: %v", err)
	}
	remote := strings.TrimSpace(mustRun("", "git", "remote", "get-url", "--push", "origin"))
	if want := "https://gitlab.example.com/group/project.git"; remote != want {
		t.Errorf("origin = %q, want %q", remote, want)
	}

	answer := mustRun("protocol=https\nhost=gitlab.example.com\npath=group/project.git\n\n", "git", "credential", "fill")
	for _, want := range []string{"username=oauth2", "password=" + templateTokenValue} {
		if !strings.Contains(answer, want) {
			t.Errorf("git credential fill for the GitLab host does not answer %q", strings.SplitN(want, "=", 2)[0])
		}
	}

	other, err := run("protocol=https\nhost=example.org\n\n", "git", "credential", "fill")
	if err == nil || strings.Contains(other, templateTokenValue) {
		t.Errorf("git credential fill for another host: err = %v, token leaked = %t, want a refusal without the token",
			err, strings.Contains(other, templateTokenValue))
	}
}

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
