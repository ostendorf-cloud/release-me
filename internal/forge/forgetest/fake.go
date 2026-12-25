// Copyright 2026 Simon Ostendorf
// SPDX-License-Identifier: Apache-2.0

// Package forgetest provides a fake forge.Forge for tests, so callers never
// reach the network.
package forgetest

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/ostendorf-cloud/release-me/internal/forge"
)

// Response is the configured answer for one pull request number.
type Response struct {
	PullRequest forge.PullRequest
	Err         error
}

// ListResponse configures what PullRequests returns for one head and state:
// PullRequests, or Err when it is set. An entry whose URL is empty is
// returned with the GitHub-shaped URL CreatePullRequest would give it, one
// whose TargetBranch is empty with the default branch as its target.
type ListResponse struct {
	Head         string
	State        string
	PullRequests []forge.PullRequest
	Err          error
}

// CreatePullRequestCall records one call to CreatePullRequest.
type CreatePullRequestCall struct {
	Owner, Repo, Base, Head, Title, Body string
	Labels                               []string
	Draft                                bool
}

// UpdatePullRequestCall records one call to UpdatePullRequest. It never
// carries labels: UpdatePullRequest does not touch them.
type UpdatePullRequestCall struct {
	Owner, Repo string
	Number      int
	Title, Body string
}

// AddLabelsCall records one call to AddLabels.
type AddLabelsCall struct {
	Owner, Repo string
	Number      int
	Labels      []string
}

// SetLabelsCall records one call to SetLabels.
type SetLabelsCall struct {
	Owner, Repo string
	Number      int
	Labels      []string
}

// CreateLabelCall records one call to CreateLabel.
type CreateLabelCall struct {
	Owner, Repo, Name, Color, Description string
}

// CreateTagCall records one call to CreateTag.
type CreateTagCall struct {
	Owner, Repo, Tag, SHA string
}

// MoveTagCall records one call to MoveTag.
type MoveTagCall struct {
	Owner, Repo, Tag, SHA string
}

// CreateReleaseCall records one call to CreateRelease.
type CreateReleaseCall struct {
	Owner, Repo, Tag, Target, Name, Body string
	Prerelease, Draft                    bool
}

// GenerateReleaseNotesCall records one call to GenerateReleaseNotes.
type GenerateReleaseNotesCall struct {
	Owner, Repo, Tag, PreviousTag, Target string
}

// CreateCommentCall records one call to CreateComment.
type CreateCommentCall struct {
	Owner, Repo string
	Number      int
	Body        string
}

// CommitBranchCall records one call to CommitBranch, whether or not it
// succeeded.
type CommitBranchCall struct {
	Owner, Repo string
	Commit      forge.BranchCommit
}

