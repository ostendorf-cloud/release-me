// Copyright 2026 Simon Ostendorf
// SPDX-License-Identifier: Apache-2.0

package gitlab

import "time"

// SetBranchLagDelay sets the base of the wait between two tries to open a
// merge request, so the tests need not wait for real.
func SetBranchLagDelay(f *Forge, d time.Duration) {
	f.branchLagDelay = d
}

// BranchLagAttempts is the number of tries to open a merge request.
const BranchLagAttempts = branchLagAttempts
