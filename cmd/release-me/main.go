// Copyright 2026 Simon Ostendorf
// SPDX-License-Identifier: Apache-2.0

// Command release-me releases repositories from their first parent history.
package main

import (
	"os"

	"github.com/ostendorf-cloud/release-me/internal/cli"
)

// Version is set at build time from the release tag, through
// -ldflags "-X main.Version=...".
var Version = "dev"

func main() {
	cli.Version = Version
	os.Exit(cli.Run(os.Args[1:], os.Stdout, os.Stderr))
}
