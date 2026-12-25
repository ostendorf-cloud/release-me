// Copyright 2026 Simon Ostendorf
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	stdpath "path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/ostendorf-cloud/release-me/internal/changelog"
	"github.com/ostendorf-cloud/release-me/internal/config"
	"github.com/ostendorf-cloud/release-me/internal/forge"
	forgegitlab "github.com/ostendorf-cloud/release-me/internal/forge/gitlab"
	"github.com/ostendorf-cloud/release-me/internal/history"
	tagrelease "github.com/ostendorf-cloud/release-me/internal/release"
	"github.com/ostendorf-cloud/release-me/internal/releasepr"
	"github.com/ostendorf-cloud/release-me/internal/updater"
	"github.com/ostendorf-cloud/release-me/internal/version"
)

// noUserFacingChangesLine is rendered under the changelog heading when a
// release has no visible entry, every one of them a hidden type, so the
// version bump stays visible instead of leaving a bare heading.
const noUserFacingChangesLine = "- Version bump without user facing changes."

// compareRef is the local ref the release branch's current remote tip is
// fetched into, so its content can be read with "git show" without
// disturbing any real remote-tracking ref.
const compareRef = "refs/release-me/compare"

// runPR implements the pr command: it creates or updates the release pull
// request for every configured component or the one named with
// --component.
func runPR(args []string, stdout, stderr io.Writer) int {
	verbose, dryRun, component, ok := parseWriteFlags("pr", args, stderr)
	if !ok {
		return 2
	}

	out := &runOutputs{}
	ctx := withOutputs(context.Background(), out)
	ctx, dir, cfg, f, logger, err := setup(ctx, stderr, verbose)
	if err != nil {
		fmt.Fprintf(stderr, "%v\n", err)
		return 1
	}
	if err := rejectComponentForLocked(cfg, component); err != nil {
		fmt.Fprintf(stderr, "release-me: %v\n", err)
		return 2
	}
	if err := rejectComponentForShared(cfg, component); err != nil {
		fmt.Fprintf(stderr, "release-me: %v\n", err)
		return 2
	}

	components, err := resolveComponents(cfg, component)
	if err != nil {
		fmt.Fprintf(stderr, "%v\n", err)
		return 1
	}
	return finishWrite(stderr, components, out, doPR(ctx, dir, cfg, component, f, logger, dryRun, stdout))
}

// doPR is proposeReleases for pr and run. A checkout the base branch moved on
// from is no failure for them: after two quick merges the job of the older
// one gets there, and the job of the newer one writes the proposal. doPR
// prints one line and succeeds, so run goes on to release.
func doPR(ctx context.Context, dir string, cfg config.Config, component string, f forge.Forge, logger *slog.Logger, dryRun bool, stdout io.Writer) error {
	err := proposeReleases(ctx, dir, cfg, component, f, logger, dryRun, stdout)
	var stale *staleCheckoutError
	if errors.As(err, &stale) {
		fmt.Fprintln(stdout, stale)
		return nil
	}
	return err
}

// proposeReleases creates or updates the release pull request for every
// component component resolves to. The pending, tagged and extra labels
// and the base branch are checked once, shared by every component: a label
// absent from the repository is created, by default, before any component
// writes anything; a failure there, creating a label or anything else,
// stops the same way. A dry run creates no label and prints the ones it
// would create. It returns a *staleCheckoutError where the base branch
// moved on.
func proposeReleases(ctx context.Context, dir string, cfg config.Config, component string, f forge.Forge, logger *slog.Logger, dryRun bool, stdout io.Writer) error {
	warnIgnoredAuthor(cfg, logger)
	owner, repoName, err := history.Remote(ctx, dir)
	if err != nil {
		return fmt.Errorf("release-me: origin remote: %w", err)
	}

	components, err := resolveComponents(cfg, component)
	if err != nil {
		return err
	}
	multi := len(components) > 1

	if err := rejectSharedChangelogs(ctx, dir, cfg); err != nil {
		return err
	}

	// The pending and tagged labels must exist before anything is written,
	// the same check doCheck runs: with "labels.create-missing" at its
	// default true, a label absent from the repository is created here
	// instead of stopping the run; "labels.create-missing: false" restores
	// stopping with every missing label named. A dry run only reads them.
	checkLabels := ensureLabels
	if dryRun {
		checkLabels = missingLabels
	}
	missing, unauthorized, err := checkLabels(ctx, f, owner, repoName, cfg)
	if err != nil {
		if unauthorized {
			return fmt.Errorf("release-me: token rejected by the forge: %w", err)
		}
		return fmt.Errorf("release-me: check labels: %w", err)
	}
	if dryRun && cfg.Labels.CreateMissing {
		for _, name := range missing {
			fmt.Fprintf(stdout, "would create label %q\n", name)
		}
		missing = nil
	}
	if len(missing) > 0 {
		return fmt.Errorf("release-me: label(s) do not exist on the repository: %s", strings.Join(missing, ", "))
	}

	base, err := resolveBaseBranch(ctx, f, dir, owner, repoName)
	if err != nil {
		return err
	}
	cfg, err = withTokenSignoff(ctx, cfg, f)
	if err != nil {
		return err
	}

	switch {
	case cfg.Versioning == config.VersioningLocked:
		return doPRLocked(ctx, dir, cfg, owner, repoName, base, f, logger, dryRun, stdout)
	case sharedOutsideLocked(cfg):
		return doPRShared(ctx, dir, cfg, owner, repoName, base, f, logger, dryRun, stdout)
	case cfg.Versioning == config.VersioningLinked:
		return doPRLinked(ctx, dir, cfg, components, owner, repoName, base, f, logger, dryRun, multi, stdout)
	default:
		// Every release is computed before the first pull request is
		// written, so the reads computeReleases caches never span a write.
		results, err := computeReleases(ctx, dir, cfg, components, owner, repoName, f, logger)
		if err != nil {
			return err
		}
		for _, r := range results {
			if !r.released {
				printLine(stdout, r.comp.Name, multi, "nothing to release")
				continue
			}
			if err := doPRComponent(ctx, dir, cfg, r.comp, []string{r.comp.TagPrefix}, r.rel, owner, repoName, base, f, logger, dryRun, multi, stdout); err != nil {
				return err
			}
		}
		return nil
	}
}

// rejectSharedChangelogs refuses two components whose changelog paths lead
// to one file through symlinks: the section of one would replace the other.
// config cannot check this, as it takes the git tree to resolve a link. All
// components count, not only those of this run, so the error does not come
// and go between runs.
func rejectSharedChangelogs(ctx context.Context, dir string, cfg config.Config) error {
	written := map[string]config.ResolvedComponent{}
	for _, comp := range cfg.Resolve() {
		if comp.SkipChangelog {
			continue
		}
		target, err := releaseFileTarget(ctx, dir, comp.ChangelogPath)
		var refusal *pathRefusal
		if errors.As(err, &refusal) {
			// Reported when that changelog is written.
			continue
		}
		if err != nil {
			return fmt.Errorf("release-me: component %s: %w", comp.Name, err)
		}
		if first, ok := written[target]; ok {
			return fmt.Errorf("release-me: component %q and %q write the same changelog: %s and %s both lead to %s",
				first.Name, comp.Name, first.ChangelogPath, comp.ChangelogPath, target)
		}
		written[target] = comp
	}
	return nil
}

// doPRLinked creates or updates the release pull request for every
// component that has its own entries since its own last tag, at the
// family's shared version: the highest version any component in the
// family carries, bumped by the highest bump type among the changed
// components. An unchanged component is left untouched, same as
// VersioningIndependent reports "nothing to release" for one.
func doPRLinked(
	ctx context.Context, dir string, cfg config.Config, components []config.ResolvedComponent, owner, repoName, base string,
	f forge.Forge, logger *slog.Logger, dryRun, multi bool, stdout io.Writer,
) error {
	members, err := gatherFamily(ctx, dir, cfg, owner, repoName, f, logger)
	if err != nil {
		return err
	}
	releases, released := familyReleases(cfg, members, logger)
	prefixes := familyTagPrefixes(members)

	for _, comp := range components {
		rel, ok := releases[comp.Name]
		if !released || !ok {
			printLine(stdout, comp.Name, multi, "nothing to release")
			continue
		}
		if err := doPRComponent(ctx, dir, cfg, comp, prefixes, rel, owner, repoName, base, f, logger, dryRun, multi, stdout); err != nil {
			return err
		}
	}
	return nil
}

