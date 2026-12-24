// Copyright 2026 Simon Ostendorf
// SPDX-License-Identifier: Apache-2.0

//go:build gitlab

// Package gitlab_test runs release-me against a real GitLab CE in a container: it
// opens a release merge request, updates it after another commit, and after the
// merge creates the tag and the release. Run it with "task test:gitlab".
package gitlab_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

const (
	// The name GitLab and its certificate carry. Only the containers resolve it.
	gitlabURL = "https://gitlab:8443"
	project   = "root/release-demo"
	// readyTimeout covers the boot of GitLab, which takes minutes, and the reconfigure
	// before it.
	readyTimeout = 20 * time.Minute
	// mergeTimeout covers the background work of GitLab before it accepts a merge.
	mergeTimeout   = 2 * time.Minute
	composeProject = "release-me-gitlab-test"
	caPath         = "/etc/ssl/gitlab-ca.pem"
	tokenPath      = "/run/gitlab-token"
)

// config is the release-me.yaml of the project under test: the self hosted GitLab
// the documentation describes, with one extra label and the version file.
const config = `forge: gitlab
base-url: ` + gitlabURL + `
initial-version: 0.1.0
labels:
  extra: ["team: platform"]
files:
  - path: VERSION
`

// instance is the running GitLab and the runner container next to it.
type instance struct {
	compose  []string
	dir      string
	port     string
	password string
	token    string
	client   *http.Client
}

type mergeRequest struct {
	IID             int      `json:"iid"`
	Title           string   `json:"title"`
	Description     string   `json:"description"`
	State           string   `json:"state"`
	SourceBranch    string   `json:"source_branch"`
	Labels          []string `json:"labels"`
	MergeCommitSHA  string   `json:"merge_commit_sha"`
	SquashCommitSHA string   `json:"squash_commit_sha"`
	SHA             string   `json:"sha"`
	DetailedMergeSt string   `json:"detailed_merge_status"`
}

