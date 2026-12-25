// Copyright 2026 Simon Ostendorf
// SPDX-License-Identifier: Apache-2.0

// Package gitlab implements internal/forge.Forge on top of the GitLab REST
// API v4 with net/http and encoding/json, self hosted instances included.
package gitlab

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/ostendorf-cloud/release-me/internal/forge"
)

// DefaultBaseURL is the base URL applied when New is called with an empty
// one: GitLab's own hosted instance.
const DefaultBaseURL = "https://gitlab.com"

// DefaultTokenEnv is the environment variable holding the GitLab token
// when release-me.yaml leaves token-env unset and the forge is gitlab.
const DefaultTokenEnv = "GITLAB_TOKEN"

var _ forge.Forge = (*Forge)(nil)

// Forge reads and writes merge request, label, tag and release data
// through the GitLab REST API v4.
type Forge struct {
	baseURL string
	token   string
	client  *http.Client
	// branchLagDelay is the base of the wait between two tries to open a merge
	// request for a branch the API does not list yet.
	branchLagDelay time.Duration
}

// New builds a Forge against baseURL, or DefaultBaseURL when baseURL is
// empty. An empty token makes unauthenticated requests.
func New(baseURL, token string) *Forge {
	if baseURL == "" {
		baseURL = DefaultBaseURL
	}
	return &Forge{
		baseURL: strings.TrimSuffix(baseURL, "/"),
		token:   token,
		client:  &http.Client{CheckRedirect: refuseHostChange},

		branchLagDelay: defaultBranchLagDelay,
	}
}

// refuseHostChange is the client's redirect policy. Go keeps a custom header
// such as PRIVATE-TOKEN when a redirect leaves for another host, and drops
// only Authorization, so the token would reach whichever host a redirect
// names. A redirect that changes the host, or downgrades https to http, is
// refused instead. The error names the two hosts, never a header.
func refuseHostChange(req *http.Request, via []*http.Request) error {
	if len(via) >= 10 {
		return errors.New("stopped after 10 redirects")
	}
	first := via[0].URL
	if req.URL.Host != first.Host || (first.Scheme == "https" && req.URL.Scheme != "https") {
		return fmt.Errorf("redirect from %s to %s refused, the token is never sent to another host", first.Host, req.URL.Host)
	}
	return nil
}

// mergeRequest is the subset of the GitLab merge request JSON release-me
// reads.
type mergeRequest struct {
	IID            int      `json:"iid"`
	Title          string   `json:"title"`
	Description    string   `json:"description"`
	Labels         []string `json:"labels"`
	WebURL         string   `json:"web_url"`
	State          string   `json:"state"`
	SHA            string   `json:"sha"`
	MergeCommitSHA string   `json:"merge_commit_sha"`
	// SquashCommitSHA is the squash commit, empty until merged.
	SquashCommitSHA string `json:"squash_commit_sha"`
	TargetBranch    string `json:"target_branch"`
	// SourceProjectID differs from TargetProjectID for a merge request
	// from a fork, and is null, read as 0, once the fork is deleted.
	SourceProjectID int  `json:"source_project_id"`
	TargetProjectID int  `json:"target_project_id"`
	Draft           bool `json:"draft"`
	Author          struct {
		Username string `json:"username"`
	} `json:"author"`
}

// label is one entry of the GitLab project labels response.
type label struct {
	Name string `json:"name"`
}

// project is the subset of the GitLab project JSON release-me reads.
type project struct {
	DefaultBranch string `json:"default_branch"`
}

// draftPrefix is the title prefix GitLab reads as "this merge request is a
// draft": the API has no draft field on create or update, only the title.
const draftPrefix = "Draft: "

// draftTitle matches every title prefix GitLab treats as a draft marker,
// case insensitive: "Draft:", "[Draft]" and "(Draft)".
var draftTitle = regexp.MustCompile(`(?i)^(?:draft:|\[draft\]|\(draft\))\s*`)

// toPullRequest converts a GitLab merge request into a forge.PullRequest.
// A draft's marker is cut off the title, so the title reads the same
// whether the merge request is a draft or not, as it does on GitHub.
//
// GitLab keeps the description exactly as typed, and its web editor saves
// CRLF line endings. releasepr's notes and version block regexes anchor
// each fence line on "\n" only, so the body is normalized here, the one
// place a merge request's body enters this tool.
func toPullRequest(mr mergeRequest) forge.PullRequest {
	title := mr.Title
	if mr.Draft {
		title = draftTitle.ReplaceAllString(title, "")
	}
	return forge.PullRequest{
		Number:  mr.IID,
		Title:   title,
		Body:    strings.ReplaceAll(mr.Description, "\r\n", "\n"),
		Labels:  mr.Labels,
		URL:     mr.WebURL,
		Merged:  mr.State == "merged",
		HeadSHA: mr.SHA,

		TargetBranch: mr.TargetBranch,
		Author:       mr.Author.Username,
	}
}

