// Copyright 2026 Simon Ostendorf
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"fmt"

	"github.com/ostendorf-cloud/release-me/internal/config"
	"github.com/ostendorf-cloud/release-me/internal/forge"
	"github.com/ostendorf-cloud/release-me/internal/releasepr"
)

// withTokenSignoff returns cfg with Signoff set to the identity of the
// token's account, "Name <email>", when release-me.yaml names none itself and
// "signoff-token-identity" is on, the default. The release commit is created
// under that account, so its sign-off agrees with its author, the pair a DCO
// check compares. A "signoff" key always wins. The account is read once per
// run, and the trailer is part of the commit message, so an update of the
// release pull request writes it once, never once more per update.
func withTokenSignoff(ctx context.Context, cfg config.Config, f forge.Forge) (config.Config, error) {
	if cfg.Signoff != "" || !cfg.SignoffTokenIdentity {
		return cfg, nil
	}
	identity, err := f.Identity(ctx)
	if err != nil {
		return cfg, fmt.Errorf("release-me: sign off the release commit: %w: "+
			"set signoff to an identity, or signoff-token-identity to false", err)
	}
	if err := releasepr.CheckSignoff(identity.String()); err != nil {
		return cfg, fmt.Errorf("release-me: sign off the release commit: the token's account %q %w: "+
			"set signoff to an identity, or signoff-token-identity to false", identity.String(), err)
	}
	cfg.Signoff = identity.String()
	return cfg, nil
}
