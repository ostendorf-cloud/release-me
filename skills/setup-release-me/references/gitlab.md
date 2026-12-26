# GitLab

A rule here replaces the GitHub rule of the same step in `SKILL.md`.

## 1. Survey

- Read `default_branch`, `merge_method`, `squash_option` and `merge_commit_template` with exactly
  this command:

  ```sh
  glab api projects/:id | jq '{default_branch, merge_method, squash_option, merge_commit_template}'
  ```

- Never print the unfiltered response of `projects/:id`, also not to debug the command. It can
  hold the runner registration token.
- Read the labels with `glab api projects/:id/labels --paginate`.
- Without a working `glab`, ask the human for these values and the labels. Without `jq`, ask for
  the four values. Never guess.
- Read an existing `.gitlab-ci.yml`: its `stages`, its `workflow: rules` and any other release
  job.

## 2. Decide

`changelog-source` follows the merge settings:

| `merge_method` | `squash_option` | `changelog-source` |
| --- | --- | --- |
| `merge`, `rebase_merge` | any | `first-parent` |
| `ff` | `always` | `squash` |
| `ff` | `never`, `default_on`, `default_off` | none, stop |

- `first-parent` needs a merge commit with the subject `Merge branch '...' into '...'` and
  `See merge request <group>/<project>!<number>` in the body. The default template of GitLab has
  both. If a custom `merge_commit_template` lacks one, say that entries lose their merge request,
  and ask the human to restore it.
- With `ff` and squash `always`, say that an entry comes from the subject of the squash commit
  and by default links no merge request, so an override block works neither in the merge request
  description nor in the commit body.
- The stop: after a fast-forward merge without squash, release-me cannot tag the merged release
  merge request. Ask the human to set squash to `always` or to change the merge method. Never
  change the setting. Write no file until it is settled.

Configuration:

- Write `forge: gitlab` when the host of `origin` does not contain `gitlab`.
- Write `base-url: https://<instance>` for every instance other than `https://gitlab.com`. Use
  the web address, which can differ from the SSH host. GitLab CI sets `CI_SERVER_URL`, a local
  run in step 4 does not.
- Leave `token-env` out. The default on GitLab is `GITLAB_TOKEN`.
- Never write `github-release-draft` or `github-release-draft-until-assets-attach`. GitLab has
  no draft releases and release-me refuses them.
- A shared or `locked` merge request title fits 255 characters.

Token, instead of the GitHub App question:

- The human creates a project access token with the role Maintainer and the scopes `api` and
  `write_repository`, and stores it as the masked and protected CI/CD variable `GITLAB_TOKEN`.
  Never ask for the value.
- Before the human starts, say that a project access token on gitlab.com needs a Premium or
  Ultimate subscription.
- The default branch is protected. Otherwise its pipeline gets no protected variable.

## 3. Plan, then write

Instead of `.github/workflows/release.yaml`, add this to `.gitlab-ci.yml` and keep what is
there:

```yaml
include:
  - remote: https://raw.githubusercontent.com/ostendorf-cloud/release-me/v<version>/ci/gitlab-ci.yaml
```

- `v<version>` is the version pinned in step 1, never `main`. The tag pins the binary too.
- The job runs in the stage `deploy`. Add it to an own `stages` list that lacks it.
- An existing `workflow: rules` allows branch pipelines of the default branch.
- The runner reaches `github.com`, `raw.githubusercontent.com`, the hosts GitHub redirects a
  release download to, and the image and package sources of Alpine. If the instance lacks that
  access, stop and report it.
- There is no label trigger and no `tags` output. A pre-release label takes effect with the next
  pipeline of the default branch, which the human can also start by hand.
- A build or publish job runs in a tag pipeline, `rules: - if: $CI_COMMIT_TAG`. With several
  components, limit it to the tag prefix.

Done when `release-me.yaml` exists, the include names the pinned tag, the stage exists and the
token steps are handed over.

## Not tried on a real GitLab

Show the human this list with the plan, before anything is written.

- Tried against GitLab CE 19.6.4, in `tests/gitlab/gitlab_test.go` of release-me: `check`
  creating labels, opening and updating the release merge request, tag and release after the
  merge, and a further run that changes nothing. One component, merge commits, `first-parent`,
  a self-hosted `base-url`.
- Not tried: gitlab.com, fast-forward and squash merges, several components, pre-release labels,
  the job of `ci/gitlab-ci.yaml` in a real pipeline, a tag pipeline started by a tag of
  release-me, and the answer to a duplicate release.
- Status: <https://github.com/ostendorf-cloud/release-me/issues/204>