// projectPath is the project's namespace and name, URL encoded as the
// single path segment the GitLab API expects as :id.
func projectPath(owner, repo string) string {
	return url.PathEscape(owner + "/" + repo)
}

// mergeRequestURL builds the web URL of a merge request from its project
// and number, for use as a fallback when the API call that would supply it
// failed.
func (f *Forge) mergeRequestURL(owner, repo string, number int) string {
	return fmt.Sprintf("%s/%s/%s/-/merge_requests/%d", f.baseURL, owner, repo, number)
}

// PullRequest implements forge.Forge.
func (f *Forge) PullRequest(ctx context.Context, owner, repo string, number int) (forge.PullRequest, error) {
	path := fmt.Sprintf("/projects/%s/merge_requests/%d", projectPath(owner, repo), number)

	var mr mergeRequest
	resp, err := f.do(ctx, http.MethodGet, path, nil, &mr)
	if err != nil {
		if resp != nil && resp.StatusCode == http.StatusNotFound {
			return forge.PullRequest{URL: f.mergeRequestURL(owner, repo, number)}, forge.ErrNotFound
		}
		return forge.PullRequest{}, fmt.Errorf("gitlab: get merge request !%d: %w", number, err)
	}
	return toPullRequest(mr), nil
}

// PullRequests implements forge.Forge. GitLab's source branch filter also
// matches a merge request from a fork, which is left out.
func (f *Forge) PullRequests(ctx context.Context, owner, repo, head, state string) ([]forge.PullRequest, error) {
	var out []forge.PullRequest
	for _, glState := range toGitLabStates(state) {
		query := url.Values{
			"source_branch": {head},
			"state":         {glState},
			"per_page":      {"100"},
		}

		page := "1"
		for page != "" {
			query.Set("page", page)
			path := fmt.Sprintf("/projects/%s/merge_requests?%s", projectPath(owner, repo), query.Encode())

			var mrs []mergeRequest
			resp, err := f.do(ctx, http.MethodGet, path, nil, &mrs)
			if err != nil {
				return nil, fmt.Errorf("gitlab: list %s merge requests for %s: %w", glState, head, err)
			}
			for _, mr := range mrs {
				if mr.SourceProjectID != mr.TargetProjectID {
					continue
				}
				out = append(out, toPullRequest(mr))
			}
			page = resp.Header.Get("X-Next-Page")
		}
	}
	return out, nil
}

// toGitLabStates maps forge.Forge's "open"/"closed" states to the GitLab
// merge request states to list. GitLab keeps "closed" and "merged" apart and
// its state filter takes one value, while forge.Forge, like GitHub, calls a
// merged pull request closed too: the release lookups ask for "closed" and
// keep the merged entries. "closed" therefore lists both GitLab states.
func toGitLabStates(state string) []string {
	switch state {
	case "open":
		return []string{"opened"}
	case "closed":
		return []string{"closed", "merged"}
	default:
		return []string{state}
	}
}

// CreatePullRequest implements forge.Forge. A draft is opened with the
// "Draft: " title prefix, the only way GitLab's API takes a draft.
func (f *Forge) CreatePullRequest(
	ctx context.Context, owner, repo, base, head, title, body string, labels []string, draft bool,
) (forge.PullRequest, error) {
	path := fmt.Sprintf("/projects/%s/merge_requests", projectPath(owner, repo))
	if draft {
		title = draftPrefix + title
	}
	payload := map[string]string{
		"source_branch": head,
		"target_branch": base,
		"title":         title,
		"description":   body,
	}

	var mr mergeRequest
	if err := f.createMergeRequest(ctx, path, payload, &mr); err != nil {
		return forge.PullRequest{}, fmt.Errorf("gitlab: create merge request %s onto %s: %w", head, base, err)
	}
	if len(labels) > 0 {
		if err := f.AddLabels(ctx, owner, repo, mr.IID, labels); err != nil {
			return forge.PullRequest{}, err
		}
	}
	result := toPullRequest(mr)
	result.Labels = labels
	return result, nil
}

// branchLagAttempts and defaultBranchLagDelay bound the wait for a branch that
// was just pushed to show up in the API.
const (
	branchLagAttempts     = 6
	defaultBranchLagDelay = time.Second
)

// createMergeRequest posts the merge request. A self hosted GitLab can answer
// 400 "source_branch does not exist" for a branch git pushed a moment before:
// the API sees the branch a short time after the push. That answer is retried
// with a growing delay, and any other error is returned at once.
func (f *Forge) createMergeRequest(ctx context.Context, path string, payload map[string]string, out *mergeRequest) error {
	var err error
	for attempt := 1; ; attempt++ {
		var resp *reply
		resp, err = f.do(ctx, http.MethodPost, path, payload, out)
		if err == nil || attempt == branchLagAttempts || !branchNotYetVisible(resp) {
			return err
		}
		select {
		case <-ctx.Done():
			return err
		case <-time.After(time.Duration(attempt) * f.branchLagDelay):
		}
	}
}

