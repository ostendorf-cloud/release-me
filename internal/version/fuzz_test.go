// Copyright 2026 Simon Ostendorf
// SPDX-License-Identifier: Apache-2.0

package version_test

import (
	"testing"

	"github.com/ostendorf-cloud/release-me/internal/version"
)

// The seeds are the inputs of the table tests of this package.

func FuzzParseTag(f *testing.F) {
	for _, seed := range []string{
		"v1.2.3", "v0.1.0", "v1.0.0-rc.1", "v1.0.0+build.5", "1.2.3", "v1.2", "release-2024",
		"v99999999999999999999.0.0",
	} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, tag string) {
		v, ok := version.ParseTag(tag)
		if !ok {
			return
		}
		if v.Major < 0 || v.Minor < 0 || v.Patch < 0 {
			t.Fatalf("ParseTag(%q) = %+v, a negative number", tag, v)
		}
		again, ok := version.ParseTag("v" + v.String())
		if !ok || again != v {
			t.Fatalf("ParseTag(%q) = %+v does not survive String and ParseTag: %+v, %v", tag, v, again, ok)
		}
	})
}

func FuzzParseForced(f *testing.F) {
	for _, seed := range []string{"1.0.0", "v1.1.0", "V2.0.0-rc.1", "1.2", "", "0.0.1+meta", "1.0.0-"} {
		f.Add(seed, uint16(1), uint16(0), uint16(0), true, false)
	}
	f.Fuzz(func(t *testing.T, value string, major, minor, patch uint16, lastOK, allowPre bool) {
		last := version.Semver{Major: int(major), Minor: int(minor), Patch: int(patch)}
		got, err := version.ParseForced(value, last, lastOK, allowPre)
		if err != nil {
			return
		}
		if lastOK && !last.Less(got) {
			t.Fatalf("ParseForced(%q) = %v is not greater than %v", value, got, last)
		}
		if got.IsPreRelease() && !allowPre {
			t.Fatalf("ParseForced(%q) = %v is a pre-release the caller did not allow", value, got)
		}
	})
}

func FuzzNext(f *testing.F) {
	for _, seed := range []string{"fix", "feat", "perf", "revert", "docs", "chore", ""} {
		f.Add(seed, true, "", "", uint16(0), uint16(4), uint16(2), true, 0)
	}
	f.Add("feat", false, "1.0.0", "2.0.0", uint16(1), uint16(0), uint16(0), true, 3)
	f.Add("fix", true, "not a version", "v3.0.0", uint16(1), uint16(2), uint16(3), false, 5)
	f.Fuzz(func(t *testing.T, kind string, breaking bool, footer, key string, major, minor, patch uint16, lastOK bool, strategy int) {
		last := version.Semver{Major: int(major), Minor: int(minor), Patch: int(patch)}
		strategies := version.Strategies
		rules := version.Rules{
			InitialVersion: "0.1.0",
			ReleaseAs:      key,
			Strategy:       strategies[(strategy%len(strategies)+len(strategies))%len(strategies)],
		}
		changes := []version.Change{{Type: kind, Breaking: breaking, ReleaseAs: footer}}
		result, released, _ := version.Next(last, lastOK, changes, rules)
		if !released {
			return
		}
		if result.Bump == version.BumpServicePack {
			return
		}
		got, ok := version.ParseTag("v" + result.Version)
		if !ok {
			t.Fatalf("Next returned %q, which is no version", result.Version)
		}
		if lastOK && result.Bump != version.BumpInitial && !last.Less(got) {
			t.Fatalf("Next returned %v after %v", got, last)
		}
	})
}
