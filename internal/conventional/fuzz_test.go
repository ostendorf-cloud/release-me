// Copyright 2026 Simon Ostendorf
// SPDX-License-Identifier: Apache-2.0

package conventional_test

import (
	"regexp"
	"testing"

	"github.com/ostendorf-cloud/release-me/internal/conventional"
)

// The seeds are the inputs of the table tests of this package. The fuzz
// targets state what holds for every input.

var typePattern = regexp.MustCompile(`^[a-z]+$`)

func FuzzParse(f *testing.F) {
	for _, seed := range []string{
		"fix: stop the panic on empty history",
		"feat(cli): add the next command",
		"feat(api)!: drop the v1 endpoints",
		"feat: rename the config key\n\nBREAKING CHANGE: the old key is gone",
		"feat(cli): add the next command (#42)\n\nAdds the command.\n\nRelease-As: 1.0.0\nCo-authored-by: Jane Doe <jane@example.com>\nRelease-As: 1.1.0\n",
		"fix: share the date helper\n\nRelease-Component: duxt\n\nThe helper moved to the shared package.",
		"Update the readme",
		"",
	} {
		f.Add(seed, "chore")
	}
	f.Fuzz(func(t *testing.T, text, fallback string) {
		msg := conventional.Parse(text, fallback)
		if msg.Type != fallback && !typePattern.MatchString(msg.Type) {
			t.Fatalf("Parse(%q).Type = %q, want the fallback type or lowercase letters", text, msg.Type)
		}
		if msg.Scope != "" && msg.Type == fallback && !typePattern.MatchString(fallback) {
			t.Fatalf("Parse(%q) read a scope %q from a line that is no header", text, msg.Scope)
		}
	})
}

var trailerKeyPattern = regexp.MustCompile(`^([A-Za-z0-9][A-Za-z0-9-]*|BREAKING CHANGE)$`)

func FuzzTrailers(f *testing.F) {
	for _, seed := range []string{
		"feat(cli): add the next command (#42)\n\nAdds the command.\n\nRelease-As: 1.0.0\nCo-authored-by: Jane Doe <jane@example.com>\nBREAKING CHANGE: next replaces version\nRelease-As: 1.1.0\n",
		"fix: x\n\n```\nRelease-As: 9.9.9\n```\n",
		"fix: x\n\nSigned-off-by: A <a@example.com>\r\nRelease-As: 2.0.0\r\n",
		"fix: x",
	} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, text string) {
		for _, tr := range conventional.Trailers(text) {
			if !trailerKeyPattern.MatchString(tr.Key) {
				t.Fatalf("Trailers(%q) returned the key %q", text, tr.Key)
			}
		}
	})
}

func FuzzParseOverride(f *testing.F) {
	for _, seed := range []string{
		"Just a regular pull request description.",
		"Text\n\n```release-me\nfeat: one\nfix: two\n```\n",
		"```release-me-notes\nfeat: not an override\n```\n",
		"```release-me\n\n  feat: padded  \n\n```",
	} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, body string) {
		got := conventional.ParseOverride(body)
		if !got.Present && len(got.Entries) != 0 {
			t.Fatalf("ParseOverride(%q) = %+v, entries without a block", body, got)
		}
		for _, entry := range got.Entries {
			if entry == "" {
				t.Fatalf("ParseOverride(%q) kept an empty entry", body)
			}
		}
	})
}

func FuzzIssueReferences(f *testing.F) {
	for _, seed := range []string{
		"fix: a\n\nCloses #12",
		"fixes #3, resolves #4 and closed #3",
		"Fixes owner/repo#12",
		"close #0",
		"fix #99999999999999999999",
	} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, text string) {
		seen := map[int]bool{}
		for _, n := range conventional.IssueReferences(text) {
			if n <= 0 || seen[n] {
				t.Fatalf("IssueReferences(%q) returned %d, want positive numbers, each once", text, n)
			}
			seen[n] = true
		}
	})
}