// branchNotYetVisible reports whether resp is GitLab's 400 for a source branch
// the API does not list yet. GitLab answers {"message":{"source_branch":
// ["does not exist"]}}, which is read as JSON. A body that is not that shape
// falls back to a plain text match on the same two phrases.
func branchNotYetVisible(resp *reply) bool {
	if resp == nil || resp.StatusCode != http.StatusBadRequest {
		return false
	}
	var parsed struct {
		Message struct {
			SourceBranch []string `json:"source_branch"`
		} `json:"message"`
	}
	if err := json.Unmarshal(resp.Body, &parsed); err == nil && len(parsed.Message.SourceBranch) > 0 {
		for _, m := range parsed.Message.SourceBranch {
			if strings.Contains(m, "does not exist") {
				return true
			}
		}
		return false
	}
	text := string(resp.Body)
	return strings.Contains(text, "source_branch") && strings.Contains(text, "does not exist")
}

// UpdatePullRequest implements forge.Forge. The draft marker lives in the
// title on GitLab, so a plain title edit would turn a draft into a ready
// merge request: the merge request is read first, and a draft keeps its
// prefix.
func (f *Forge) UpdatePullRequest(ctx context.Context, owner, repo string, number int, title, body string) (forge.PullRequest, error) {
	path := fmt.Sprintf("/projects/%s/merge_requests/%d", projectPath(owner, repo), number)

	var current mergeRequest
	if _, err := f.do(ctx, http.MethodGet, path, nil, &current); err != nil {
		return forge.PullRequest{}, fmt.Errorf("gitlab: update merge request !%d: read it first: %w", number, err)
	}
	if current.Draft {
		title = draftPrefix + title
	}
	payload := map[string]string{"title": title, "description": body}

	var mr mergeRequest
	if _, err := f.do(ctx, http.MethodPut, path, payload, &mr); err != nil {
		return forge.PullRequest{}, fmt.Errorf("gitlab: update merge request !%d: %w", number, err)
	}
	return toPullRequest(mr), nil
}

// Labels implements forge.Forge.
func (f *Forge) Labels(ctx context.Context, owner, repo string, number int) ([]string, error) {
	path := fmt.Sprintf("/projects/%s/merge_requests/%d", projectPath(owner, repo), number)

	var mr mergeRequest
	if _, err := f.do(ctx, http.MethodGet, path, nil, &mr); err != nil {
		return nil, fmt.Errorf("gitlab: list labels for merge request !%d: %w", number, err)
	}
	return mr.Labels, nil
}

// AddLabels implements forge.Forge.
func (f *Forge) AddLabels(ctx context.Context, owner, repo string, number int, labels []string) error {
	path := fmt.Sprintf("/projects/%s/merge_requests/%d", projectPath(owner, repo), number)
	payload := map[string]string{"add_labels": strings.Join(labels, ",")}

	if _, err := f.do(ctx, http.MethodPut, path, payload, nil); err != nil {
		return fmt.Errorf("gitlab: add labels to merge request !%d: %w", number, err)
	}
	return nil
}

// SetLabels implements forge.Forge.
func (f *Forge) SetLabels(ctx context.Context, owner, repo string, number int, labels []string) error {
	path := fmt.Sprintf("/projects/%s/merge_requests/%d", projectPath(owner, repo), number)
	payload := map[string]string{"labels": strings.Join(labels, ",")}

	if _, err := f.do(ctx, http.MethodPut, path, payload, nil); err != nil {
		return fmt.Errorf("gitlab: set labels for merge request !%d: %w", number, err)
	}
	return nil
}

// RepositoryLabels implements forge.Forge.
func (f *Forge) RepositoryLabels(ctx context.Context, owner, repo string) ([]string, error) {
	var out []string
	page := "1"
	for page != "" {
		path := fmt.Sprintf("/projects/%s/labels?per_page=100&page=%s", projectPath(owner, repo), page)

		var ls []label
		resp, err := f.do(ctx, http.MethodGet, path, nil, &ls)
		if err != nil {
			if resp != nil && resp.StatusCode == http.StatusUnauthorized {
				return nil, fmt.Errorf("gitlab: list repository labels: %w: %w", forge.ErrUnauthorized, err)
			}
			return nil, fmt.Errorf("gitlab: list repository labels: %w", err)
		}
		for _, l := range ls {
			out = append(out, l.Name)
		}
		page = resp.Header.Get("X-Next-Page")
	}
	return out, nil
}