// Fake is a forge.Forge backed by fixed, pre-configured responses. It
// records every write call, so tests can assert on them.
type Fake struct {
	// Responses configures PullRequest, one entry per pull request number.
	// A number without a configured response yields forge.ErrNotFound with
	// a zero forge.PullRequest.
	Responses map[int]Response

	// ListResponses configures PullRequests. A head and state without a
	// matching entry yields an empty, non-nil result.
	ListResponses []ListResponse

	// PRLabels is the current label set per pull request number, read by
	// Labels and written by AddLabels and SetLabels. CreatePullRequest
	// seeds it with the labels it was called with.
	PRLabels map[int][]string

	// RepoLabels is what RepositoryLabels returns, unless RepoLabelsErr is
	// set.
	RepoLabels []string

	// RepoLabelsErr, when set, is returned by RepositoryLabels instead of
	// RepoLabels, to simulate a rejected token or another forge failure.
	RepoLabelsErr error

	// CreateLabelErr, when set, is returned by CreateLabel instead of
	// recording the call, simulating a forge that refuses the create, for
	// a permission the token lacks, a rate limit or any other reason.
	CreateLabelErr error

	// DefaultBranchName is what DefaultBranch returns, "main" when it is
	// empty, unless DefaultBranchErr is set.
	DefaultBranchName string

	// DefaultBranchErr, when set, is returned by DefaultBranch instead of
	// DefaultBranchName.
	DefaultBranchErr error

	// ReleaseNotes maps a tag to the notes GenerateReleaseNotes returns
	// for it, unless ReleaseNotesErr is set.
	ReleaseNotes map[string]string

	// ReleaseNotesErr, when set, is returned by GenerateReleaseNotes.
	ReleaseNotesErr error

	// GeneratedReleaseNotes records every GenerateReleaseNotes call.
	GeneratedReleaseNotes []GenerateReleaseNotesCall

	// MergeCommits maps a pull request number to the SHA MergeCommit
	// returns for it.
	MergeCommits map[int]string

	// NotOnBranch is the set of pull request numbers whose merge commit
	// MergeCommit reports as missing from the base branch, with
	// forge.ErrNotOnBranch.
	NotOnBranch map[int]bool

	// ExistingTags is the set of tag names CreateTag treats as already
	// present, returning forge.ErrTagExists instead of recording a call,
	// and that TagExists reports as present.
	ExistingTags map[string]bool

	// TagSHAs maps a tag name to the commit TagCommit reports for it. A tag
	// without an entry falls back to CreatedTags.
	TagSHAs map[string]string

	// MoveTagErr, when set, is returned by MoveTag instead of recording the
	// call.
	MoveTagErr error

	// TagExistsErr, when set, is returned by TagExists instead of
	// consulting ExistingTags.
	TagExistsErr error

	// SetLabelsErr, when set, is returned by SetLabels instead of
	// recording the call or updating PRLabels, simulating a failed write
	// that changes no remote state, the same as a real forge rejecting
	// the request.
	SetLabelsErr error

	// ExistingReleases is the set of tag names CreateRelease treats as
	// already released, returning forge.ErrReleaseExists instead of
	// recording a call.
	ExistingReleases map[string]bool

	// CreateReleaseErrs maps a tag name to the error CreateRelease returns
	// for it instead of recording a call, checked before ExistingReleases.
	// It simulates a non-recoverable forge error, distinct from
	// forge.ErrReleaseExists, such as GitHub rejecting a tag name that was
	// ever used by a now-deleted immutable release.
	CreateReleaseErrs map[string]error

	// ReleaseDrafts is the draft status Release reports, by tag name:
	// true for a draft, false for a published release. A successful
	// CreateRelease call sets its tag here to whatever draft it was called
	// with, the same as the real forge. A tag absent from this map has no
	// release at all, as far as Release is concerned, and is reported as
	// forge.ErrReleaseNotFound. Release and CreateRelease report the web
	// and upload addresses releaseURLs derives from the tag.
	ReleaseDrafts map[string]bool

	// releaseIDs is the numeric release id release assigned each tag.
	releaseIDs map[string]int

	// IsReleaseDraftCalls records tags looked up through Release, including
	// missing releases.
	IsReleaseDraftCalls []string

	// NextNumber is the pull request number CreatePullRequest assigns next.
	NextNumber int

	CreatedPullRequests []CreatePullRequestCall
	UpdatedPullRequests []UpdatePullRequestCall
	AddLabelsCalls      []AddLabelsCall
	SetLabelsCalls      []SetLabelsCall
	CreateLabelCalls    []CreateLabelCall
	CreatedTags         []CreateTagCall
	MovedTags           []MoveTagCall
	CreatedReleases     []CreateReleaseCall
	CreatedComments     []CreateCommentCall
	CommitBranchCalls   []CommitBranchCall

	// GitDir, when set, is a git directory, typically a bare repository
	// standing in for the forge's own, that CommitBranch writes each
	// commit and branch move into for real, through git plumbing, so a
	// test can read the branch back the way "git fetch" would. The parent
	// commit must be reachable from it, for example through the objects
	// of the repository under test listed in its
	// objects/info/alternates. Left empty, CommitBranch records the call
	// and returns a SHA derived from the call count, touching nothing.
	GitDir string

	// CommitBranchErr, when set, is returned by CommitBranch after
	// recording the call, writing nothing.
	CommitBranchErr error

	// CommitSignatureCalls records the SHA of every call to
	// CommitSignature.
	CommitSignatureCalls []string

	// Unsigned makes CommitSignature report every commit unsigned, the
	// outcome GitHub gives a commit a personal access token creates. Left
	// false, every commit is reported verified, the outcome of a GitHub
	// App installation token, the only one FakeAuthor and FakeCommitter
	// model.
	Unsigned bool

	// CommitSignatureErr, when set, is returned by CommitSignature after
	// recording the call.
	CommitSignatureErr error

	// IdentityResult is what Identity returns. Left empty, it is the bot
	// FakeAuthor names, the account of the App installation token the
	// fake models.
	IdentityResult forge.Identity

	// IdentityErr, when set, is returned by Identity after counting the
	// call.
	IdentityErr error

	// IdentityCalls counts the calls to Identity.
	IdentityCalls int

	// CreateCommentErr, when set, is returned by CreateComment instead of
	// recording a call.
	CreateCommentErr error
}

