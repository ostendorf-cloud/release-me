// Copyright 2026 Simon Ostendorf
// SPDX-License-Identifier: Apache-2.0

package updater_test

import (
	"strings"
	"testing"

	"github.com/ostendorf-cloud/release-me/internal/updater"
)

// The seeds are version files of the table tests of this package. A file an
// updater accepts holds the new version afterwards.

func FuzzUpdatePlain(f *testing.F) {
	for _, seed := range []string{"0.6.0\n", "0.6.0", "\n 0.6.0 \n", "", "0.6.0 and more\n"} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, content string) {
		got, err := updater.UpdatePlain(content, "1.2.3")
		if err == nil && !strings.Contains(got, "1.2.3") {
			t.Fatalf("UpdatePlain(%q) = %q, lost the version", content, got)
		}
	})
}

func FuzzUpdateMarker(f *testing.F) {
	for _, seed := range []string{
		"RELEASE_ME_VERSION: \"0.6.0\"  # release-me: version\n",
		"const Version = \"1.0.0-rc.1\" // release-me: version\n",
		"no marker here\n",
		"# release-me: version\n",
	} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, content string) {
		got, err := updater.UpdateMarker(content, "1.2.3")
		if err == nil && !strings.Contains(got, "1.2.3") {
			t.Fatalf("UpdateMarker(%q) = %q, lost the version", content, got)
		}
	})
}

func FuzzUpdateStructured(f *testing.F) {
	for _, seed := range []string{
		"{\"name\": \"app\", \"version\": \"1.0.0\"}\n",
		"name: app\nversion: 1.0.0\n",
		"[package]\nname = \"app\"\nversion = \"1.0.0\"\n",
		"{",
		"",
	} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, content string) {
		// The updaters take a document they cannot read as an error, never
		// as a panic.
		for _, update := range []func(string, string, string) (string, error){
			updater.UpdateJSON, updater.UpdateYAML, updater.UpdateTOML, updater.UpdateGo,
		} {
			if got, err := update(content, "version", "1.2.3"); err == nil && !strings.Contains(got, "1.2.3") {
				t.Fatalf("an updater accepted %q and lost the version: %q", content, got)
			}
		}
	})
}