// CreateLabel implements forge.Forge. GitLab takes the color with its
// leading "#".
func (f *Forge) CreateLabel(ctx context.Context, owner, repo, name, color, description string) error {
	path := fmt.Sprintf("/projects/%s/labels", projectPath(owner, repo))
	payload := map[string]string{"name": name, "color": "#" + color, "description": description}

	if _, err := f.do(ctx, http.MethodPost, path, payload, nil); err != nil {
		return fmt.Errorf("gitlab: create label %q: %w", name, err)
	}
	return nil
}

// DefaultBranch implements forge.Forge.
func (f *Forge) DefaultBranch(ctx context.Context, owner, repo string) (string, error) {
	path := fmt.Sprintf("/projects/%s", projectPath(owner, repo))

	var p project
	if _, err := f.do(ctx, http.MethodGet, path, nil, &p); err != nil {
		return "", fmt.Errorf("gitlab: get project %s/%s: %w", owner, repo, err)
	}
	return p.DefaultBranch, nil
}

// CreateTag implements forge.Forge.
func (f *Forge) CreateTag(ctx context.Context, owner, repo, tag, sha string) error {
	path := fmt.Sprintf("/projects/%s/repository/tags", projectPath(owner, repo))
	payload := map[string]string{"tag_name": tag, "ref": sha}

	resp, err := f.do(ctx, http.MethodPost, path, payload, nil)
	if err != nil {
		if resp != nil && tagAlreadyExists(resp.StatusCode, err) {
			return fmt.Errorf("gitlab: create tag %s: %w: %w", tag, forge.ErrTagExists, err)
		}
		return fmt.Errorf("gitlab: create tag %s: %w", tag, err)
	}
	return nil
}

// tagAlreadyExists reports whether a failed tag create means the tag is
// there already. GitLab answers every failed create with 400, a duplicate
// too, so there the message decides: an invalid ref is a 400 as well.
func tagAlreadyExists(status int, err error) bool {
	switch status {
	case http.StatusMethodNotAllowed, http.StatusConflict:
		return true
	case http.StatusBadRequest:
		return strings.Contains(err.Error(), "already exists")
	default:
		return false
	}
}

// tagPath is the API path of one tag, its name escaped as one segment.
func tagPath(owner, repo, tag string) string {
	return fmt.Sprintf("/projects/%s/repository/tags/%s", projectPath(owner, repo), url.PathEscape(tag))
}

// TagExists implements forge.Forge.
func (f *Forge) TagExists(ctx context.Context, owner, repo, tag string) (bool, error) {
	resp, err := f.do(ctx, http.MethodGet, tagPath(owner, repo, tag), nil, nil)
	if err != nil {
		if resp != nil && resp.StatusCode == http.StatusNotFound {
			return false, nil
		}
		return false, fmt.Errorf("gitlab: get tag %s: %w", tag, err)
	}
	return true, nil
}

// gitTag is the subset of the GitLab tag JSON release-me reads. Commit is
// the tagged commit, of an annotated tag too.
type gitTag struct {
	Name   string `json:"name"`
	Commit struct {
		ID string `json:"id"`
	} `json:"commit"`
}

// TagCommit implements forge.Forge.
func (f *Forge) TagCommit(ctx context.Context, owner, repo, tag string) (string, error) {
	var t gitTag
	resp, err := f.do(ctx, http.MethodGet, tagPath(owner, repo, tag), nil, &t)
	if err != nil {
		if resp != nil && resp.StatusCode == http.StatusNotFound {
			return "", forge.ErrTagNotFound
		}
		return "", fmt.Errorf("gitlab: get tag %s: %w", tag, err)
	}
	if t.Commit.ID == "" {
		return "", fmt.Errorf("gitlab: get tag %s: the response names no commit", tag)
	}
	return t.Commit.ID, nil
}

// Tags implements forge.Forge. GitLab's search ignores letter case, so the
// names are filtered again.
func (f *Forge) Tags(ctx context.Context, owner, repo, prefix string) ([]string, error) {
	var names []string
	page := "1"
	for page != "" {
		path := fmt.Sprintf("/projects/%s/repository/tags?search=%s&per_page=100&page=%s",
			projectPath(owner, repo), url.QueryEscape("^"+prefix), page)

		var tags []gitTag
		resp, err := f.do(ctx, http.MethodGet, path, nil, &tags)
		if err != nil {
			return nil, fmt.Errorf("gitlab: list tags %s*: %w", prefix, err)
		}
		for _, t := range tags {
			if strings.HasPrefix(t.Name, prefix) {
				names = append(names, t.Name)
			}
		}
		page = resp.Header.Get("X-Next-Page")
	}
	return names, nil
}