func TestReleaseMeAgainstGitLab(t *testing.T) {
	g := start(t)

	g.createProject(t)
	g.commit(t, "main", "", "chore: start the project", map[string]string{
		"VERSION":         "0.1.0 # release-me: version\n",
		"release-me.yaml": config,
	})
	g.api(t, http.MethodPost, "/projects/"+projectID()+"/repository/tags",
		map[string]any{"tag_name": "v0.1.0", "ref": "main"}, nil)
	g.mergeFeature(t, "greeting", "feat: add a greeting", "greeting.txt", "hello\n")

	g.runnerGit(t)

	t.Run("check passes and creates the missing labels", func(t *testing.T) {
		out := g.releaseMe(t, "check")
		if !slices.Contains(trimmedLines(out), "ok") {
			t.Fatalf("check did not print a line that is \"ok\":\n%s", out)
		}
		labels := g.projectLabels(t)
		for _, want := range []string{"release: pending", "release: tagged", "team: platform"} {
			if !slices.Contains(labels, want) {
				t.Errorf("label %q was not created, project labels: %v", want, labels)
			}
		}
	})

	var release mergeRequest
	t.Run("run opens the release merge request", func(t *testing.T) {
		g.releaseMe(t, "run")
		release = g.onlyOpenReleaseRequest(t)
		if !strings.Contains(release.Title, "0.2.0") {
			t.Errorf("title %q does not name 0.2.0", release.Title)
		}
		for _, want := range []string{"release: pending", "team: platform"} {
			if !slices.Contains(release.Labels, want) {
				t.Errorf("labels %v lack %q", release.Labels, want)
			}
		}
		if !strings.Contains(release.Description, "add a greeting") {
			t.Errorf("description lacks the feature entry:\n%s", release.Description)
		}
		g.expectFile(t, release.SourceBranch, "VERSION", "0.2.0 # release-me: version\n")
		g.expectFileContains(t, release.SourceBranch, "CHANGELOG.md", "add a greeting")
		g.expectNoTag(t, "v0.2.0")
	})

	t.Run("run updates the merge request after another commit", func(t *testing.T) {
		g.commit(t, "main", "", "fix: keep an empty name working", map[string]string{"fix.txt": "fixed\n"})
		g.releaseMe(t, "run")
		updated := g.onlyOpenReleaseRequest(t)
		if updated.IID != release.IID {
			t.Errorf("the run opened merge request !%d instead of updating !%d", updated.IID, release.IID)
		}
		for _, want := range []string{"add a greeting", "keep an empty name working"} {
			if !strings.Contains(updated.Description, want) {
				t.Errorf("description lacks %q:\n%s", want, updated.Description)
			}
		}
		g.expectFileContains(t, updated.SourceBranch, "CHANGELOG.md", "keep an empty name working")
		g.expectFile(t, updated.SourceBranch, "VERSION", "0.2.0 # release-me: version\n")
		release = updated
	})

	merged := t.Run("run tags and releases after the merge", func(t *testing.T) {
		merged := g.merge(t, release.IID)
		g.releaseMe(t, "run")

		tag := g.tag(t, "v0.2.0")
		if tag.Commit.ID != merged.MergeCommitSHA {
			t.Errorf("tag v0.2.0 points at %s, the merge commit is %s", tag.Commit.ID, merged.MergeCommitSHA)
		}
		var rel struct {
			Name        string `json:"name"`
			Description string `json:"description"`
		}
		g.api(t, http.MethodGet, "/projects/"+projectID()+"/releases/v0.2.0", nil, &rel)
		for _, want := range []string{"add a greeting", "keep an empty name working"} {
			if !strings.Contains(rel.Description, want) {
				t.Errorf("release notes lack %q:\n%s", want, rel.Description)
			}
		}
		after := g.mergeRequest(t, release.IID)
		if !slices.Contains(after.Labels, "release: tagged") {
			t.Errorf("merged request labels %v lack the tagged label", after.Labels)
		}
		if slices.Contains(after.Labels, "release: pending") {
			t.Errorf("merged request labels %v still carry the pending label", after.Labels)
		}
		g.expectFile(t, "main", "VERSION", "0.2.0 # release-me: version\n")
		g.expectFileContains(t, "main", "CHANGELOG.md", "add a greeting")
	})

	if !merged {
		t.Fatal("the merge subtest failed, the later subtests need its merge, tag and release and did not run")
	}

	t.Run("a second run changes nothing", func(t *testing.T) {
		tagBefore := g.tag(t, "v0.2.0").Commit.ID
		headBefore := g.branchHead(t, "main")
		g.releaseMe(t, "run")
		if open := g.openReleaseRequests(t); len(open) != 0 {
			t.Errorf("a run without new commits opened %d merge request(s)", len(open))
		}
		if got := g.tag(t, "v0.2.0").Commit.ID; got != tagBefore {
			t.Errorf("tag v0.2.0 moved from %s to %s", tagBefore, got)
		}
		if got := g.branchHead(t, "main"); got != headBefore {
			t.Errorf("main moved from %s to %s", headBefore, got)
		}
		if releases := g.releaseTags(t); !slices.Equal(releases, []string{"v0.2.0"}) {
			t.Errorf("releases = %v, want exactly v0.2.0", releases)
		}
	})

	// This changes the merge method of the project, so it stays the last subtest.
	t.Run("run tags and releases after a fast-forward merge without squash", func(t *testing.T) {
		g.api(t, http.MethodPut, "/projects/"+projectID(),
			map[string]any{"merge_method": "ff", "squash_option": "never"}, nil)
		g.commit(t, "main", "", "feat: add a farewell", map[string]string{"farewell.txt": "bye\n"})
		g.releaseMe(t, "run")
		next := g.onlyOpenReleaseRequest(t)
		if !strings.Contains(next.Title, "0.3.0") {
			t.Errorf("title %q does not name 0.3.0", next.Title)
		}
		merged := g.mergeUntil(t, next.IID, func(mr mergeRequest) bool { return mr.State == "merged" })
		t.Logf("fast-forward merge of !%d: merge_commit_sha=%q squash_commit_sha=%q sha=%q",
			merged.IID, merged.MergeCommitSHA, merged.SquashCommitSHA, merged.SHA)
		// The head of main is the head of the source branch only after a fast-forward.
		if head := g.branchHead(t, "main"); head != merged.SHA {
			t.Fatalf("main is at %s, the source branch head is %s: the merge was no fast-forward", head, merged.SHA)
		}
		g.releaseMe(t, "run")

		if got := g.tag(t, "v0.3.0").Commit.ID; got != merged.SHA {
			t.Errorf("tag v0.3.0 points at %s, the merged commit is %s", got, merged.SHA)
		}
		if releases := g.releaseTags(t); !slices.Contains(releases, "v0.3.0") {
			t.Errorf("releases = %v, want v0.3.0 among them", releases)
		}
		after := g.mergeRequest(t, next.IID)
		if !slices.Contains(after.Labels, "release: tagged") {
			t.Errorf("merged request labels %v lack the tagged label", after.Labels)
		}
		if slices.Contains(after.Labels, "release: pending") {
			t.Errorf("merged request labels %v still carry the pending label", after.Labels)
		}
	})
}