// doPRComponent creates or updates the release pull request for one
// component. Idempotency is judged on content, not on the rendered title
// and body: the changelog heading's version, its entries (without the
// heading's date) and the bumped files are compared against the release
// branch's current tip. Equal content changes nothing, not even the pull
// request body, unless the notes block itself changed, which updates the
// body alone, no push.
func doPRComponent(
	ctx context.Context, dir string, cfg config.Config, comp config.ResolvedComponent, familyTagPrefixes []string, rel release,
	owner, repoName, base string, f forge.Forge, logger *slog.Logger, dryRun, multi bool, stdout io.Writer,
) error {
	existing, err := openReleasePR(ctx, f, owner, repoName, comp.Branch, base, "component "+comp.Name,
		func(line string) { printLine(stdout, comp.Name, multi, line) }, logger)
	if err != nil {
		return err
	}

	if existing == nil {
		deferral, err := mergedReleaseDeferral(ctx, f, owner, repoName, comp.Branch, base, cfg, logger)
		if err != nil {
			return fmt.Errorf("release-me: component %s: %w", comp.Name, err)
		}
		if deferral != "" {
			printLine(stdout, comp.Name, multi, deferral)
			return nil
		}
	}

	versionStr := rel.version.Version
	entries := rel.entries
	fromTag := rel.fromTag
	versionOverride := ""
	overrideValid := false
	if existing != nil {
		_, last, hasLast, err := history.LastTag(ctx, dir, comp.TagPrefix)
		if err != nil {
			return fmt.Errorf("release-me: component %s: last tag: %w", comp.Name, err)
		}
		versionOverride, versionStr, overrideValid = applyVersionOverride(existing.Body, versionStr, last, hasLast, logger, comp.Name, existing.Number)
		if versionOverride != "" {
			recordOverrideOutcome(ctx, existing.Number, "", overrideValid)
		}
	}
	if existing != nil && !overrideValid {
		preType, isPre, err := selectPreReleaseType(existing.Labels, cfg.Labels)
		if err != nil {
			return fmt.Errorf("release-me: component %s: pull request #%d: %w", comp.Name, existing.Number, err)
		}
		if isPre {
			versionStr, entries, fromTag, err = preReleaseEntries(ctx, f, dir, cfg, comp, familyTagPrefixes, owner, repoName, rel, preType, logger)
			if err != nil {
				return fmt.Errorf("release-me: component %s: %w", comp.Name, err)
			}
		}
	}

	tag := comp.TagPrefix + versionStr
	entriesBody, err := sectionBody(ctx, f, dir, owner, repoName, comp, entries, rel.options, tag, fromTag, true)
	if err != nil {
		return err
	}
	link := compareURL(f, owner, repoName, fromTag, tag)
	update := changelogUpdate{
		path: comp.ChangelogPath, version: versionStr, entriesBody: entriesBody, compareURL: link, skip: comp.SkipChangelog,
	}
	plan, err := planReleaseBranch(ctx, dir, []changelogUpdate{update}, filesAt(comp.Files, versionStr), comp.Branch)
	if err != nil {
		return fmt.Errorf("release-me: component %s: %w", comp.Name, err)
	}
	defer plan.cleanup(ctx)
	plan.requireSignoff(ctx, cfg.Signoff)
	plan.requireRebase(ctx, cfg.ReleasePullRequestRebase)

	notes := ""
	if existing != nil {
		notes, _ = releasepr.ExtractNotes(existing.Body)
	}

	date := time.Now()
	if existing != nil && !plan.changed {
		if d, ok := releasepr.ExtractDate(existing.Body, cfg.ChangelogStyle.DateFormat); ok {
			date = d
		}
	}
	section := changelog.RenderHeading(versionStr, date, link, cfg.ChangelogStyle.DateFormat) + "\n\n" + entriesBody + "\n"

	title, err := renderTitle(cfg.TitlePatterns(),
		releasepr.TitleValues{Version: versionStr, Component: comp.Name, Branch: base}, "component "+comp.Name)
	if err != nil {
		return err
	}
	body := cfg.Frame().Wrap(releasepr.Body(versionStr, tag, bodyGuide(cfg), notes, versionOverride, section)+
		releasepr.TitlePatternMarker(cfg.TitlePatterns()[0], releasepr.TitlePerComponent)) +
		releasepr.DateMarker(date, cfg.ChangelogStyle.DateFormat)

	switch {
	case existing != nil && !plan.changed && body == existing.Body && title == existing.Title:
		if err := restorePendingLabel(ctx, f, owner, repoName, *existing, cfg.Labels.Pending, dryRun,
			func() error {
				if err := plan.checkBase(ctx, base); err != nil {
					return fmt.Errorf("release-me: component %s: %w", comp.Name, err)
				}
				return nil
			},
			func(line string) { printLine(stdout, comp.Name, multi, line) }); err != nil {
			return err
		}
		recordPR(ctx, dryRun, *existing, comp.Branch, []string{comp.Name})
		printLine(stdout, comp.Name, multi, "release pull request up to date")
		return nil

	case existing != nil && !plan.changed:
		// The content that would land on the branch did not change, only
		// the notes block or another free-text part of the body did: there
		// is nothing to push.
		if dryRun {
			printLine(stdout, comp.Name, multi, fmt.Sprintf("would update %s", title))
			return nil
		}
		if err := plan.checkBase(ctx, base); err != nil {
			return fmt.Errorf("release-me: component %s: %w", comp.Name, err)
		}
		updated, err := f.UpdatePullRequest(ctx, owner, repoName, existing.Number, title, body)
		if err != nil {
			return fmt.Errorf("release-me: component %s: update release pull request #%d: %w", comp.Name, existing.Number, err)
		}
		if err := ensurePendingLabel(ctx, f, owner, repoName, existing.Number, existing.Labels, cfg.Labels.Pending); err != nil {
			return err
		}
		recordPR(ctx, dryRun, updated, comp.Branch, []string{comp.Name})
		printLine(stdout, comp.Name, multi, fmt.Sprintf("updated %s", title))
		return nil

	default:
		action := "create"
		if existing != nil {
			action = "update"
		}
		if dryRun {
			printLine(stdout, comp.Name, multi, fmt.Sprintf("would %s %s", action, title))
			return nil
		}

		if err := plan.write(ctx, cfg, f, owner, repoName, base, existing, comp.Branch, date, releasepr.CommitMessage(title, cfg.Signoff), cfg.TitlePatterns(), logger); err != nil {
			return fmt.Errorf("release-me: component %s: %w", comp.Name, err)
		}

		if existing == nil {
			created, err := f.CreatePullRequest(ctx, owner, repoName, base, comp.Branch, title, body, cfg.Labels.Opened(), cfg.ReleasePullRequestDraft)
			if err != nil {
				return fmt.Errorf(
					"release-me: component %s: create release pull request: pushed branch %s but the pull request failed: %w",
					comp.Name, comp.Branch, err,
				)
			}
			recordPR(ctx, dryRun, created, comp.Branch, []string{comp.Name})
			printLine(stdout, comp.Name, multi, fmt.Sprintf("created %s", title))
			return nil
		}
		updated, err := f.UpdatePullRequest(ctx, owner, repoName, existing.Number, title, body)
		if err != nil {
			return fmt.Errorf(
				"release-me: component %s: update release pull request #%d: pushed branch %s but the update failed: %w",
				comp.Name, existing.Number, comp.Branch, err,
			)
		}
		if err := ensurePendingLabel(ctx, f, owner, repoName, existing.Number, existing.Labels, cfg.Labels.Pending); err != nil {
			return err
		}
		recordPR(ctx, dryRun, updated, comp.Branch, []string{comp.Name})
		printLine(stdout, comp.Name, multi, fmt.Sprintf("updated %s", title))
		return nil
	}
}

// doPRLocked creates or updates the one release pull request a locked
// family shares, branch "release-me/main": every configured component
// bumped to the family's shared version and released together, changed or
// not, each with its own CHANGELOG.md section and its own named section
// inside the combined pull request body.
func doPRLocked(
	ctx context.Context, dir string, cfg config.Config, owner, repoName, base string,
	f forge.Forge, logger *slog.Logger, dryRun bool, stdout io.Writer,
) error {
	members, err := gatherFamily(ctx, dir, cfg, owner, repoName, f, logger)
	if err != nil {
		return err
	}
	releases, released := familyReleases(cfg, members, logger)
	if !released {
		fmt.Fprintln(stdout, "nothing to release")
		return nil
	}

	branch := members[0].comp.Branch
	names := make([]string, 0, len(members))
	for _, m := range members {
		names = append(names, m.comp.Name)
	}

	existing, err := openReleasePR(ctx, f, owner, repoName, branch, base, "locked family",
		func(line string) { fmt.Fprintln(stdout, line) }, logger)
	if err != nil {
		return err
	}

	if existing == nil {
		deferral, err := mergedReleaseDeferral(ctx, f, owner, repoName, branch, base, cfg, logger)
		if err != nil {
			return fmt.Errorf("release-me: locked family: %w", err)
		}
		if deferral != "" {
			fmt.Fprintln(stdout, deferral)
			return nil
		}
	}

	versionStr := ""
	for _, rel := range releases {
		versionStr = rel.version.Version
		break
	}

	versionOverride := ""
	overrideValid := false
	if existing != nil {
		last, hasLast := familyLastVersion(members)
		versionOverride, versionStr, overrideValid = applyVersionOverride(existing.Body, versionStr, last, hasLast, logger, "locked family", existing.Number)
		if versionOverride != "" {
			recordOverrideOutcome(ctx, existing.Number, "", overrideValid)
		}
	}
	if existing != nil && !overrideValid {
		preType, isPre, err := selectPreReleaseType(existing.Labels, cfg.Labels)
		if err != nil {
			return fmt.Errorf("release-me: locked family: pull request #%d: %w", existing.Number, err)
		}
		if isPre {
			versionStr, releases, err = lockedPreReleaseEntries(ctx, f, dir, cfg, members, owner, repoName, releases, preType, logger)
			if err != nil {
				return fmt.Errorf("release-me: locked family: %w", err)
			}
		}
	}

	// Every component releases at versionStr in a locked family, so a
	// workspace dependency adds no member, only the manifest updates and
	// the entries naming them.
	var depFiles []fileUpdate
	var depEntries map[string][]changelog.Entry
	if len(cfg.Workspaces) > 0 {
		all := make([]config.ResolvedComponent, 0, len(members))
		versions := make(map[string]string, len(members))
		for _, m := range members {
			all = append(all, m.comp)
			versions[m.comp.Name] = versionStr
		}
		manifests, err := readWorkspace(ctx, dir, cfg, all)
		if err != nil {
			return err
		}
		depFiles, depEntries, err = workspaceUpdates(cfg, manifests, versions, logger)
		if err != nil {
			return err
		}
	}

	changelogs := make([]changelogUpdate, 0, len(members))
	bodyParts := make([]releasepr.ComponentChangelog, 0, len(members))
	var files []fileUpdate
	for _, m := range members {
		var entries []changelog.Entry
		if rel, ok := releases[m.comp.Name]; ok {
			entries = rel.entries
		}
		entries = append(slices.Clone(entries), depEntries[m.comp.Name]...)
		entriesBody, err := sectionBody(ctx, f, dir, owner, repoName, m.comp, entries, changelogOptions(m.comp),
			m.comp.TagPrefix+versionStr, releases[m.comp.Name].fromTag, true)
		if err != nil {
			return err
		}
		changelogs = append(changelogs, changelogUpdate{
			path: m.comp.ChangelogPath, version: versionStr, entriesBody: entriesBody,
			compareURL: compareURL(f, owner, repoName, releases[m.comp.Name].fromTag, m.comp.TagPrefix+versionStr),
			skip:       m.comp.SkipChangelog,
		})
		bodyParts = append(bodyParts, releasepr.ComponentChangelog{Name: m.comp.Name, Version: versionStr, Section: entriesBody})
		files = append(files, filesAt(m.comp.Files, versionStr)...)
	}
	files = append(files, depFiles...)

	plan, err := planReleaseBranch(ctx, dir, changelogs, files, branch)
	if err != nil {
		return fmt.Errorf("release-me: locked family: %w", err)
	}
	defer plan.cleanup(ctx)
	plan.requireSignoff(ctx, cfg.Signoff)
	plan.requireRebase(ctx, cfg.ReleasePullRequestRebase)

	notes := ""
	if existing != nil {
		notes, _ = releasepr.ExtractNotes(existing.Body)
	}
	date := time.Now()
	if existing != nil && !plan.changed {
		if d, ok := releasepr.ExtractDate(existing.Body, cfg.ChangelogStyle.DateFormat); ok {
			date = d
		}
	}
	// The combined heading stays unlinked: every component carries a tag
	// of its own, so there is no one compare view for the family. Each
	// component's own CHANGELOG.md heading links its own.
	section := changelog.RenderHeading(versionStr, date, "", cfg.ChangelogStyle.DateFormat) + "\n\n" +
		releasepr.RenderComponents(releasepr.Layout(cfg.ReleasePullRequestLayout), bodyParts) + "\n"

	tags := make([]string, 0, len(members))
	for _, m := range members {
		tags = append(tags, m.comp.TagPrefix+versionStr)
	}

	title, err := renderTitle(cfg.SharedTitlePatterns(),
		releasepr.TitleValues{Version: versionStr, Components: names, Branch: base}, "locked family")
	if err != nil {
		return err
	}
	body := cfg.Frame().Wrap(releasepr.Body(versionStr, strings.Join(tags, ", "), bodyGuide(cfg), notes, versionOverride, section)+
		releasepr.TitlePatternMarker(cfg.SharedTitlePatterns()[0], cfg.SharedTitleKind())) +
		releasepr.DateMarker(date, cfg.ChangelogStyle.DateFormat)

	return publishSharedPR(ctx, cfg, f, owner, repoName, base, branch, "locked family", names, existing, plan, date, title, body, logger, dryRun, stdout)
}