// MoveTag implements forge.Forge. GitLab has no call that moves a tag, so
// it deletes the tag and creates it again on sha. The two calls are not
// atomic, unlike GitHub's forced ref update: a failure between them leaves
// the tag missing, and a protected tag rule can refuse the delete.
func (f *Forge) MoveTag(ctx context.Context, owner, repo, tag, sha string) error {
	resp, err := f.do(ctx, http.MethodDelete, tagPath(owner, repo, tag), nil, nil)
	if err != nil && (resp == nil || resp.StatusCode != http.StatusNotFound) {
		return fmt.Errorf("gitlab: move tag %s: delete it: %w", tag, err)
	}
	path := fmt.Sprintf("/projects/%s/repository/tags", projectPath(owner, repo))
	if _, err := f.do(ctx, http.MethodPost, path, map[string]string{"tag_name": tag, "ref": sha}, nil); err != nil {
		return fmt.Errorf("gitlab: move tag %s: create it on %s: %w", tag, sha, err)
	}
	return nil
}

// release is the subset of the GitLab release JSON release-me reads.
type release struct {
	Links struct {
		Self string `json:"self"`
	} `json:"_links"`
}

// toRelease converts a GitLab release into a forge.Release. GitLab has no
// draft state and no asset upload address, since assets are links on the
// release: Draft is always false and UploadURL empty. HTMLURL falls back to
// the release page's well known address when the response names none.
func (f *Forge) toRelease(owner, repo, tag string, r release) forge.Release {
	htmlURL := r.Links.Self
	if htmlURL == "" {
		htmlURL = fmt.Sprintf("%s/%s/%s/-/releases/%s", f.baseURL, owner, repo, url.PathEscape(tag))
	}
	return forge.Release{HTMLURL: htmlURL}
}

// CreateRelease implements forge.Forge. target is sent as "ref" only when
// set: GitLab then creates the tag from it when tag does not exist yet.
//
// GitLab has no draft releases, so a draft is refused with an error rather
// than published behind the caller's back. It has no pre-release flag
// either, so prerelease is not sent: the release page shows a plain
// release, and the pre-release status stays in its tag and name.
func (f *Forge) CreateRelease(
	ctx context.Context, owner, repo, tag, target, name, body string, prerelease, draft bool,
) (forge.Release, error) {
	if draft {
		return forge.Release{}, fmt.Errorf("gitlab: create release %s: GitLab has no draft releases, "+
			"leave github-release-draft and github-release-draft-until-assets-attach off", tag)
	}
	_ = prerelease // GitLab has no pre-release flag, see above.

	path := fmt.Sprintf("/projects/%s/releases", projectPath(owner, repo))
	payload := map[string]string{"tag_name": tag, "name": name, "description": body}
	if target != "" {
		payload["ref"] = target
	}

	var created release
	resp, err := f.do(ctx, http.MethodPost, path, payload, &created)
	if err != nil {
		if resp != nil && releaseAlreadyExists(resp.StatusCode, err) {
			return forge.Release{}, forge.ErrReleaseExists
		}
		return forge.Release{}, fmt.Errorf("gitlab: create release %s: %w", tag, err)
	}
	return f.toRelease(owner, repo, tag, created), nil
}

// releaseAlreadyExists reports whether a failed create release call says a
// release for the tag exists: GitLab's 409 Conflict, or a 400 whose message
// says so, which older GitLab versions answer.
func releaseAlreadyExists(status int, err error) bool {
	switch status {
	case http.StatusConflict:
		return true
	case http.StatusBadRequest:
		return strings.Contains(err.Error(), "already exists")
	default:
		return false
	}
}

// Release implements forge.Forge.
func (f *Forge) Release(ctx context.Context, owner, repo, tag string) (forge.Release, error) {
	path := fmt.Sprintf("/projects/%s/releases/%s", projectPath(owner, repo), url.PathEscape(tag))

	var r release
	resp, err := f.do(ctx, http.MethodGet, path, nil, &r)
	if err != nil {
		if resp != nil && resp.StatusCode == http.StatusNotFound {
			return forge.Release{}, forge.ErrReleaseNotFound
		}
		return forge.Release{}, fmt.Errorf("gitlab: get release %s: %w", tag, err)
	}
	return f.toRelease(owner, repo, tag, r), nil
}

// MergeCommit implements forge.Forge. The commit is checked to be on base,
// whatever target the merge request reports: GitLab before 19.5 lets the
// target of a merged merge request be changed.
func (f *Forge) MergeCommit(ctx context.Context, owner, repo string, number int, base string) (string, error) {
	path := fmt.Sprintf("/projects/%s/merge_requests/%d", projectPath(owner, repo), number)

	var mr mergeRequest
	if _, err := f.do(ctx, http.MethodGet, path, nil, &mr); err != nil {
		return "", fmt.Errorf("gitlab: get merge request !%d: %w", number, err)
	}
	sha := mr.MergeCommitSHA
	if sha == "" {
		sha = mr.SquashCommitSHA
	}
	// A fast-forward merge without squash makes neither a merge commit nor a
	// squash commit: GitLab leaves both fields null, and the head of the
	// source branch (sha) is the commit that landed.
	if sha == "" && mr.State == "merged" {
		sha = mr.SHA
	}
	if sha == "" {
		return "", fmt.Errorf("gitlab: merge request !%d: no merge commit SHA, state %q: it is not merged or its merge method left none", number, mr.State)
	}
	if err := f.checkOnBranch(ctx, owner, repo, sha, base); err != nil {
		return "", fmt.Errorf("gitlab: merge request !%d: %w", number, err)
	}
	return sha, nil
}