// trimmedLines splits text into lines without surrounding white space.
func trimmedLines(text string) []string {
	lines := strings.Split(text, "\n")
	for i, line := range lines {
		lines[i] = strings.TrimSpace(line)
	}
	return lines
}

func (g *instance) branchHead(t *testing.T, branch string) string {
	t.Helper()
	var b struct {
		Commit struct {
			ID string `json:"id"`
		} `json:"commit"`
	}
	g.api(t, http.MethodGet, "/projects/"+projectID()+"/repository/branches/"+url.PathEscape(branch), nil, &b)
	return b.Commit.ID
}

// releaseTags lists the tag of every release of the project.
func (g *instance) releaseTags(t *testing.T) []string {
	t.Helper()
	var releases []struct {
		TagName string `json:"tag_name"`
	}
	g.api(t, http.MethodGet, "/projects/"+projectID()+"/releases?per_page=100", nil, &releases)
	tags := make([]string, 0, len(releases))
	for _, r := range releases {
		tags = append(tags, r.TagName)
	}
	slices.Sort(tags)
	return tags
}

// start boots GitLab and the runner, and returns once GitLab accepts the token
// the test made for root. Everything is torn down when the test ends.
func start(t *testing.T) *instance {
	t.Helper()
	compose := strings.Fields(os.Getenv("RELEASE_ME_GITLAB_COMPOSE"))
	if len(compose) == 0 {
		t.Fatal("RELEASE_ME_GITLAB_COMPOSE names no compose command, run the test with \"task test:gitlab\"")
	}
	g := &instance{
		compose:  compose,
		dir:      t.TempDir(),
		port:     envOr("RELEASE_ME_GITLAB_PORT", "18443"),
		password: secret(t),
		token:    secret(t),
	}
	// Masking comes before the first use, so a runner never logs either value.
	if os.Getenv("GITHUB_ACTIONS") == "true" {
		fmt.Printf("::add-mask::%s\n::add-mask::%s\n", g.password, g.token)
	}
	pool := writeCertificates(t, g.dir)
	g.client = &http.Client{
		Timeout:   time.Minute,
		Transport: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12}},
	}
	g.buildBinary(t)

	t.Cleanup(func() {
		// The test context is gone at this point, so the tear down has its own.
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
		defer cancel()
		if out, err := g.composeRun(ctx, nil, "down", "--volumes", "--timeout", "5"); err != nil {
			t.Logf("tear down: %v\n%s", err, out)
		}
	})
	if out, err := g.composeRun(t.Context(), nil, "up", "--detach"); err != nil {
		t.Fatalf("start the containers: %v\n%s", err, out)
	}
	g.waitReady(t)
	g.createToken(t)

	g.runnerExec(t, strings.NewReader(g.token), "sh", "-c", "umask 077 && cat > "+tokenPath)
	return g
}