// publishSharedPR creates, updates or leaves alone the one release pull
// request every component shares, on branch, the same three outcomes
// doPRComponent decides for one component's own: up to date, a body only
// update with no push, or a push followed by the create or update. who
// names the locked family or the shared release pull request in an error;
// components names every component the pull request releases.
func publishSharedPR(
	ctx context.Context, cfg config.Config, f forge.Forge, owner, repoName, base, branch, who string, components []string,
	existing *forge.PullRequest, plan *releasePlan, date time.Time, title, body string, logger *slog.Logger, dryRun bool, stdout io.Writer,
) error {
	switch {
	case existing != nil && !plan.changed && body == existing.Body && title == existing.Title:
		if err := restorePendingLabel(ctx, f, owner, repoName, *existing, cfg.Labels.Pending, dryRun,
			func() error {
				if err := plan.checkBase(ctx, base); err != nil {
					return fmt.Errorf("release-me: %s: %w", who, err)
				}
				return nil
			},
			func(line string) { fmt.Fprintln(stdout, line) }); err != nil {
			return err
		}
		recordPR(ctx, dryRun, *existing, branch, components)
		fmt.Fprintln(stdout, "release pull request up to date")
		return nil

	case existing != nil && !plan.changed:
		if dryRun {
			fmt.Fprintf(stdout, "would update %s\n", title)
			return nil
		}
		if err := plan.checkBase(ctx, base); err != nil {
			return fmt.Errorf("release-me: %s: %w", who, err)
		}
		updated, err := f.UpdatePullRequest(ctx, owner, repoName, existing.Number, title, body)
		if err != nil {
			return fmt.Errorf("release-me: %s: update release pull request #%d: %w", who, existing.Number, err)
		}
		if err := ensurePendingLabel(ctx, f, owner, repoName, existing.Number, existing.Labels, cfg.Labels.Pending); err != nil {
			return err
		}
		recordPR(ctx, dryRun, updated, branch, components)
		fmt.Fprintf(stdout, "updated %s\n", title)
		return nil

	default:
		action := "create"
		if existing != nil {
			action = "update"
		}
		if dryRun {
			fmt.Fprintf(stdout, "would %s %s\n", action, title)
			return nil
		}

		if err := plan.write(ctx, cfg, f, owner, repoName, base, existing, branch, date, releasepr.CommitMessage(title, cfg.Signoff), cfg.SharedTitlePatterns(), logger); err != nil {
			return fmt.Errorf("release-me: %s: %w", who, err)
		}

		if existing == nil {
			created, err := f.CreatePullRequest(ctx, owner, repoName, base, branch, title, body, cfg.Labels.Opened(), cfg.ReleasePullRequestDraft)
			if err != nil {
				return fmt.Errorf(
					"release-me: %s: create release pull request: pushed branch %s but the pull request failed: %w", who, branch, err,
				)
			}
			recordPR(ctx, dryRun, created, branch, components)
			fmt.Fprintf(stdout, "created %s\n", title)
			return nil
		}
		updated, err := f.UpdatePullRequest(ctx, owner, repoName, existing.Number, title, body)
		if err != nil {
			return fmt.Errorf(
				"release-me: %s: update release pull request #%d: pushed branch %s but the update failed: %w",
				who, existing.Number, branch, err,
			)
		}
		if err := ensurePendingLabel(ctx, f, owner, repoName, existing.Number, existing.Labels, cfg.Labels.Pending); err != nil {
			return err
		}
		recordPR(ctx, dryRun, updated, branch, components)
		fmt.Fprintf(stdout, "updated %s\n", title)
		return nil
	}
}

// lockedPreReleaseEntries recomputes, for a locked family's open pull
// request carrying a pre-release type label, the pre-release version
// shared by every component and the entries each one renders: the shared
// counter scans every component's own tag prefix, and each component's own
// entries are restricted to those since its own previous pre-release tag,
// the same rule preReleaseEntries applies to one component.
func lockedPreReleaseEntries(
	ctx context.Context, f forge.Forge, dir string, cfg config.Config, members []familyMember, owner, repoName string,
	releases map[string]release, preType string, logger *slog.Logger,
) (versionStr string, out map[string]release, err error) {
	prefixes := familyTagPrefixes(members)
	out = make(map[string]release, len(releases))
	for _, m := range members {
		rel, ok := releases[m.comp.Name]
		if !ok {
			continue
		}
		vStr, entries, fromTag, err := preReleaseEntries(ctx, f, dir, cfg, m.comp, prefixes, owner, repoName, rel, preType, logger)
		if err != nil {
			return "", nil, fmt.Errorf("component %s: %w", m.comp.Name, err)
		}
		versionStr = vStr
		out[m.comp.Name] = release{
			version: version.Result{Version: vStr, Bump: rel.version.Bump, Reason: rel.version.Reason},
			entries: entries, options: changelogOptions(m.comp), fromTag: fromTag,
		}
	}
	return versionStr, out, nil
}

// mergedReleaseDeferral returns a message when branch carries a closed,
// merged pull request still carrying every one of the pending labels, or a
// tagged release whose deferred tag is absent. An empty message means a new
// release pull request may be opened. Only the newest merged, tagged pull
// request is probed for a missing deferred tag, keeping remote lookups
// bounded as the release history grows.
//
// That probe runs whatever "github-release-draft-until-assets-attach" is set to, because a
// deferred tag can go missing without a draft ever existing: with drafts
// off the release is published right away, and if GitHub then creates no
// tag, nothing local would notice. It costs nothing where no component
// defers its tag, which is the default: unpublishedDeferredRelease skips
// every component with ForceTagCreation on before it makes a single forge
// call.
//
// Only a pull request merged into base, with its commit on base, counts:
// release tags no other one.
//
// The pending labels signal a release already decided, not yet tagged.
// doRelease recognizes the exact same pull request by the exact same
// signal to tag it, so as long as it still carries the label, nothing else
// may release in its place.
//
// This is the case right after a release pull request's merge lands on
// the default branch: that same push's run invocation calls doPR before
// doRelease tags the release, so the pull request is no longer open, and
// history.LastTag, reading the local repository doPR runs against, does
// not see the tag either: CreateTag writes it through the forge API
// alone, never to a local ref, and release-me never fetches mid-run.
// Reordering run to tag first would not help: the same local repository
// stays blind to that tag until the next checkout. Recognizing the
// merged, still pending pull request directly, the same way doRelease
// already does, needs no local git state at all.
func mergedReleaseDeferral(ctx context.Context, f forge.Forge, owner, repoName, branch, base string, cfg config.Config, logger *slog.Logger) (string, error) {
	closed, err := f.PullRequests(ctx, owner, repoName, branch, "closed")
	if err != nil {
		return "", fmt.Errorf("list closed pull requests on %s: %w", branch, err)
	}
	var tagged []forge.PullRequest
	for _, pr := range closed {
		if !pr.Merged {
			continue
		}
		// release refuses this one, so it keeps its labels for good and
		// must not hold back the next release pull request.
		if !tagrelease.MergedInto(pr, base) {
			logger.Debug("merged pull request targets another branch, ignoring it",
				"head", branch, "number", pr.Number, "target", pr.TargetBranch, "base", base)
			continue
		}
		if tagrelease.HasAll(pr.Labels, cfg.Labels.Pending) {
			onBase, err := commitOnBase(ctx, f, owner, repoName, base, pr.Number, logger)
			if err != nil {
				return "", err
			}
			if !onBase {
				continue
			}
			logger.Debug("merged pull request still pending, deferring to release",
				"head", branch, "number", pr.Number)
			return "nothing to release", nil
		}
		if tagrelease.HasAll(pr.Labels, cfg.Labels.Tagged) {
			tagged = append(tagged, pr)
		}
	}
	// Only a component that defers its tag can leave one missing.
	if !slices.ContainsFunc(cfg.Resolve(), func(c config.ResolvedComponent) bool { return !c.ForceTagCreation }) {
		return "", nil
	}
	// The newest tagged pull request release would accept, and only that one.
	slices.SortFunc(tagged, func(a, b forge.PullRequest) int { return b.Number - a.Number })
	for _, pr := range tagged {
		onBase, err := commitOnBase(ctx, f, owner, repoName, base, pr.Number, logger)
		if err != nil {
			return "", err
		}
		if !onBase {
			continue
		}
		deferral, err := unpublishedDeferredRelease(ctx, f, owner, repoName, cfg, pr)
		if err != nil {
			return "", err
		}
		if deferral != "" {
			logger.Debug("merged release has an unpublished deferred tag, deferring to release",
				"head", branch, "number", pr.Number, "deferral", deferral)
		}
		return deferral, nil
	}
	return "", nil
}