// checkOnBranch returns forge.ErrNotOnBranch unless branch contains the
// commit sha, which is the case exactly when the merge base of the two is
// that commit. The branch is named in full: GitLab resolves a short name to
// a tag of that name before the branch.
func (f *Forge) checkOnBranch(ctx context.Context, owner, repo, sha, branch string) error {
	query := url.Values{"refs[]": {sha, "refs/heads/" + branch}}
	path := fmt.Sprintf("/projects/%s/repository/merge_base?%s", projectPath(owner, repo), query.Encode())

	var base struct {
		ID string `json:"id"`
	}
	resp, err := f.do(ctx, http.MethodGet, path, nil, &base)
	// Two histories without a common commit have no merge base at all.
	unrelated := resp != nil && resp.StatusCode == http.StatusNotFound && strings.Contains(string(resp.Body), "Merge Base")
	if err != nil && !unrelated {
		return fmt.Errorf("check that commit %s is on branch %s: %w", sha, branch, err)
	}
	if unrelated || base.ID != sha {
		return fmt.Errorf("commit %s, branch %s: %w", sha, branch, forge.ErrNotOnBranch)
	}
	return nil
}

// CreateComment implements forge.Forge as a note on the merge request.
func (f *Forge) CreateComment(ctx context.Context, owner, repo string, number int, body string) error {
	path := fmt.Sprintf("/projects/%s/merge_requests/%d/notes", projectPath(owner, repo), number)

	if _, err := f.do(ctx, http.MethodPost, path, map[string]string{"body": body}, nil); err != nil {
		return fmt.Errorf("gitlab: comment on merge request !%d: %w", number, err)
	}
	return nil
}

// scratchPrefix names the branches CommitBranch builds its commits on.
const scratchPrefix = "release-me-scratch/"

// commitAction is one entry of the commits API's actions array.
type commitAction struct {
	Action   string `json:"action"`
	FilePath string `json:"file_path"`
	// Content is a pointer so an empty file's empty content is still sent,
	// while a chmod action sends none.
	Content  *string `json:"content,omitempty"`
	Encoding string  `json:"encoding,omitempty"`
	// ExecuteFilemode sets the execute flag. GitLab reads it for a chmod
	// action only.
	ExecuteFilemode bool `json:"execute_filemode,omitempty"`
}

// commitRequest is the body of the commits API's create call.
type commitRequest struct {
	Branch        string         `json:"branch"`
	StartSHA      string         `json:"start_sha"`
	CommitMessage string         `json:"commit_message"`
	Actions       []commitAction `json:"actions"`
}

// CommitBranch implements forge.Forge through the commits API with actions.
//
// GitLab has no call that creates a commit object without a branch to put
// it on, and the contract is that no reference the caller cares about
// moves. The commit is therefore made on a scratch branch,
// "release-me-scratch/<branch>", started from c.Parent: it never touches
// c.Branch, whether that exists or not. A scratch branch left from an
// earlier call is deleted first, so the new commit always has c.Parent as
// its only parent. The scratch branch stays after the call, since it keeps
// the commit reachable for the command layer's fetch by SHA, and the next
// call for the same branch replaces it. Each file becomes a create or an
// update action, chosen by whether the path exists at c.Parent, with its
// content as base64.
//
// GitLab refuses a commit with no action, so a BranchCommit without files
// is an error here, where GitHub makes a commit on the parent's tree.
// GitLab counts a commit the REST API creates as a web based commit: it
// signs it only where web based commit signing is on for the project or its
// group, which CommitSignature reports.
func (f *Forge) CommitBranch(ctx context.Context, owner, repo string, c forge.BranchCommit) (string, error) {
	if len(c.Files) == 0 {
		return "", fmt.Errorf("gitlab: branch %s: GitLab cannot create a commit without a file change", c.Branch)
	}

	actions := make([]commitAction, 0, len(c.Files))
	for _, file := range c.Files {
		exists, err := f.fileExists(ctx, owner, repo, file.Path, c.Parent)
		if err != nil {
			return "", fmt.Errorf("gitlab: branch %s: look up %s: %w", c.Branch, file.Path, err)
		}
		action := "create"
		if exists {
			action = "update"
		}
		content := base64.StdEncoding.EncodeToString(file.Content)
		actions = append(actions, commitAction{Action: action, FilePath: file.Path, Content: &content, Encoding: "base64"})
		if file.Executable {
			// GitLab reads execute_filemode only for a chmod action, so
			// the flag is a second action on the same file, as its
			// documentation's update and chmod example does.
			actions = append(actions, commitAction{Action: "chmod", FilePath: file.Path, ExecuteFilemode: true})
		}
	}

	scratch := scratchPrefix + c.Branch
	branchPath := fmt.Sprintf("/projects/%s/repository/branches/%s", projectPath(owner, repo), url.PathEscape(scratch))
	if resp, err := f.do(ctx, http.MethodDelete, branchPath, nil, nil); err != nil && (resp == nil || resp.StatusCode != http.StatusNotFound) {
		return "", fmt.Errorf("gitlab: branch %s: remove the previous scratch branch: %w", c.Branch, err)
	}

	var created struct {
		ID string `json:"id"`
	}
	path := fmt.Sprintf("/projects/%s/repository/commits", projectPath(owner, repo))
	req := commitRequest{Branch: scratch, StartSHA: c.Parent, CommitMessage: c.Message, Actions: actions}
	if _, err := f.do(ctx, http.MethodPost, path, req, &created); err != nil {
		return "", fmt.Errorf("gitlab: branch %s: create commit: %w", c.Branch, err)
	}
	if created.ID == "" {
		return "", fmt.Errorf("gitlab: branch %s: create commit: response carries no commit id", c.Branch)
	}
	return created.ID, nil
}