func envOr(name, fallback string) string {
	if v := os.Getenv(name); v != "" {
		return v
	}
	return fallback
}

// secret returns a random value that is never printed.
func secret(t *testing.T) string {
	t.Helper()
	b := make([]byte, 24)
	if _, err := rand.Read(b); err != nil {
		t.Fatalf("read random bytes: %v", err)
	}
	return "Rm1-" + hex.EncodeToString(b)
}

// buildBinary compiles release-me for the container, a Linux binary of the
// architecture of the host, into dir/bin.
func (g *instance) buildBinary(t *testing.T) {
	t.Helper()
	root, err := filepath.Abs("../..")
	if err != nil {
		t.Fatalf("find the repository root: %v", err)
	}
	cmd := exec.CommandContext(t.Context(), "go", "build", "-o", filepath.Join(g.dir, "bin", "release-me"), "./cmd/release-me")
	cmd.Dir = root
	cmd.Env = append(os.Environ(), "CGO_ENABLED=0", "GOOS=linux", "GOARCH="+runtime.GOARCH)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build release-me: %v\n%s", err, out)
	}
}

// scrub removes the two secrets from text before it is logged.
func (g *instance) scrub(s string) string {
	return strings.NewReplacer(g.token, "***", g.password, "***").Replace(s)
}

// composeRun runs the compose command on the compose file of this directory.
func (g *instance) composeRun(ctx context.Context, stdin io.Reader, args ...string) (string, error) {
	full := slices.Concat(g.compose[1:], []string{"--project-name", composeProject, "--file", "compose.yaml"}, args)
	cmd := exec.CommandContext(ctx, g.compose[0], full...)
	cmd.Env = append(os.Environ(),
		"GITLAB_TEST_DIR="+g.dir,
		"GITLAB_TEST_PORT="+g.port,
		"GITLAB_ROOT_PASSWORD="+g.password,
	)
	cmd.Stdin = stdin
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	err := cmd.Run()
	return g.scrub(out.String()), err
}

// waitReady polls the readiness endpoint of GitLab from inside its container,
// where the address is on the allow list of the endpoint, until every check is ok.
func (g *instance) waitReady(t *testing.T) {
	t.Helper()
	deadline := time.Now().Add(readyTimeout)
	var last string
	for tick := time.NewTicker(10 * time.Second); ; <-tick.C {
		out, err := g.composeRun(t.Context(), nil, "exec", "-T", "gitlab",
			"curl", "--silent", "--fail", "--cacert", caPath, "https://localhost:8443/-/readiness?all=1")
		if err == nil && strings.Contains(out, `"status":"ok"`) {
			tick.Stop()
			return
		}
		last = out
		if time.Now().After(deadline) || t.Context().Err() != nil {
			tick.Stop()
			logs, _ := g.composeRun(context.Background(), nil, "logs", "--tail", "40", "gitlab")
			t.Fatalf("GitLab was not ready within %s, last answer: %s\n%s", readyTimeout, last, logs)
		}
	}
}

// createToken makes a personal access token for root whose value the test chose,
// so no command has to read one back. The value reaches the container on stdin.
func (g *instance) createToken(t *testing.T) {
	t.Helper()
	const file = "/tmp/release-me-test-token"
	if out, err := g.composeRun(t.Context(), strings.NewReader(g.token),
		"exec", "-T", "gitlab", "sh", "-c", "install -m 600 -o git /dev/stdin "+file); err != nil {
		t.Fatalf("hand the token to GitLab: %v\n%s", err, out)
	}
	script := `user = User.find_by_username('root')
token = user.personal_access_tokens.build(name: 'release-me-test', scopes: [:api, :write_repository], expires_at: 7.days.from_now.to_date)
token.organization = Organizations::Organization.default_organization if token.respond_to?(:organization=)
token.set_token(File.read('` + file + `').strip)
token.save!
puts 'token created'`
	out, err := g.composeRun(t.Context(), nil, "exec", "-T", "gitlab", "gitlab-rails", "runner", script)
	if err != nil || !strings.Contains(out, "token created") {
		t.Fatalf("create the root token: %v\n%s", err, out)
	}
	if out, err := g.composeRun(t.Context(), nil, "exec", "-T", "gitlab", "rm", "-f", file); err != nil {
		t.Fatalf("remove the token file: %v\n%s", err, out)
	}
}