// FakeIdentity is the identity of the bot FakeAuthor names.
var FakeIdentity = forge.Identity{
	Name:  "release-me-app[bot]",
	Email: "123456+release-me-app[bot]@users.noreply.github.com",
}

// Identity implements forge.Forge: IdentityResult, or FakeIdentity when it
// is empty.
func (f *Fake) Identity(context.Context) (forge.Identity, error) {
	f.IdentityCalls++
	if f.IdentityErr != nil {
		return forge.Identity{}, f.IdentityErr
	}
	if f.IdentityResult == (forge.Identity{}) {
		return FakeIdentity, nil
	}
	return f.IdentityResult, nil
}

// PullRequest implements forge.Forge.
func (f *Fake) PullRequest(_ context.Context, _, _ string, number int) (forge.PullRequest, error) {
	r, ok := f.Responses[number]
	if !ok {
		return forge.PullRequest{}, forge.ErrNotFound
	}
	return r.PullRequest, r.Err
}

// PullRequests implements forge.Forge. Every entry left without a URL in
// its fixture gets the one CreatePullRequest and UpdatePullRequest return,
// the same as the GitHub implementation filling URL on every path. An
// entry without a TargetBranch gets the default branch.
func (f *Fake) PullRequests(_ context.Context, owner, repo, head, state string) ([]forge.PullRequest, error) {
	for _, r := range f.ListResponses {
		if r.Head == head && r.State == state {
			if r.Err != nil {
				return nil, r.Err
			}
			if r.PullRequests == nil {
				return nil, nil
			}
			prs := make([]forge.PullRequest, len(r.PullRequests))
			for i, pr := range r.PullRequests {
				if pr.URL == "" {
					pr.URL = pullRequestURL(owner, repo, pr.Number)
				}
				if pr.TargetBranch == "" {
					pr.TargetBranch = f.defaultBranch()
				}
				prs[i] = pr
			}
			return prs, nil
		}
	}
	return nil, nil
}

// CreatePullRequest implements forge.Forge.
func (f *Fake) CreatePullRequest(
	_ context.Context, owner, repo, base, head, title, body string, labels []string, draft bool,
) (forge.PullRequest, error) {
	f.NextNumber++
	number := f.NextNumber
	f.CreatedPullRequests = append(f.CreatedPullRequests, CreatePullRequestCall{
		Owner: owner, Repo: repo, Base: base, Head: head, Title: title, Body: body, Labels: labels, Draft: draft,
	})
	f.setPRLabels(number, labels)
	return forge.PullRequest{
		Number: number, Title: title, Body: body, Labels: labels, URL: pullRequestURL(owner, repo, number), TargetBranch: base,
	}, nil
}