// commitOnBase reports whether release would find the commit of the merged
// pull request number on base, see forge.Forge.MergeCommit.
func commitOnBase(ctx context.Context, f forge.Forge, owner, repoName, base string, number int, logger *slog.Logger) (bool, error) {
	_, err := f.MergeCommit(ctx, owner, repoName, number, base)
	if errors.Is(err, forge.ErrNotOnBranch) {
		logger.Debug("merged pull request commit is not on the base branch, ignoring it", "number", number, "base", base)
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("pull request #%d: merge commit: %w", number, err)
	}
	return true, nil
}

// unpublishedDeferredRelease checks the version the merged PR actually
// released, rather than the next version recomputed from a still-missing tag.
// It returns the message the caller prints, or an empty string when a new
// release pull request may be opened.
//
// Two states hold a new pull request back, both of them reachable only
// while the tag a component deferred to the release publish is still
// absent. The first is a release still waiting as a draft: publishing it
// creates the tag, so the next run moves on. A draft is reachable even
// with "github-release-draft-until-assets-attach" off now, because it can have been
// created while that key was still on. The second is a release that
// is already published while its tag is still missing, which is the state
// GitHub is not supposed to leave behind at all: creating a release with a
// target commitish is assumed to create the tag on publish, and that
// assumption is not documented anywhere authoritative, see
// forge/github.CreateRelease. This branch is where a wrong assumption
// surfaces. Nothing reaches it while GitHub does create the tag, because
// TagExists is true then and the loop continues before any release lookup.
//
// Both states defer rather than return an error, because deferring is the
// conservative answer to each of them. It never opens a pull request for a
// version that is already released, a transient race between the publish
// and the tag creation resolves itself on the next run, and an assumption
// that is permanently wrong shows a named, repeated message on every run
// instead of a silent loop that reopens the same release pull request and
// re-releases the same version forever.
func unpublishedDeferredRelease(ctx context.Context, f forge.Forge, owner, repoName string, cfg config.Config, pr forge.PullRequest) (string, error) {
	components := cfg.Resolve()
	names := make([]string, 0, len(components))
	for _, comp := range components {
		names = append(names, comp.Name)
	}
	versions := tagrelease.TitleVersions(pr, names, cfg.TitlePatterns(), cfg.SharedTitlePatterns(), cfg.SharedTitleKind())
	for _, comp := range components {
		v := versions[comp.Name]
		if comp.ForceTagCreation || v == "" {
			continue
		}
		tag := comp.TagPrefix + v
		exists, err := f.TagExists(ctx, owner, repoName, tag)
		if err != nil {
			return "", fmt.Errorf("component %s pull request #%d: check deferred tag %s: %w", comp.Name, pr.Number, tag, err)
		}
		if exists {
			continue
		}
		rel, err := f.Release(ctx, owner, repoName, tag)
		if errors.Is(err, forge.ErrReleaseNotFound) {
			continue
		}
		if err != nil {
			return "", fmt.Errorf("component %s pull request #%d: check deferred draft %s: %w", comp.Name, pr.Number, tag, err)
		}
		if rel.Draft {
			return fmt.Sprintf("waiting for unpublished release %q from pull request #%d; publish or delete its draft to continue", pr.Title, pr.Number), nil
		}
		return fmt.Sprintf(
			"the release from pull request #%d is published but its tag %s does not exist, so GitHub did not create it; "+
				"create %s on the release's target commit, or delete the release so the next run recreates it",
			pr.Number, tag, tag,
		), nil
	}
	return "", nil
}

// resolveBaseBranch reads the repository's default branch from the forge,
// falling back to the "origin" remote's reported HEAD when the forge call
// fails. It never uses the branch currently checked out: on a detached
// HEAD, that would be the literal string "HEAD", not a branch name.
func resolveBaseBranch(ctx context.Context, f forge.Forge, dir, owner, repoName string) (string, error) {
	base, err := f.DefaultBranch(ctx, owner, repoName)
	if err == nil && base != "" {
		return base, nil
	}

	fallback, fallbackErr := history.OriginHEAD(ctx, dir)
	if fallbackErr != nil {
		if err == nil {
			err = fmt.Errorf("the forge returned an empty name")
		}
		return "", fmt.Errorf("release-me: default branch: %w, and the origin HEAD fallback failed: %w", err, fallbackErr)
	}
	return fallback, nil
}

// restorePendingLabel adds the pending labels back to an open release pull
// request that is otherwise up to date and lost one, or a run that failed
// after opening it never set it: without them release would not tag it after
// the merge. check runs before the labels are written, and its error keeps
// them unwritten. print receives the line that says so.
func restorePendingLabel(
	ctx context.Context, f forge.Forge, owner, repoName string, pr forge.PullRequest, pending []string, dryRun bool,
	check func() error, print func(string),
) error {
	if tagrelease.HasAll(pr.Labels, pending) {
		return nil
	}
	if dryRun {
		print(fmt.Sprintf("would add the missing pending label to pull request #%d", pr.Number))
		return nil
	}
	if err := check(); err != nil {
		return err
	}
	if err := ensurePendingLabel(ctx, f, owner, repoName, pr.Number, pr.Labels, pending); err != nil {
		return err
	}
	print(fmt.Sprintf("added the missing pending label to pull request #%d", pr.Number))
	return nil
}

// ensurePendingLabel adds every pending label a pull request does not carry
// yet, never replacing the labels it has.
func ensurePendingLabel(ctx context.Context, f forge.Forge, owner, repoName string, number int, currentLabels, pending []string) error {
	var missing []string
	for _, l := range pending {
		if !slices.Contains(currentLabels, l) {
			missing = append(missing, l)
		}
	}
	if len(missing) == 0 {
		return nil
	}
	if err := f.AddLabels(ctx, owner, repoName, number, missing); err != nil {
		return fmt.Errorf("release-me: add label(s) %q to release pull request #%d: %w", missing, number, err)
	}
	return nil
}

// applyVersionOverride reads the release-me-version fenced block from an
// existing release pull request's body, a write-access commenter's
// "release-as" command or a hand edit, and reports what pr should do with
// it: raw is the block's exact text, read back unchanged so Body can carry
// it through to the re-rendered pull request even when it is unused this
// run; overridden is computed, with raw substituted for it when raw
// parses as a real semantic version strictly greater than last, the
// highest version the component, or the whole locked family, already
// carries a tag at; ok is true exactly then, so the caller skips the
// normal pre-release label handling: the override wins outright over the
// computed bump instead of combining with it. hasLast is false before any
// tag exists at all, in which case any parseable version is accepted.
// The rule is version.ParseForced's, a pre-release value accepted: the
// block is transient, gone once the pull request merges, so it never
// forces the same pre-release twice. who and number name the component
// or locked family and the pull request in the warning logged when raw is
// present but unused this run, never failing it.
func applyVersionOverride(
	body, computed string, last version.Semver, hasLast bool, logger *slog.Logger, who string, number int,
) (raw, overridden string, ok bool) {
	raw, found := releasepr.ExtractVersionOverride(body)
	if !found {
		return "", computed, false
	}
	overridden, ok = checkVersionOverride(raw, computed, last, hasLast, logger, who, number)
	return raw, overridden, ok
}

// checkVersionOverride is applyVersionOverride's decision for one value
// already read out of the block: value, as a version, when it parses and
// is strictly greater than last, ok true; computed otherwise, with the
// reason logged.
func checkVersionOverride(
	value, computed string, last version.Semver, hasLast bool, logger *slog.Logger, who string, number int,
) (overridden string, ok bool) {
	sv, err := version.ParseForced(value, last, hasLast, true)
	switch {
	case errors.Is(err, version.ErrNotAVersion):
		logger.Warn("ignoring a release-me-version override that does not parse as a version",
			"component", who, "number", number, "value", value)
		return computed, false
	case err != nil:
		logger.Warn("ignoring a release-me-version override that is not greater than the last released version",
			"component", who, "number", number, "value", value, "last", last.String())
		return computed, false
	default:
		return sv.String(), true
	}
}