// runnerExec runs a command in the runner container.
func (g *instance) runnerExec(t *testing.T, stdin io.Reader, args ...string) string {
	t.Helper()
	out, err := g.composeRun(t.Context(), stdin, slices.Concat([]string{"exec", "-T", "runner"}, args)...)
	if err != nil {
		t.Fatalf("%s: %v\n%s", strings.Join(args[:min(len(args), 3)], " "), err, out)
	}
	return out
}

// runnerGit tells git in the runner how to reach GitLab, the way the job template
// of this repository does: a credential helper that reads the token when asked.
func (g *instance) runnerGit(t *testing.T) {
	t.Helper()
	helper := `!f() { echo username=oauth2; echo "password=$(cat ` + tokenPath + `)"; }; f`
	g.runnerExec(t, nil, "git", "config", "--global", "credential.helper", helper)
	g.runnerExec(t, nil, "git", "config", "--global", "http.sslCAInfo", caPath)
}

// releaseMe runs one release-me command in a fresh clone of the project, and
// fails the test when it exits non-zero. It returns what the command printed.
func (g *instance) releaseMe(t *testing.T, args ...string) string {
	t.Helper()
	script := `set -eu
GITLAB_TOKEN="$(cat ` + tokenPath + `)"
export GITLAB_TOKEN
rm -rf /work/repo
git clone --quiet ` + gitlabURL + `/` + project + `.git /work/repo
cd /work/repo
exec /opt/release-me/release-me "$@"`
	out, err := g.composeRun(t.Context(), nil, slices.Concat(
		[]string{"exec", "-T", "--env", "SSL_CERT_FILE=" + caPath, "--env", "GIT_TERMINAL_PROMPT=0", "runner", "sh", "-c", script, "release-me"},
		args)...)
	t.Logf("release-me %s:\n%s", strings.Join(args, " "), out)
	if err != nil {
		t.Fatalf("release-me %s failed: %v", strings.Join(args, " "), err)
	}
	return out
}

func projectID() string { return url.PathEscape(project) }

// api calls the GitLab API from the host. A non-2xx answer fails the test. out
// may be nil.
func (g *instance) api(t *testing.T, method, path string, body, out any) {
	t.Helper()
	if status, text := g.call(t, method, path, body, out); status/100 != 2 {
		t.Fatalf("%s %s: status %d: %s", method, path, status, text)
	}
}

// call is api without the status check. It returns the status and the body.
func (g *instance) call(t *testing.T, method, path string, body, out any) (int, string) {
	t.Helper()
	var reader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatalf("encode the body of %s %s: %v", method, path, err)
		}
		reader = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(t.Context(), method, "https://127.0.0.1:"+g.port+"/api/v4"+path, reader)
	if err != nil {
		t.Fatalf("build the request %s %s: %v", method, path, err)
	}
	req.Header.Set("PRIVATE-TOKEN", g.token)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := g.client.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %s", method, path, g.scrub(err.Error()))
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read the answer of %s %s: %v", method, path, err)
	}
	if out != nil && resp.StatusCode/100 == 2 {
		if err := json.Unmarshal(raw, out); err != nil {
			t.Fatalf("decode the answer of %s %s: %v\n%s", method, path, err, raw)
		}
	}
	return resp.StatusCode, string(raw)
}

func (g *instance) createProject(t *testing.T) {
	t.Helper()
	g.api(t, http.MethodPost, "/projects", map[string]any{
		"name":                   "release-demo",
		"path":                   "release-demo",
		"visibility":             "private",
		"initialize_with_readme": false,
		"default_branch":         "main",
	}, nil)
}