// UpdatePullRequest implements forge.Forge. It never touches labels.
func (f *Fake) UpdatePullRequest(_ context.Context, owner, repo string, number int, title, body string) (forge.PullRequest, error) {
	f.UpdatedPullRequests = append(f.UpdatedPullRequests, UpdatePullRequestCall{
		Owner: owner, Repo: repo, Number: number, Title: title, Body: body,
	})
	return forge.PullRequest{Number: number, Title: title, Body: body, Labels: f.PRLabels[number], URL: pullRequestURL(owner, repo, number)}, nil
}

// pullRequestURL returns the web address of pull request number, in the
// shape GitHub's has: "https://github.com/<owner>/<repo>/pull/<number>".
func pullRequestURL(owner, repo string, number int) string {
	return "https://github.com/" + owner + "/" + repo + "/pull/" + strconv.Itoa(number)
}

// Labels implements forge.Forge.
func (f *Fake) Labels(_ context.Context, _, _ string, number int) ([]string, error) {
	return f.PRLabels[number], nil
}

// AddLabels implements forge.Forge: it adds to the existing label set,
// never replacing it.
func (f *Fake) AddLabels(_ context.Context, owner, repo string, number int, labels []string) error {
	f.AddLabelsCalls = append(f.AddLabelsCalls, AddLabelsCall{Owner: owner, Repo: repo, Number: number, Labels: labels})
	current := f.PRLabels[number]
	for _, l := range labels {
		if !slices.Contains(current, l) {
			current = append(current, l)
		}
	}
	f.setPRLabels(number, current)
	return nil
}

// SetLabels implements forge.Forge.
func (f *Fake) SetLabels(_ context.Context, owner, repo string, number int, labels []string) error {
	if f.SetLabelsErr != nil {
		return f.SetLabelsErr
	}
	f.SetLabelsCalls = append(f.SetLabelsCalls, SetLabelsCall{Owner: owner, Repo: repo, Number: number, Labels: labels})
	f.setPRLabels(number, labels)
	return nil
}

// RepositoryLabels implements forge.Forge.
func (f *Fake) RepositoryLabels(_ context.Context, _, _ string) ([]string, error) {
	if f.RepoLabelsErr != nil {
		return nil, f.RepoLabelsErr
	}
	return f.RepoLabels, nil
}

// CreateLabel implements forge.Forge.
func (f *Fake) CreateLabel(_ context.Context, owner, repo, name, color, description string) error {
	if f.CreateLabelErr != nil {
		return f.CreateLabelErr
	}
	f.CreateLabelCalls = append(f.CreateLabelCalls, CreateLabelCall{Owner: owner, Repo: repo, Name: name, Color: color, Description: description})
	return nil
}

// DefaultBranch implements forge.Forge.
func (f *Fake) DefaultBranch(_ context.Context, _, _ string) (string, error) {
	if f.DefaultBranchErr != nil {
		return "", f.DefaultBranchErr
	}
	return f.defaultBranch(), nil
}

// defaultBranch is DefaultBranchName, "main" when it is empty.
func (f *Fake) defaultBranch() string {
	if f.DefaultBranchName == "" {
		return "main"
	}
	return f.DefaultBranchName
}

// CreateTag implements forge.Forge.
func (f *Fake) CreateTag(_ context.Context, owner, repo, tag, sha string) error {
	if f.ExistingTags[tag] {
		return forge.ErrTagExists
	}
	f.CreatedTags = append(f.CreatedTags, CreateTagCall{Owner: owner, Repo: repo, Tag: tag, SHA: sha})
	return nil
}

// TagExists implements forge.Forge.
func (f *Fake) TagExists(_ context.Context, _, _, tag string) (bool, error) {
	if f.TagExistsErr != nil {
		return false, f.TagExistsErr
	}
	return f.ExistingTags[tag], nil
}