// overrideRecorder collects, for every open release pull request
// proposeReleases touches this run, whether a release-me-version override
// present on its body actually won against the last released version: the
// one decision applyVersionOverride already makes, silently, every run. A
// "release-as" comment command wires one into ctx, through
// withOverrideRecorder, right before calling proposeReleases, so it can
// report accurately on the one pull request it just wrote the override
// onto, instead of assuming the override won whenever proposeReleases
// itself returns no error. The ordinary "pr" command's own run never wires
// one in, so recordOverrideOutcome is a no-op and costs nothing there.
type overrideRecorder struct {
	results map[overrideKey]bool
}

// overrideKey names the override an overrideRecorder entry is about: the
// pull request number, and the component a "<component> X.Y.Z" line in a
// shared release pull request with independent versions names, "" for the
// one version every other release pull request carries.
type overrideKey struct {
	number    int
	component string
}

// overrideRecorderKey is the unexported context key an *overrideRecorder
// is stored under, so only withOverrideRecorder and recordOverrideOutcome
// ever reach it.
type overrideRecorderKey struct{}

// withOverrideRecorder returns ctx carrying rec, read back by every
// recordOverrideOutcome call a run of proposeReleases makes.
func withOverrideRecorder(ctx context.Context, rec *overrideRecorder) context.Context {
	return context.WithValue(ctx, overrideRecorderKey{}, rec)
}

// recordOverrideOutcome records, for pull request number, whether a
// release-me-version override found on its body actually won this run,
// when ctx carries an *overrideRecorder; it does nothing otherwise.
// component is "" except for one component's line in a shared release
// pull request with independent versions.
func recordOverrideOutcome(ctx context.Context, number int, component string, applied bool) {
	rec, ok := ctx.Value(overrideRecorderKey{}).(*overrideRecorder)
	if !ok {
		return
	}
	if rec.results == nil {
		rec.results = make(map[overrideKey]bool)
	}
	rec.results[overrideKey{number: number, component: component}] = applied
}

// changelogUpdate is one component's changelog file path, the version its
// heading names, the entries body (without the heading's date) doPR would
// prepend to it and the compare view its heading links to, "" for none,
// one per component of a shared release branch, exactly one for a
// component's own.
type changelogUpdate struct {
	path        string
	version     string
	entriesBody string
	compareURL  string
	baseline    string
	// bumped is true when a "files" entry updates this changelog too:
	// baseline then holds the updated content.
	bumped bool
	// skip is true for a component with "skip-changelog": the file at
	// path is neither compared nor written, the section still renders
	// into the release pull request body.
	skip bool
}

// fileUpdate is one configured file doPR bumps, with the version it bumps
// it to: the component's own, so components sharing a release branch at
// different versions each bump their own files to their own version.
type fileUpdate struct {
	file    config.File
	version string
	// apply, when set, replaces file.Updater: the update a workspace
	// dependency bump makes to a dependent's manifest, which no configured
	// updater describes. file.Path still names the file; what names the
	// update in an error.
	apply func(content string) (string, error)
	what  string
}

// filesAt pairs every file in files with version.
func filesAt(files []config.File, version string) []fileUpdate {
	out := make([]fileUpdate, 0, len(files))
	for _, f := range files {
		out = append(out, fileUpdate{file: f, version: version})
	}
	return out
}

// releasePlan is the release branch content doPR would write, computed
// against a temporary worktree checked out at dir's HEAD, together with
// whether it differs from what the release branch currently carries.
type releasePlan struct {
	dir        string
	tmp        string
	changelogs []changelogUpdate
	// desiredFiles is the new content per release file, keyed by the path
	// releaseFileTarget resolves the listed one to. A written changelog
	// listed there too is not in it: its new content is the changelog's
	// baseline.
	desiredFiles map[string]string
	changed      bool
	cleanedUp    bool
}

// planReleaseBranch computes the release branch content doPR would write
// for every entry of changelogs and files, and compares it against
// branch's current tip, fetched into compareRef. A branch that does not
// exist on the remote yet is always "changed": there is nothing to compare
// it against. desiredFiles is keyed by the resolved target, so several
// entries naming the same file, by its path or through a symlink, apply one
// after another to the same content, and each one's own key or marker keeps
// its update:
// config refuses two independently versioned components bumping the same
// key, or both a marker, in one file, and in locked and linked versioning
// every entry carries the same version, so no entry overwrites another's.
// A written changelog that files name too takes the updated content as its
// baseline, so write prepends the section to it and both edits land. The
// update runs first, so an updater never rewrites the new section.
func planReleaseBranch(ctx context.Context, dir string, changelogs []changelogUpdate, files []fileUpdate, branch string) (*releasePlan, error) {
	tmp, err := os.MkdirTemp("", "release-me-pr-")
	if err != nil {
		return nil, fmt.Errorf("release-me: temporary worktree: %w", err)
	}
	plan := &releasePlan{dir: dir, tmp: tmp}

	if err := gitRun(ctx, dir, "worktree", "add", "--detach", "--quiet", tmp, "HEAD"); err != nil {
		_ = os.RemoveAll(tmp)
		return nil, fmt.Errorf("release-me: add worktree: %w", err)
	}

	plan.changelogs = make([]changelogUpdate, len(changelogs))
	for i, c := range changelogs {
		if c.skip {
			plan.changelogs[i] = c
			continue
		}
		baseline, _, err := readStored(ctx, tmp, c.path)
		if err != nil {
			plan.cleanup(ctx)
			return nil, fmt.Errorf("release-me: read %s: %w", c.path, err)
		}
		c.baseline = baseline
		plan.changelogs[i] = c
	}

	plan.desiredFiles = make(map[string]string, len(files))
	for _, fu := range files {
		file, version := fu.file, fu.version
		target, err := releaseFileTarget(ctx, tmp, file.Path)
		if err != nil {
			plan.cleanup(ctx)
			return nil, fmt.Errorf("release-me: read %s: %w", file.Path, err)
		}
		content, seen := plan.desiredFiles[target]
		if !seen {
			stored, exists := gitShowFile(ctx, tmp, "HEAD", target)
			if !exists {
				plan.cleanup(ctx)
				return nil, fmt.Errorf("release-me: read %s: file does not exist", file.Path)
			}
			content = stored
		}
		if fu.apply != nil {
			newContent, err := fu.apply(content)
			if err != nil {
				plan.cleanup(ctx)
				return nil, fmt.Errorf("release-me: file %s: %s: %w", file.Path, fu.what, err)
			}
			plan.desiredFiles[target] = newContent
			continue
		}
		entry, ok := updater.Updaters[file.Updater]
		if !ok {
			plan.cleanup(ctx)
			return nil, fmt.Errorf("release-me: file %s: unknown updater %q", file.Path, file.Updater)
		}
		newContent, err := entry.Update(content, file.Key, version)
		if err != nil {
			plan.cleanup(ctx)
			if file.Key != "" {
				return nil, fmt.Errorf("release-me: file %s: key %s: %w", file.Path, file.Key, err)
			}
			return nil, fmt.Errorf("release-me: file %s: %w", file.Path, err)
		}
		plan.desiredFiles[target] = newContent
	}

	// The entries go only after the loop, so that every changelog reaching
	// one file starts from the updated content.
	var taken []string
	for i := range plan.changelogs {
		c := &plan.changelogs[i]
		if c.skip {
			continue
		}
		target, err := releaseFileTarget(ctx, tmp, c.path)
		if err != nil {
			plan.cleanup(ctx)
			return nil, fmt.Errorf("release-me: read %s: %w", c.path, err)
		}
		if content, ok := plan.desiredFiles[target]; ok {
			c.baseline, c.bumped = content, true
			taken = append(taken, target)
		}
	}
	for _, target := range taken {
		delete(plan.desiredFiles, target)
	}

	plan.changed = !sameAsReleaseBranch(ctx, tmp, plan.changelogs, plan.desiredFiles, branch)
	return plan, nil
}

// readStored returns the bytes the repository stores for path at HEAD of the
// worktree tmp, after following the symlinks of that tree as
// releaseFileTarget does. It reads the blob, never the checked out file:
// core.autocrlf, core.eol and an eol attribute change the file on disk, and
// the release commit must carry what the repository stores plus release-me's
// own edit. exists is false for a path HEAD does not track.
func readStored(ctx context.Context, tmp, path string) (content string, exists bool, err error) {
	target, err := releaseFileTarget(ctx, tmp, path)
	if err != nil {
		return "", false, err
	}
	content, exists = gitShowFile(ctx, tmp, "HEAD", target)
	return content, exists, nil
}

// isCRLF reports whether text holds a CRLF and no bare LF.
func isCRLF(text string) bool {
	return strings.Contains(text, "\r\n") && !strings.Contains(strings.ReplaceAll(text, "\r\n", ""), "\n")
}

// prependSection puts section on top of a changelog the way changelog.Prepend
// does, and keeps the line endings of the changelog: a changelog stored with
// CRLF gets a CRLF section, and the rest of it stays byte for byte.
func prependSection(baseline, section string) string {
	if !isCRLF(baseline) {
		return changelog.Prepend(baseline, section)
	}
	prepended := changelog.Prepend(strings.ReplaceAll(baseline, "\r\n", "\n"), section)
	return strings.ReplaceAll(prepended, "\n", "\r\n")
}

