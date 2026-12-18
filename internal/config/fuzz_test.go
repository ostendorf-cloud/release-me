// Copyright 2026 Simon Ostendorf
// SPDX-License-Identifier: Apache-2.0

package config_test

import (
	"testing"

	"github.com/ostendorf-cloud/release-me/internal/config"
)

// The seeds are configuration files of the table tests of this package.
func FuzzLoad(f *testing.F) {
	for _, seed := range []string{
		"",
		"initial-version: 0.5.0\n",
		"release-tag: v1\n",
		"draft: true\n",
		"components:\n  web:\n    path: web\n    changelog: CHANGELOG.md\n",
		"components:\n  api:\n    path: api\n  web:\n    path: web\n",
		"prerelease-types:\n  next: \"release: next\"\n",
		"a: &x [*x]\n",
		"{",
	} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, content string) {
		path := writeFile(t, content)
		cfg, err := config.Load(path)
		if err != nil {
			return
		}
		// A configuration Load accepts resolves without a panic, and every
		// component has a name.
		for _, c := range cfg.Resolve() {
			if c.Name == "" && len(cfg.Components) > 0 {
				t.Fatalf("Load accepted %q, but a component has no name", content)
			}
		}
	})
}