// TagCommit implements forge.Forge: the TagSHAs entry, else the commit of
// the recorded CreateTag call. A tag that is only in ExistingTags has no
// known commit, so the error names the missing entry.
func (f *Fake) TagCommit(_ context.Context, _, _, tag string) (string, error) {
	if sha, ok := f.TagSHAs[tag]; ok {
		return sha, nil
	}
	for _, c := range f.CreatedTags {
		if c.Tag == tag {
			return c.SHA, nil
		}
	}
	if f.ExistingTags[tag] {
		return "", fmt.Errorf("forgetest: tag %s is in ExistingTags without a TagSHAs entry", tag)
	}
	return "", forge.ErrTagNotFound
}

// Tags implements forge.Forge over ExistingTags and CreatedTags, sorted.
func (f *Fake) Tags(_ context.Context, _, _, prefix string) ([]string, error) {
	var names []string
	for name, ok := range f.ExistingTags {
		if ok && strings.HasPrefix(name, prefix) {
			names = append(names, name)
		}
	}
	for _, c := range f.CreatedTags {
		if strings.HasPrefix(c.Tag, prefix) {
			names = append(names, c.Tag)
		}
	}
	slices.Sort(names)
	return slices.Compact(names), nil
}

// MoveTag implements forge.Forge.
func (f *Fake) MoveTag(_ context.Context, owner, repo, tag, sha string) error {
	if f.MoveTagErr != nil {
		return f.MoveTagErr
	}
	f.MovedTags = append(f.MovedTags, MoveTagCall{Owner: owner, Repo: repo, Tag: tag, SHA: sha})
	return nil
}

// CreateRelease implements forge.Forge.
func (f *Fake) CreateRelease(
	_ context.Context, owner, repo, tag, target, name, body string, prerelease, draft bool,
) (forge.Release, error) {
	if err, ok := f.CreateReleaseErrs[tag]; ok {
		return forge.Release{}, err
	}
	if f.ExistingReleases[tag] {
		return forge.Release{}, forge.ErrReleaseExists
	}
	f.CreatedReleases = append(
		f.CreatedReleases,
		CreateReleaseCall{Owner: owner, Repo: repo, Tag: tag, Target: target, Name: name, Body: body, Prerelease: prerelease, Draft: draft},
	)
	if f.ReleaseDrafts == nil {
		f.ReleaseDrafts = map[string]bool{}
	}
	f.ReleaseDrafts[tag] = draft
	return f.release(owner, repo, tag, draft), nil
}

// Release implements forge.Forge. A tag in ExistingReleases and not in
// ReleaseDrafts is a published release.
func (f *Fake) Release(_ context.Context, owner, repo, tag string) (forge.Release, error) {
	f.IsReleaseDraftCalls = append(f.IsReleaseDraftCalls, tag)
	draft, ok := f.ReleaseDrafts[tag]
	if !ok && !f.ExistingReleases[tag] {
		return forge.Release{}, forge.ErrReleaseNotFound
	}
	return f.release(owner, repo, tag, draft), nil
}

// release returns tag's release with the addresses GitHub gives one: the
// web page under its tag and the upload template under its numeric id,
// assigned in the order the fake first sees each tag, from 9001 on.
func (f *Fake) release(owner, repo, tag string, draft bool) forge.Release {
	if f.releaseIDs == nil {
		f.releaseIDs = map[string]int{}
	}
	id, ok := f.releaseIDs[tag]
	if !ok {
		id = 9001 + len(f.releaseIDs)
		f.releaseIDs[tag] = id
	}
	return forge.Release{
		Draft:     draft,
		HTMLURL:   "https://github.com/" + owner + "/" + repo + "/releases/tag/" + tag,
		UploadURL: "https://uploads.github.com/repos/" + owner + "/" + repo + "/releases/" + strconv.Itoa(id) + "/assets{?name,label}",
	}
}