// sameAsReleaseBranch reports whether every changelogs entry, at its own
// version, and every desiredFiles entry already match branch's current
// tip. A changelog is read where write puts it, at the target
// releaseFileTarget resolves its path to. A skipped changelog must be as at
// HEAD, both at its path and at that target, except where another entry
// writes. It fetches the branch into compareRef to read it; a branch that
// does not exist remotely yet, or any read failure, is reported as not
// matching. A changelog heading whose version differs from c's counts as not
// matching too, even when the entries underneath read the same: a
// version-only difference, a pre-release label added, changed or removed
// with no new entry, must still push. So does a heading whose compare link
// differs from the one c carries, a heading written before the link
// existed included, so the branch picks the link up. A heading that does
// not read back counts as not matching only when the heading the push
// would write does read back: when neither does, a push could never make
// the comparison settle, so the heading is left out of it and only the
// entries underneath and desiredFiles decide. The entries are compared as
// the top section of the changelog write would produce, which includes the
// text between the header and the first older section: write puts the new
// section above that text, and no version heading separates the two. A
// bumped changelog is compared in everything below its first version heading
// line too, since its "files" entry can change any line there. The heading
// line stays out of that: it carries the date.
func sameAsReleaseBranch(ctx context.Context, tmp string, changelogs []changelogUpdate, desiredFiles map[string]string, branch string) bool {
	pushURL, err := gitOutput(ctx, tmp, "remote", "get-url", "--push", "origin")
	if err != nil {
		return false
	}
	if _, _, err := runRemoteGit(ctx, tmp, pushURL, "fetch", "--quiet", pushURL, "+refs/heads/"+branch+":"+compareRef); err != nil {
		return false
	}

	written := make(map[string]bool, len(changelogs)+len(desiredFiles))
	for path := range desiredFiles {
		written[path] = true
	}
	for _, c := range changelogs {
		if c.skip {
			continue
		}
		target, err := releaseFileTarget(ctx, tmp, c.path)
		if err != nil {
			return false
		}
		written[target] = true
	}

	for _, c := range changelogs {
		if c.skip {
			if !unchangedOnBranch(ctx, tmp, c.path, written) {
				return false
			}
			continue
		}
		target, err := releaseFileTarget(ctx, tmp, c.path)
		if err != nil {
			return false
		}
		changelogContent, ok := gitShowFile(ctx, tmp, compareRef, target)
		if !ok {
			return false
		}
		// A changelog stored with CRLF reads like one with LF.
		changelogContent = strings.ReplaceAll(changelogContent, "\r\n", "\n")
		existing, ok := changelog.ParseHeading(changelogContent)
		switch {
		case !ok && headingReadsBack(c.version, c.compareURL):
			return false
		case ok && (existing.Version != c.version || existing.CompareURL != c.compareURL):
			return false
		}
		existingBody, ok := changelog.TopSection(changelogContent)
		if !ok {
			return false
		}
		section := changelog.RenderHeading(c.version, time.Time{}, c.compareURL, "") + "\n\n" + c.entriesBody + "\n"
		expected := strings.ReplaceAll(prependSection(c.baseline, section), "\r\n", "\n")
		if want, ok := changelog.TopSection(expected); !ok || existingBody != want {
			return false
		}
		if c.bumped && belowFirstHeading(changelogContent) != belowFirstHeading(expected) {
			return false
		}
	}

	for path, want := range desiredFiles {
		got, ok := gitShowFile(ctx, tmp, compareRef, path)
		if !ok || got != want {
			return false
		}
	}
	return true
}

// belowFirstHeading returns content after its first "## " line.
func belowFirstHeading(content string) string {
	_, fromHeading, _ := strings.Cut("\n"+content, "\n## ")
	_, below, _ := strings.Cut(fromHeading, "\n")
	return below
}

// unchangedOnBranch reports whether compareRef holds what HEAD holds for a
// skipped changelog: at path, which shows a link that was changed, and at
// the target of that link, which shows a section left behind. A path in
// written is another entry's to compare. A path releaseFileTarget refuses is
// compared as listed only, since nothing is written through it.
func unchangedOnBranch(ctx context.Context, tmp, path string, written map[string]bool) bool {
	path = stdpath.Clean(filepath.ToSlash(path))
	paths := []string{path}
	if target, err := releaseFileTarget(ctx, tmp, path); err == nil && target != path {
		paths = append(paths, target)
	}
	for _, p := range paths {
		if written[p] {
			continue
		}
		branchContent, branchExists := gitShowFile(ctx, tmp, compareRef, p)
		headContent, headExists := gitShowFile(ctx, tmp, "HEAD", p)
		if branchExists != headExists || branchContent != headContent {
			return false
		}
	}
	return true
}

// requireSignoff refreshes an existing release commit whose desired trailer
// changed even when every generated file and the PR body already match.
func (p *releasePlan) requireSignoff(ctx context.Context, signoff string) {
	if p.changed || signoff == "" {
		return
	}
	trailers, err := gitOutput(ctx, p.tmp, "show", "-s", "--format=%(trailers:key=Signed-off-by,valueonly)", compareRef)
	if err != nil || !slices.Contains(strings.Split(trailers, "\n"), signoff) {
		p.changed = true
	}
}

// requireRebase marks a release branch whose commit is not built directly on
// the default branch's tip as changed, so it is rebuilt there, when
// release-pull-request-rebase is on. It does nothing when the content already
// differs or the key is off.
func (p *releasePlan) requireRebase(ctx context.Context, enabled bool) {
	if p.changed || !enabled {
		return
	}
	parent, err := gitOutput(ctx, p.tmp, "rev-parse", "--verify", "--quiet", compareRef+"^")
	head, herr := gitOutput(ctx, p.tmp, "rev-parse", "HEAD")
	if err != nil || herr != nil || strings.TrimSpace(parent) != strings.TrimSpace(head) {
		p.changed = true
	}
}

// headingReadsBack reports whether the heading write renders for version
// and compareURL parses again, which the comparison in sameAsReleaseBranch
// relies on. The date is irrelevant to that, so any date does.
func headingReadsBack(version, compareURL string) bool {
	_, ok := changelog.ParseHeading(changelog.RenderHeading(version, time.Time{}, compareURL, ""))
	return ok
}

// write commits the changelog update and the bumped files onto branch
// through the forge's API, f.CommitBranch, never through a local commit
// and push: the forge signs a commit it creates itself, GitHub for a
// GitHub App installation token only, so a ruleset requiring signed
// commits accepts the release pull request, which a local commit made
// with a token that has no signing key never satisfies. A commit the
// forge left unsigned, the outcome of a personal access token, is
// reported through logger by warnUnsigned, never an error: the branch
// is already written and only a ruleset decides whether it matters.
// The commit's parent is the commit the temporary worktree planned in p is
// checked out at, dir's HEAD, the same one a local commit there would get,
// and it carries exactly the content a local commit would: every
// changelog with its section prepended and every bumped file. With an
// existing pull request the lease is its head SHA from the forge. Without
// one, see leftoverBranchLease: a branch absent from the remote is
// created, and a branch an earlier release pull request left behind,
// closed or merged, is replaced while it is still at the commit just read,
// as long as that commit is a release commit matching patterns. The forge
// attributes the commit to the token's own identity: cfg's author is not
// passed, since GitHub leaves a commit with a custom author or committer
// unsigned.
func (p *releasePlan) write(
	ctx context.Context, cfg config.Config, f forge.Forge, owner, repoName, base string, existing *forge.PullRequest, branch string, date time.Time, commitMessage string,
	patterns []releasepr.TitlePattern, logger *slog.Logger,
) error {
	parent, err := gitOutput(ctx, p.tmp, "rev-parse", "HEAD")
	if err != nil {
		return fmt.Errorf("release-me: release branch %s: resolve parent commit: %w", branch, err)
	}

	// Checked before anything is created: GitLab's CommitBranch makes a
	// scratch branch, and a release branch the newer job just pushed would
	// read as someone's own work below.
	if err := p.checkBase(ctx, base); err != nil {
		return err
	}

	lease := ""
	if existing != nil {
		lease = existing.HeadSHA
	} else {
		lease, err = leftoverBranchLease(ctx, p.tmp, branch, patterns, logger)
		if err != nil {
			return fmt.Errorf("release-me: release branch %s: %w", branch, err)
		}
	}

	contents := make(map[string]string, len(p.changelogs)+len(p.desiredFiles))
	var order []string
	set := func(path, content string) {
		if _, seen := contents[path]; !seen {
			order = append(order, path)
		}
		contents[path] = content
	}
	for _, c := range p.changelogs {
		if c.skip {
			continue
		}
		section := changelog.RenderHeading(c.version, date, c.compareURL, cfg.ChangelogStyle.DateFormat) + "\n\n" + c.entriesBody + "\n"
		set(c.path, prependSection(c.baseline, section))
	}
	paths := make([]string, 0, len(p.desiredFiles))
	for path := range p.desiredFiles {
		paths = append(paths, path)
	}
	slices.Sort(paths)
	for _, path := range paths {
		set(path, p.desiredFiles[path])
	}

	// Two changelog paths can resolve to one file, which gets one
	// tree entry: the later one wins, as it did writing to disk.
	files := make([]forge.CommitFile, 0, len(order))
	entry := make(map[string]int, len(order))
	for _, path := range order {
		target, err := releaseFileTarget(ctx, p.tmp, path)
		if err != nil {
			return fmt.Errorf("release-me: release branch %s: %w", branch, err)
		}
		executable, err := executableAt(ctx, p.tmp, target)
		if err != nil {
			return fmt.Errorf("release-me: release branch %s: %w", branch, err)
		}
		file := forge.CommitFile{Path: target, Content: []byte(contents[path]), Executable: executable}
		if i, seen := entry[target]; seen {
			files[i] = file
			continue
		}
		entry[target] = len(files)
		files = append(files, file)
	}

	sha, err := f.CommitBranch(ctx, owner, repoName, forge.BranchCommit{Branch: branch, Parent: parent, Message: commitMessage, Files: files})
	if err != nil {
		if existing != nil {
			return fmt.Errorf("release-me: commit release branch %s for pull request #%d: %w", branch, existing.Number, err)
		}
		return fmt.Errorf("release-me: commit release branch %s: %w", branch, err)
	}
	// Checked again right before the push: the base branch can move while
	// the forge creates the commit.
	if err := p.checkBase(ctx, base); err != nil {
		return err
	}
	if err := publishReleaseCommit(ctx, p.tmp, branch, sha, lease); err != nil {
		if existing != nil {
			return fmt.Errorf("release-me: publish release branch %s for pull request #%d: %w", branch, existing.Number, err)
		}
		return fmt.Errorf("release-me: publish release branch %s: %w", branch, err)
	}
	warnUnsigned(ctx, f, owner, repoName, branch, sha, logger)
	return nil
}