// commit writes files to a branch through the API, creating the branch from
// start when start is not empty.
func (g *instance) commit(t *testing.T, branch, start, message string, files map[string]string) {
	t.Helper()
	names := make([]string, 0, len(files))
	for name := range files {
		names = append(names, name)
	}
	slices.Sort(names)
	actions := make([]map[string]string, 0, len(names))
	for _, name := range names {
		action := "create"
		if g.fileExists(t, branchForLookup(branch, start), name) {
			action = "update"
		}
		actions = append(actions, map[string]string{"action": action, "file_path": name, "content": files[name]})
	}
	body := map[string]any{"branch": branch, "commit_message": message, "actions": actions}
	if start != "" {
		body["start_branch"] = start
	}
	g.api(t, http.MethodPost, "/projects/"+projectID()+"/repository/commits", body, nil)
}

func branchForLookup(branch, start string) string {
	if start != "" {
		return start
	}
	return branch
}

func (g *instance) fileExists(t *testing.T, ref, path string) bool {
	t.Helper()
	status, _ := g.call(t, http.MethodHead, "/projects/"+projectID()+"/repository/files/"+url.PathEscape(path)+"?ref="+url.QueryEscape(ref), nil, nil)
	return status == http.StatusOK
}

// mergeFeature puts a file on a branch and merges it into main through a merge
// request, which leaves a merge commit whose title release-me reads from GitLab.
func (g *instance) mergeFeature(t *testing.T, branch, title, file, content string) {
	t.Helper()
	g.commit(t, branch, "main", "wip: "+branch, map[string]string{file: content})
	var created mergeRequest
	g.api(t, http.MethodPost, "/projects/"+projectID()+"/merge_requests",
		map[string]any{"source_branch": branch, "target_branch": "main", "title": title}, &created)
	g.merge(t, created.IID)
}

// waitMergeable waits until GitLab has processed the last push to the source
// branch and calls the merge request mergeable.
func (g *instance) waitMergeable(t *testing.T, iid int, deadline time.Time) {
	t.Helper()
	for tick := time.NewTicker(time.Second); ; <-tick.C {
		mr := g.mergeRequest(t, iid)
		head := g.branchHead(t, mr.SourceBranch)
		if mr.DetailedMergeSt == "mergeable" && mr.SHA == head {
			tick.Stop()
			return
		}
		if time.Now().After(deadline) || t.Context().Err() != nil {
			tick.Stop()
			t.Fatalf("merge request !%d is not ready to merge: last status %q at %s, the source branch is at %s",
				iid, mr.DetailedMergeSt, mr.SHA, head)
		}
	}
}

// accept waits until a merge request can be merged and merges it. GitLab can
// answer 405 right after it said "mergeable", so only that answer is tried again.
func (g *instance) accept(t *testing.T, iid int) {
	t.Helper()
	path := fmt.Sprintf("/projects/%s/merge_requests/%d/merge", projectID(), iid)
	deadline := time.Now().Add(mergeTimeout)
	for tick := time.NewTicker(time.Second); ; <-tick.C {
		g.waitMergeable(t, iid, deadline)
		status, text := g.call(t, http.MethodPut, path, map[string]any{}, nil)
		if status/100 == 2 {
			tick.Stop()
			return
		}
		mr := g.mergeRequest(t, iid)
		t.Logf("merge of !%d: status %d, detailed_merge_status %q at %s", iid, status, mr.DetailedMergeSt, mr.SHA)
		if status != http.StatusMethodNotAllowed || time.Now().After(deadline) || t.Context().Err() != nil {
			tick.Stop()
			t.Fatalf("merge request !%d was not merged, last status %q: PUT %s: status %d: %s",
				iid, mr.DetailedMergeSt, path, status, text)
		}
	}
}

// merge merges a merge request and waits until GitLab names its merge commit.
func (g *instance) merge(t *testing.T, iid int) mergeRequest {
	t.Helper()
	return g.mergeUntil(t, iid, func(mr mergeRequest) bool {
		return mr.State == "merged" && mr.MergeCommitSHA != ""
	})
}