// fileExists reports whether path exists in the repository at ref.
func (f *Forge) fileExists(ctx context.Context, owner, repo, path, ref string) (bool, error) {
	api := fmt.Sprintf("/projects/%s/repository/files/%s?ref=%s", projectPath(owner, repo), url.PathEscape(path), url.QueryEscape(ref))
	resp, err := f.do(ctx, http.MethodGet, api, nil, nil)
	if err != nil {
		if resp != nil && resp.StatusCode == http.StatusNotFound {
			return false, nil
		}
		return false, err
	}
	return true, nil
}

// CommitSignature implements forge.Forge through the commit signature
// endpoint. A commit without a signature answers 404, reported as an
// unverified signature with the reason "unsigned", the word GitHub uses.
// Otherwise Reason is GitLab's verification_status.
func (f *Forge) CommitSignature(ctx context.Context, owner, repo, sha string) (forge.Signature, error) {
	path := fmt.Sprintf("/projects/%s/repository/commits/%s/signature", projectPath(owner, repo), url.PathEscape(sha))

	var s struct {
		VerificationStatus string `json:"verification_status"`
	}
	resp, err := f.do(ctx, http.MethodGet, path, nil, &s)
	if err != nil {
		if resp != nil && resp.StatusCode == http.StatusNotFound {
			return forge.Signature{Reason: "unsigned"}, nil
		}
		return forge.Signature{}, fmt.Errorf("gitlab: read signature of commit %s: %w", sha, err)
	}
	return forge.Signature{Verified: s.VerificationStatus == "verified", Reason: s.VerificationStatus}, nil
}

// Identity implements forge.Forge through "GET /user", the account of the
// token: its name and its commit email, the address GitLab puts on the
// commits the account makes, then its email, then the noreply address
// "<id>-<username>@users.noreply.<host>" of the instance. A project access
// token acts as the project's bot user.
func (f *Forge) Identity(ctx context.Context) (forge.Identity, error) {
	var u struct {
		ID          int64  `json:"id"`
		Username    string `json:"username"`
		Name        string `json:"name"`
		CommitEmail string `json:"commit_email"`
		Email       string `json:"email"`
	}
	resp, err := f.do(ctx, http.MethodGet, "/user", nil, &u)
	if err != nil {
		if resp != nil && resp.StatusCode == http.StatusUnauthorized {
			return forge.Identity{}, fmt.Errorf("gitlab: read the token's account: %w: %w", forge.ErrUnauthorized, err)
		}
		return forge.Identity{}, fmt.Errorf("gitlab: read the token's account: %w", err)
	}
	name := u.Name
	if name == "" {
		name = u.Username
	}
	email := u.CommitEmail
	if email == "" {
		email = u.Email
	}
	if email == "" {
		base, perr := url.Parse(f.baseURL)
		if perr != nil || u.ID == 0 || u.Username == "" {
			return forge.Identity{}, errors.New("gitlab: the token's account has no email")
		}
		email = fmt.Sprintf("%d-%s@users.noreply.%s", u.ID, u.Username, base.Hostname())
	}
	if name == "" {
		return forge.Identity{}, errors.New("gitlab: the token's account has no name")
	}
	return forge.Identity{Name: name, Email: email}, nil
}