// staleCheckoutError reports a checkout whose commit is no longer the tip of
// base on the remote, so a proposal planned on it would replace a newer one.
type staleCheckoutError struct {
	base, planned, remote string
}

func (e *staleCheckoutError) Error() string {
	return fmt.Sprintf("%s moved on: planned on commit %s, now at %s on the remote: "+
		"release pull request not written, the job of the newer commit does the work", e.base, e.planned, e.remote)
}

// checkBase returns a *staleCheckoutError unless the commit p is planned on is
// the tip of base on the remote. A tip that cannot be read and a base the
// remote does not have are errors of their own.
func (p *releasePlan) checkBase(ctx context.Context, base string) error {
	planned, err := gitOutput(ctx, p.tmp, "rev-parse", "HEAD")
	if err != nil {
		return fmt.Errorf("read the planned commit: %w", err)
	}
	heads, err := remoteBranches(ctx, p.tmp, base)
	if err != nil {
		return fmt.Errorf("read branch %s on the remote: %w", base, err)
	}
	remote, ok := heads[base]
	if !ok {
		return fmt.Errorf("branch %s does not exist on the remote", base)
	}
	if remote != planned {
		return &staleCheckoutError{base: base, planned: planned, remote: remote}
	}
	return nil
}

// errForeignReleaseBranch reports a release branch with no open release
// pull request whose head commit is not a release commit: someone pushed to
// it by hand, and replacing it would discard their work.
var errForeignReleaseBranch = errors.New("the branch exists on the remote with no open release pull request, " +
	"and its head commit is not a release commit under the configured title patterns")

// leftoverBranchLease returns the lease a publication without an open
// release pull request holds on branch. A branch absent from the remote
// yields "", no lease, and the push creates it. A branch that exists is
// what a closed release pull request, merged or not, leaves behind when
// nothing deletes it: its content is dead, and the next release replaces
// it. The lease is the commit "git ls-remote" just read, so a writer that
// moves the branch after this read still makes the push fail with
// forge.ErrBranchMoved. The branch is only replaced when that commit is a
// release commit: its message is one isReleaseCommit accepts, and its one
// parent is on the default branch, see onDefaultBranch. Any other head
// carries work someone added by hand, and the run fails with
// errForeignReleaseBranch, naming the commit and what to do, rather than
// discard it. dir is checked out at the default branch's tip.
func leftoverBranchLease(ctx context.Context, dir, branch string, patterns []releasepr.TitlePattern, logger *slog.Logger) (string, error) {
	heads, err := remoteBranches(ctx, dir, branch)
	if err != nil {
		return "", fmt.Errorf("read the branch on the remote: %w", err)
	}
	sha, ok := heads[branch]
	if !ok {
		return "", nil
	}
	if err := fetchCommit(ctx, dir, sha); err != nil {
		return "", fmt.Errorf("fetch the head of the leftover branch: %w", err)
	}
	message, err := gitOutput(ctx, dir, "log", "-1", "--format=%B", sha)
	if err != nil {
		return "", fmt.Errorf("read the head of the leftover branch: %w", err)
	}
	subject, _, _ := strings.Cut(message, "\n")
	reason := ""
	switch {
	case !isReleaseCommit(message, patterns):
		reason = "its message does not match the configured title patterns"
	case !onDefaultBranch(ctx, dir, sha):
		reason = "its parent is not a commit of the default branch"
	}
	if reason != "" {
		return "", fmt.Errorf("%w: commit %s %q is left alone because %s: "+
			"save it elsewhere if it is needed, delete the branch %s on the remote and run again",
			errForeignReleaseBranch, sha, subject, reason, branch)
	}
	logger.Info("replacing a release branch no open release pull request uses", "branch", branch, "commit", sha)
	return sha, nil
}

// isReleaseCommit reports whether message is the message
// releasepr.CommitMessage writes: a subject that reads back with one of
// patterns, the release pull request titles the branch is written with,
// and at most a single "Signed-off-by" trailer after it.
func isReleaseCommit(message string, patterns []releasepr.TitlePattern) bool {
	subject, rest, _ := strings.Cut(strings.TrimSpace(message), "\n")
	if _, _, ok := releasepr.ParseAny(patterns, subject); !ok {
		return false
	}
	rest = strings.TrimSpace(rest)
	if rest == "" {
		return true
	}
	identity, ok := strings.CutPrefix(rest, "Signed-off-by: ")
	return ok && !strings.Contains(identity, "\n")
}

// onDefaultBranch reports whether sha has exactly one parent and that
// parent is HEAD of dir, the default branch's tip, or an older commit of
// it: the shape of every release commit, which CommitBranch builds on the
// checkout's HEAD. A root commit, a merge, a parent that cannot be read and
// a parent that is hand work on top of the default branch all report
// false.
func onDefaultBranch(ctx context.Context, dir, sha string) bool {
	line, err := gitOutput(ctx, dir, "rev-list", "--parents", "-n", "1", sha)
	if err != nil {
		return false
	}
	commits := strings.Fields(line)
	if len(commits) != 2 {
		return false
	}
	return gitRun(ctx, dir, "merge-base", "--is-ancestor", commits[1], "HEAD") == nil
}

// fetchCommit fetches the commit sha from the push URL of origin into dir,
// without any ref of its own, so its objects can be read or published. An
// error names the remote "origin", since the URL can carry a credential.
func fetchCommit(ctx context.Context, dir, sha string) error {
	pushURL, err := gitOutput(ctx, dir, "remote", "get-url", "--push", "origin")
	if err != nil {
		return fmt.Errorf("resolve publication remote: %w", err)
	}
	if _, stderr, err := runRemoteGit(ctx, dir, pushURL, "fetch", "--quiet", "--no-tags", pushURL, sha); err != nil {
		return fmt.Errorf("fetch commit %s from origin: %w: %s", sha, err, scrubRemote(ctx, stderr, pushURL))
	}
	return nil
}

// publishReleaseCommit fetches the API-created object before publishing it.
// With expected set, the push replaces branch only while it is at
// expected, and receive-pack's comparison is atomic, including a writer
// arriving after the fetch. With expected empty, no lease, the push follows
// the ordinary rule: it creates the branch or moves it as a fast-forward.
func publishReleaseCommit(ctx context.Context, dir, branch, sha, expected string) error {
	if err := fetchCommit(ctx, dir, sha); err != nil {
		return fmt.Errorf("fetch prepared release commit: %w", err)
	}
	pushURL, err := gitOutput(ctx, dir, "remote", "get-url", "--push", "origin")
	if err != nil {
		return fmt.Errorf("resolve publication remote: %w", err)
	}
	args := []string{"push", "--porcelain"}
	if expected != "" {
		args = append(args, "--force-with-lease=refs/heads/"+branch+":"+expected)
	}
	args = append(args, "origin", sha+":refs/heads/"+branch)
	stdout, stderr, err := runRemoteGit(ctx, dir, pushURL, args...)
	if err != nil {
		if leaseLost(stdout, stderr, branch, expected) {
			return fmt.Errorf("publish branch %s: %w", branch, forge.ErrBranchMoved)
		}
		reason := strings.TrimSpace(rejectedStatus(stdout) + "\n" + stderr)
		return fmt.Errorf("publish branch %s: %w: %s", branch, err, scrubRemote(ctx, reason, pushURL))
	}
	return nil
}

// leaseLost reports whether the output of a failed push of branch, leased
// against the commit expected, says the lease was lost, which git words in
// three ways. Its own check against the ref advertisement prints
// "[rejected] (stale info)" in the porcelain status on stdout, for a branch
// that already moved when the push started. A branch that moves while the
// push runs, the concurrent case the lease exists for, is refused by the
// compare-and-swap of receive-pack, as "[remote rejected] (incorrect old
// value provided)" in the porcelain status. A receiving git, the server's
// and not the client's, older than 2.51.0 words it as "[remote rejected]
// (failed to update ref)" there, with "cannot lock ref ... is at <sha> but
// expected <sha>" on stderr. It prints that status, and "cannot lock ref",
// for a lock file another process holds too, so only "is at ... but
// expected" with the branch and the commit of this push proves the loss. A
// push without a lease, expected empty, never loses one: its "[rejected]
// (non-fast-forward)" is a plain error carrying git's reason. So is every
// other "[remote rejected]", a ruleset declining an unsigned commit through
// the pre-receive hook above all.
func leaseLost(porcelain, stderr, branch, expected string) bool {
	if expected == "" {
		return false
	}
	if strings.Contains(porcelain, "[rejected] (stale info)") ||
		strings.Contains(porcelain, "(incorrect old value provided)") {
		return true
	}
	if !strings.Contains(porcelain, "[remote rejected] (failed to update ref)") {
		return false
	}
	_, rest, found := strings.Cut(stderr, "cannot lock ref 'refs/heads/"+branch+"': is at ")
	if !found {
		return false
	}
	line, _, _ := strings.Cut(rest, "\n")
	_, want, found := strings.Cut(line, " but expected ")
	return found && strings.HasPrefix(want, expected)
}