// MergeCommit implements forge.Forge.
func (f *Fake) MergeCommit(_ context.Context, _, _ string, number int, _ string) (string, error) {
	if f.NotOnBranch[number] {
		return "", forge.ErrNotOnBranch
	}
	return f.MergeCommits[number], nil
}

// CreateComment implements forge.Forge.
func (f *Fake) CreateComment(_ context.Context, owner, repo string, number int, body string) error {
	if f.CreateCommentErr != nil {
		return f.CreateCommentErr
	}
	f.CreatedComments = append(f.CreatedComments, CreateCommentCall{Owner: owner, Repo: repo, Number: number, Body: body})
	return nil
}

// CommitBranch implements forge.Forge, creating objects in GitDir without
// publishing a branch. The command layer uses the same transport as production.
func (f *Fake) CommitBranch(ctx context.Context, owner, repo string, c forge.BranchCommit) (string, error) {
	f.CommitBranchCalls = append(f.CommitBranchCalls, CommitBranchCall{Owner: owner, Repo: repo, Commit: c})
	if f.CommitBranchErr != nil {
		return "", f.CommitBranchErr
	}
	if f.GitDir == "" {
		return fmt.Sprintf("%040x", len(f.CommitBranchCalls)), nil
	}
	return commitInto(ctx, f.GitDir, c)
}

// CommitSignature implements forge.Forge: verified, reason "valid",
// unless Unsigned is set, then unverified with reason "unsigned".
func (f *Fake) CommitSignature(_ context.Context, _, _, sha string) (forge.Signature, error) {
	f.CommitSignatureCalls = append(f.CommitSignatureCalls, sha)
	if f.CommitSignatureErr != nil {
		return forge.Signature{}, f.CommitSignatureErr
	}
	if f.Unsigned {
		return forge.Signature{Verified: false, Reason: "unsigned"}, nil
	}
	return forge.Signature{Verified: true, Reason: "valid"}, nil
}

// CompareURL implements forge.Forge, in the shape GitHub's compare view
// has: "https://github.com/<owner>/<repo>/compare/<base>...<head>".
func (f *Fake) CompareURL(owner, repo, base, head string) string {
	return "https://github.com/" + owner + "/" + repo + "/compare/" + base + "..." + head
}

// CommitURL implements forge.Forge, in the shape GitHub's commit page has:
// "https://github.com/<owner>/<repo>/commit/<sha>".
func (f *Fake) CommitURL(owner, repo, sha string) string {
	return "https://github.com/" + owner + "/" + repo + "/commit/" + sha
}

// IssueURL implements forge.Forge, in the shape GitHub's issue page has:
// "https://github.com/<owner>/<repo>/issues/<number>".
func (f *Fake) IssueURL(owner, repo string, number int) string {
	return "https://github.com/" + owner + "/" + repo + "/issues/" + strconv.Itoa(number)
}

// GenerateReleaseNotes implements forge.Forge: ReleaseNotes for tag,
// or ReleaseNotesErr when it is set. A tag without configured notes gets
// GitHub's shape for a release with no pull request in it.
func (f *Fake) GenerateReleaseNotes(_ context.Context, owner, repo, tag, previousTag, target string) (string, error) {
	f.GeneratedReleaseNotes = append(f.GeneratedReleaseNotes, GenerateReleaseNotesCall{
		Owner: owner, Repo: repo, Tag: tag, PreviousTag: previousTag, Target: target,
	})
	if f.ReleaseNotesErr != nil {
		return "", f.ReleaseNotesErr
	}
	if notes, ok := f.ReleaseNotes[tag]; ok {
		return notes, nil
	}
	return "**Full Changelog**: " + f.CompareURL(owner, repo, previousTag, tag), nil
}

func (f *Fake) setPRLabels(number int, labels []string) {
	if f.PRLabels == nil {
		f.PRLabels = map[int][]string{}
	}
	f.PRLabels[number] = labels
}