// mergeUntil merges a merge request and polls it until done accepts it.
func (g *instance) mergeUntil(t *testing.T, iid int, done func(mergeRequest) bool) mergeRequest {
	t.Helper()
	g.accept(t, iid)
	deadline := time.Now().Add(time.Minute)
	for tick := time.NewTicker(time.Second); ; <-tick.C {
		merged := g.mergeRequest(t, iid)
		if done(merged) {
			tick.Stop()
			return merged
		}
		if time.Now().After(deadline) || t.Context().Err() != nil {
			tick.Stop()
			t.Fatalf("merge request !%d is %q after the merge call", iid, merged.State)
		}
	}
}

func (g *instance) mergeRequest(t *testing.T, iid int) mergeRequest {
	t.Helper()
	var mr mergeRequest
	g.api(t, http.MethodGet, fmt.Sprintf("/projects/%s/merge_requests/%d", projectID(), iid), nil, &mr)
	return mr
}

func (g *instance) openReleaseRequests(t *testing.T) []mergeRequest {
	t.Helper()
	var all []mergeRequest
	g.api(t, http.MethodGet, "/projects/"+projectID()+"/merge_requests?state=opened&per_page=100", nil, &all)
	var open []mergeRequest
	for _, mr := range all {
		if strings.HasPrefix(mr.SourceBranch, "release-me/") {
			open = append(open, mr)
		}
	}
	return open
}

func (g *instance) onlyOpenReleaseRequest(t *testing.T) mergeRequest {
	t.Helper()
	open := g.openReleaseRequests(t)
	if len(open) != 1 {
		t.Fatalf("want one open release merge request, got %d: %+v", len(open), open)
	}
	return open[0]
}

func (g *instance) projectLabels(t *testing.T) []string {
	t.Helper()
	var labels []struct {
		Name string `json:"name"`
	}
	g.api(t, http.MethodGet, "/projects/"+projectID()+"/labels?per_page=100", nil, &labels)
	names := make([]string, 0, len(labels))
	for _, l := range labels {
		names = append(names, l.Name)
	}
	return names
}

type tagInfo struct {
	Commit struct {
		ID string `json:"id"`
	} `json:"commit"`
}

func (g *instance) tag(t *testing.T, name string) tagInfo {
	t.Helper()
	var tag tagInfo
	g.api(t, http.MethodGet, "/projects/"+projectID()+"/repository/tags/"+url.PathEscape(name), nil, &tag)
	return tag
}

func (g *instance) expectNoTag(t *testing.T, name string) {
	t.Helper()
	status, _ := g.call(t, http.MethodGet, "/projects/"+projectID()+"/repository/tags/"+url.PathEscape(name), nil, nil)
	if status != http.StatusNotFound {
		t.Errorf("tag %s: status %d, want 404", name, status)
	}
}

func (g *instance) rawFile(t *testing.T, ref, path string) string {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet,
		"https://127.0.0.1:"+g.port+"/api/v4/projects/"+projectID()+"/repository/files/"+url.PathEscape(path)+"/raw?ref="+url.QueryEscape(ref), nil)
	if err != nil {
		t.Fatalf("build the file request: %v", err)
	}
	req.Header.Set("PRIVATE-TOKEN", g.token)
	resp, err := g.client.Do(req)
	if err != nil {
		t.Fatalf("read %s at %s: %s", path, ref, g.scrub(err.Error()))
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read the body of %s at %s: %v", path, ref, err)
	}
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("read %s at %s: status %d", path, ref, resp.StatusCode)
	}
	return string(raw)
}

func (g *instance) expectFile(t *testing.T, ref, path, want string) {
	t.Helper()
	if got := g.rawFile(t, ref, path); got != want {
		t.Errorf("%s at %s = %q, want %q", path, ref, got, want)
	}
}

func (g *instance) expectFileContains(t *testing.T, ref, path, want string) {
	t.Helper()
	if got := g.rawFile(t, ref, path); !strings.Contains(got, want) {
		t.Errorf("%s at %s lacks %q:\n%s", path, ref, want, got)
	}
}