// rejectedStatus returns the summary of every rejected ref in the
// porcelain output of a failed push, "[rejected] (non-fast-forward)" say,
// one per line. git prints that reason only there under "--porcelain",
// not on stderr. The "To <url>" line is left out, since the URL can carry
// a credential.
func rejectedStatus(porcelain string) string {
	var out []string
	for _, line := range strings.Split(porcelain, "\n") {
		fields := strings.Split(line, "\t")
		if len(fields) == 3 && fields[0] == "!" {
			out = append(out, fields[1]+" "+fields[2])
		}
	}
	return strings.Join(out, "\n")
}

// warnUnsigned reads the signature the forge verified on sha, the commit
// just written to branch, and logs a warning when it has none: GitHub
// signs a commit created through its API only for a GitHub App
// installation token, so a personal access token or an OAuth token
// yields an unsigned one, and a ruleset requiring signed commits then
// blocks the release pull request from merging. GitLab gets its own
// advice, web based commit signing, since an App token means nothing
// there. A signature that cannot be read is a warning too, never an
// error, since the commit itself landed.
func warnUnsigned(ctx context.Context, f forge.Forge, owner, repoName, branch, sha string, logger *slog.Logger) {
	sig, err := f.CommitSignature(ctx, owner, repoName, sha)
	if err != nil {
		logger.Warn("could not check whether the release commit is signed",
			"branch", branch, "commit", sha, "error", err)
		return
	}
	if sig.Verified {
		logger.Debug("release commit is signed", "branch", branch, "commit", sha)
		return
	}
	if _, onGitLab := f.(*forgegitlab.Forge); onGitLab {
		logger.Warn("the release commit is unsigned: GitLab signs a commit the API creates only where web "+
			"based commit signing is on for the project or its group, and a rule requiring signed commits "+
			"blocks the release merge request from merging",
			"branch", branch, "commit", sha, "reason", sig.Reason)
		return
	}
	logger.Warn("the release commit is unsigned: the forge signs a commit it creates only for a GitHub App "+
		"installation token, a user token such as a personal access token yields an unsigned one, and a "+
		"ruleset requiring signed commits blocks the release pull request from merging",
		"branch", branch, "commit", sha, "reason", sig.Reason)
}

// maxSymlinks is how many links releaseFileTarget follows for one path, the
// limit Linux uses, before it takes them for a loop.
const maxSymlinks = 40

// pathRefusal is releaseFileTarget's refusal of a path it cannot follow
// safely. It carries what readWorkspace needs to read such a manifest from
// the checkout nonetheless.
type pathRefusal struct {
	reason string
	// link is set when a symlink led to the refusal.
	link bool
	// rest is where the walk stopped, relative to the repository root or
	// absolute, not cleaned, so the operating system resolves it the way it
	// resolves the links themselves. It is empty for a loop.
	rest string
	// absent is set when no link target is missing, only a file of the listed
	// path below a linked directory.
	absent bool
}

func (r *pathRefusal) Error() string { return r.reason }

// releaseFileTarget returns the path a release file stands for in the tree
// of HEAD in dir, following symlinks there and never on disk, so that the
// result does not depend on core.symlinks. A path HEAD does not track and
// that crosses no link is returned as it is. A link that does not end at a
// tracked regular file of the repository is refused with a *pathRefusal.
func releaseFileTarget(ctx context.Context, dir, path string) (string, error) {
	listed := stdpath.Clean(filepath.ToSlash(path))
	// ls-tree does not look through links: a regular file has none on its way.
	if listed != "." {
		mode, err := treeMode(ctx, dir, listed)
		if err != nil {
			return "", fmt.Errorf("resolve release file %s: %w", path, err)
		}
		if isRegularMode(mode) {
			return listed, nil
		}
	}

	var reached []string
	rest := strings.Split(listed, "/")
	// own counts the components at the end of rest that come from path, not
	// from a link target.
	own, links, mode := len(rest), 0, modeDir
	refuse := func(absent bool, at []string, format string, args ...any) error {
		return &pathRefusal{
			reason: fmt.Sprintf("release file %s: ", path) + fmt.Sprintf(format, args...),
			link:   links > 0, rest: strings.Join(at, "/"), absent: absent,
		}
	}
	for len(rest) > 0 {
		name, fromPath := rest[0], len(rest) <= own
		rest = rest[1:]
		own = min(own, len(rest))
		switch name {
		case "", ".":
			continue
		case "..":
			if len(reached) == 0 {
				return "", refuse(false, append([]string{".."}, rest...), "symlink target escapes the repository")
			}
			reached, mode = reached[:len(reached)-1], modeDir
			continue
		}
		reached = append(reached, name)
		current := strings.Join(reached, "/")
		var err error
		if mode, err = treeMode(ctx, dir, current); err != nil {
			return "", fmt.Errorf("resolve release file %s: %w", path, err)
		}
		switch {
		case mode == modeDir:
		case mode == modeSymlink:
			links++
			if links > maxSymlinks {
				return "", refuse(false, nil, "more than %d symlinks at %s, a loop", maxSymlinks, current)
			}
			target, ok := gitShowFile(ctx, dir, "HEAD", current)
			if !ok {
				return "", fmt.Errorf("resolve release file %s: read symlink %s", path, current)
			}
			if strings.HasPrefix(target, "/") || filepath.IsAbs(target) {
				return "", refuse(false, append([]string{target}, rest...),
					"symlink target escapes the repository: %s is an absolute path", target)
			}
			reached = reached[:len(reached)-1]
			rest = append(strings.Split(target, "/"), rest...)
		case mode == "":
			if links == 0 {
				return listed, nil
			}
			missing := slices.Concat(reached, rest)
			return "", refuse(fromPath, missing,
				"symlink target %s is not a tracked regular file", strings.Join(missing, "/"))
		case len(rest) > 0:
			// A file or a submodule with more of the path below it: a commit
			// there would replace the entry.
			below := slices.Concat(reached, rest)
			return "", refuse(false, below,
				"symlink target %s is not a tracked regular file: %s is not a directory",
				strings.Join(below, "/"), current)
		}
	}
	if links == 0 {
		return listed, nil
	}
	target := strings.Join(reached, "/")
	if !isRegularMode(mode) {
		return "", refuse(false, reached, "symlink target %s is not a tracked regular file", cmp.Or(target, "."))
	}
	return target, nil
}

// The modes git ls-tree reports for a directory and a symlink.
const (
	modeDir     = "040000"
	modeSymlink = "120000"
)

// isRegularMode reports whether mode is that of a regular file.
func isRegularMode(mode string) bool { return mode == "100644" || mode == "100755" }

// treeMode returns the mode of the entry at path in the tree of HEAD in dir,
// "" when HEAD does not track it.
func treeMode(ctx context.Context, dir, path string) (string, error) {
	out, err := gitOutput(ctx, dir, "ls-tree", "--full-tree", "HEAD", "--", path)
	if err != nil {
		return "", err
	}
	mode, _, _ := strings.Cut(out, " ")
	return mode, nil
}

// executableAt reports whether path is tracked as an executable file at
// HEAD of the worktree dir, so the commit keeps its mode; a path HEAD does
// not track, a changelog created by this release, is not.
func executableAt(ctx context.Context, dir, path string) (bool, error) {
	out, err := gitOutput(ctx, dir, "ls-tree", "HEAD", "--", path)
	if err != nil {
		return false, fmt.Errorf("read the mode of %s: %w", path, err)
	}
	return strings.HasPrefix(out, "100755 "), nil
}

// cleanup removes the temporary worktree. It is safe to call more than
// once. It runs even when ctx is already canceled, since the worktree
// has to go either way.
func (p *releasePlan) cleanup(ctx context.Context) {
	if p.cleanedUp {
		return
	}
	p.cleanedUp = true
	_ = gitRun(context.WithoutCancel(ctx), p.dir, "worktree", "remove", "--force", p.tmp)
	_ = os.RemoveAll(p.tmp)
}

// gitRun runs git in dir, surfacing stderr on failure.
func gitRun(ctx context.Context, dir string, args ...string) error {
	_, err := gitOutput(ctx, dir, args...)
	return err
}

// gitOutput runs git in dir and returns its trimmed stdout, surfacing
// stderr on failure. Use gitShowFile, not this, to read file content: a
// trimmed read would silently drop a real trailing newline.
func gitOutput(ctx context.Context, dir string, args ...string) (string, error) {
	return gitOutputEnv(ctx, dir, nil, args...)
}

// gitOutputEnv runs git in dir with env as the subprocess environment,
// nil meaning the process's own, and returns its trimmed stdout, surfacing
// stderr on failure.
func gitOutputEnv(ctx context.Context, dir string, env []string, args ...string) (string, error) {
	//nolint:gosec // the binary is the fixed literal "git", args are built by this package's own callers, not passed through a shell
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = dir
	cmd.Env = env
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return strings.TrimSpace(stdout.String()), fmt.Errorf("git %s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(stderr.String()))
	}
	return strings.TrimSpace(stdout.String()), nil
}

// gitShowFile returns the exact, untrimmed content of path at ref in dir.
// ok is false for any failure, a missing ref or a missing path alike: both
// are the ordinary shape of "nothing to compare against yet".
func gitShowFile(ctx context.Context, dir, ref, path string) (content string, ok bool) {
	//nolint:gosec // ref is always the literal "HEAD" or the compareRef constant, so the argument can never start with "-", and exec.CommandContext never invokes a shell
	cmd := exec.CommandContext(ctx, "git", "show", ref+":"+path)
	cmd.Dir = dir
	var stdout bytes.Buffer
	cmd.Stdout = &stdout
	if err := cmd.Run(); err != nil {
		return "", false
	}
	return stdout.String(), true
}