// CompareURL implements forge.Forge: "<base URL>/<owner>/<repo>/-/compare/<base>...<head>".
func (f *Forge) CompareURL(owner, repo, base, head string) string {
	return fmt.Sprintf("%s/%s/%s/-/compare/%s...%s", f.baseURL, owner, repo, base, head)
}

// CommitURL implements forge.Forge: "<base URL>/<owner>/<repo>/-/commit/<sha>".
func (f *Forge) CommitURL(owner, repo, sha string) string {
	return fmt.Sprintf("%s/%s/%s/-/commit/%s", f.baseURL, owner, repo, sha)
}

// IssueURL implements forge.Forge: "<base URL>/<owner>/<repo>/-/issues/<number>".
// Unlike GitHub, GitLab does not redirect it to a merge request.
func (f *Forge) IssueURL(owner, repo string, number int) string {
	return fmt.Sprintf("%s/%s/%s/-/issues/%d", f.baseURL, owner, repo, number)
}

// GenerateReleaseNotes implements forge.Forge through the changelog API's
// read call, which renders notes and stores nothing. The API wants a
// semantic version, so tag loses its prefix, "v" or a component's
// "app-v" alike, and a SHA as the start of
// the range, so previousTag is resolved to its commit first. target is the
// end of the range and goes through as given. The notes are GitLab's own
// changelog format, built from commit trailers, not GitHub's pull request
// list.
func (f *Forge) GenerateReleaseNotes(ctx context.Context, owner, repo, tag, previousTag, target string) (string, error) {
	query := url.Values{"version": {changelogVersion(tag)}}
	if target != "" {
		query.Set("to", target)
	}
	if previousTag != "" {
		var t struct {
			Commit struct {
				ID string `json:"id"`
			} `json:"commit"`
		}
		if _, err := f.do(ctx, http.MethodGet, tagPath(owner, repo, previousTag), nil, &t); err != nil {
			return "", fmt.Errorf("gitlab: generate release notes for %s: read tag %s: %w", tag, previousTag, err)
		}
		query.Set("from", t.Commit.ID)
	}

	var notes struct {
		Notes string `json:"notes"`
	}
	path := fmt.Sprintf("/projects/%s/repository/changelog?%s", projectPath(owner, repo), query.Encode())
	if _, err := f.do(ctx, http.MethodGet, path, nil, &notes); err != nil {
		return "", fmt.Errorf("gitlab: generate release notes for %s: %w", tag, err)
	}
	return notes.Notes, nil
}

// tagVersion matches the semantic version a tag ends with, after whatever
// prefix its component gave it: "1.2.3" in "v1.2.3" and in "app-v1.2.3",
// "1.2.3-rc.1" in "app-v1.2.3-rc.1".
var tagVersion = regexp.MustCompile(`\d+\.\d+\.\d+(?:[-+][0-9A-Za-z.+-]+)?$`)

// changelogVersion returns the version the changelog API takes for tag. A
// tag with no trailing semantic version loses only a leading "v".
func changelogVersion(tag string) string {
	if v := tagVersion.FindString(tag); v != "" {
		return v
	}
	return strings.TrimPrefix(tag, "v")
}

// reply is what a caller keeps of a response once its body is read and
// closed: the status code, the headers and the raw body.
type reply struct {
	StatusCode int
	Header     http.Header
	Body       []byte
}

// do sends one GitLab API request and decodes a JSON response into out when
// the status is 2xx. The returned reply is non-nil even when err is set,
// so a caller can inspect its status code for a status-specific mapping;
// the token never reaches the returned error.
func (f *Forge) do(ctx context.Context, method, path string, body, out any) (*reply, error) {
	var reader io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			return nil, fmt.Errorf("gitlab: encode request to %s: %w", path, err)
		}
		reader = bytes.NewReader(data)
	}

	req, err := http.NewRequestWithContext(ctx, method, f.baseURL+"/api/v4"+path, reader)
	if err != nil {
		return nil, fmt.Errorf("gitlab: build request to %s: %w", path, err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if f.token != "" {
		req.Header.Set("PRIVATE-TOKEN", f.token)
	}

	resp, err := f.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("gitlab: request to %s: %w", path, err)
	}
	defer func() { _ = resp.Body.Close() }()
	rep := &reply{StatusCode: resp.StatusCode, Header: resp.Header}

	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return rep, fmt.Errorf("gitlab: read response from %s: %w", path, err)
	}
	rep.Body = data

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return rep, fmt.Errorf("gitlab: %s %s: status %d: %s", method, path, resp.StatusCode, strings.TrimSpace(string(data)))
	}
	if out != nil && len(data) > 0 {
		if err := json.Unmarshal(data, out); err != nil {
			return rep, fmt.Errorf("gitlab: decode response from %s: %w", path, err)
		}
	}
	return rep, nil
}
