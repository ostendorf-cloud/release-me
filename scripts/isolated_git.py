# Copyright 2026 Simon Ostendorf
# SPDX-License-Identifier: Apache-2.0
"""The environment that hides the git config of the machine from a scratch repository.

A global or system setting such as `tag.gpgsign` changes what git does there. The
scripts and their tests add these variables to the environment of git.
"""

from __future__ import annotations

import os

ISOLATED = {"GIT_CONFIG_GLOBAL": os.devnull, "GIT_CONFIG_NOSYSTEM": "1"}
