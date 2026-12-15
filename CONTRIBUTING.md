# Contributing

Changes to this repository go through a pull request so maintainers can review the proposed repository or organization-state change before it is applied. Issues and request forms describe desired work; they do not authorize an organization mutation.

## Choose a request path

### Repository maintenance

Use a regular GitHub issue for documentation, workflow, or control-repository maintenance. Use the existing `maintenance` label; add `documentation` for documentation work and `automation`, `ci-cd`, or `security` when those areas apply. Use a title such as `docs: explain the request lifecycle` or `feat(ci): add configuration validation`.

### Organization-state requests

This repository does not currently provide an organization-request form or request-to-PR automation. Until a form is implemented, open a regular issue titled with the `feat(org):` scope, describe the requested outcome, and wait for maintainer triage. Filing an issue does not create a proposal PR or change organization state.

The first intended form is **Create repository**. It is planned, not currently available. The test control repository's [`create-repository.yml`](https://github.com/orang-gaboets-test/octostate-control-test/blob/main/.github/ISSUE_TEMPLATE/create-repository.yml) is a reference for expected fields, not an active form or contract for this repository:

| Field | Planned use |
| --- | --- |
| Repository name | Required. The reference form allows ASCII letters, digits, dots, hyphens, and underscores; target policy must be confirmed before the form is enabled. |
| Visibility | Required; the reference form offers `private` or `public`. Target policy must be confirmed before the form is enabled. |
| Template repository | Required owner/name source in the reference form; target policy must be confirmed. |
| Reason | Required explanation of the request. |
| Description | Optional short purpose. |
| Homepage | Optional URL. |
| Topics | Optional, one per line. |
| Team access | Optional existing managed team slugs, one per line, grouped by `pull`, `triage`, `push`, `maintain`, or `admin`. The reference form requires each team to appear under only one permission field; target teams and allowed permissions must be verified by maintainers. |

The reference form assigns `octostate` and `repository`; those labels are not the target repository's routing convention. Classify organization requests with `organization-request` and the relevant resource label: `repository-management` for repository changes, `team-management` for team changes, `access-management` for membership and permission requests, or `organization-settings` for organization-wide settings. Maintainers apply labels during triage when submitters cannot assign them. Future request forms should follow this taxonomy. Routing remains label-based; maintainers may place triaged requests on a configured Project board, but this guide does not promise automatic Project assignment.

Member invitation, team creation, and other organization-request forms are not available in this repository. Do not treat the reference repository's forms or automation as evidence that those request types are supported here.

## From request to approved change

Once repository-request handling exists, maintainers will triage the request and prepare a proposal PR that shows the desired-state change. That request form and issue-to-PR automation are outside [Issue #1](https://github.com/orang-gaboets/octostate-control/issues/1) and [Issue #2](https://github.com/orang-gaboets/octostate-control/issues/2) and are not implemented yet. The `.github/workflows/validate.yml` workflow validates the fixed `config/organization.yaml` path. Before it is enforced, maintainers must configure its Actions event policy, environments, Apps, and required status rule as described below. Preflight is not an apply. Any future live apply must run separately after merge with its own organization-write credential.

[Issue #1](https://github.com/orang-gaboets/octostate-control/issues/1) separately proposes a manually triggered initial bootstrap that creates a baseline PR. It is read-only against the organization; it does not merge or apply the baseline.

## Titles and commits

Use Conventional Commit-style subjects for issues and commits:

```text
type(scope): short summary
```

Examples:

- `docs: explain repository request fields`
- `feat(org): request a service repository`
- `feat(ci): validate desired-state changes`

Use `docs` for documentation, `feat` for a requested capability, and `fix` for a correction. Keep the scope short and meaningful when one helps distinguish the area.

## Review, testing, and approval

- Submit changes through a PR and wait for a human maintainer review. Do not approve or merge your own change.
- Run checks relevant to the changed files and describe what you ran. The unprivileged PR workflow runs `go test ./...`, `go vet ./...`, `go build ./...`, builds the helper with `go build -o /tmp/control-gate ./cmd/control-gate`, and, when bootstrap code is present, runs `ruby .github/scripts/test_bootstrap_organization.rb`. Run each applicable suite locally.
- Workflow changes must preserve the trusted-main checkout, credential separation, revision checks, public-output limits, and read-only preflight boundary.
- The default CODEOWNERS owner is `@orang-gaboets/octostate-control-maintainers`, currently visible with `maintain` access. This confirms repository access for code-owner review but does not establish bootstrap eligibility; maintainers must separately verify active authorized membership and the remaining prerequisites in [Issue #1](https://github.com/orang-gaboets/octostate-control/issues/1). After `.github/CODEOWNERS` merges, maintainers must enable required code-owner approval in the `main` branch ruleset.
- Approval of a PR is separate from organization apply. No issue, label, or preflight result authorizes an apply by itself.

## Pull request validation setup

The unprivileged [control-repository test workflow](.github/workflows/test-control-repository.yml) runs for PRs targeting `main` when opened, updated, reopened, or retargeted, without path filters. It checks out the PR merge revision with `contents: read` and no secrets, runs `go test ./...`, `go vet ./...`, `go build ./...`, builds the Go gate helper, and runs `ruby .github/scripts/test_bootstrap_organization.rb` whenever bootstrap code or its suite is present. If bootstrap implementation or workflow code exists without the Ruby test suite, the job fails closed. It then uses the Go gate helper to wait up to six minutes for a completed `Octostate / configuration gate` status tagged for that same PR event. Before accepting a final status, it verifies through the public Actions API that the linked run belongs to the trusted validation workflow, matches the PR revisions, and is from that run's current attempt. A vet or build failure fails this required test job. The polling check rejects an earlier successful attempt when it runs, but it cannot revoke an already successful commit status. Manually rerunning only the trusted workflow does not trigger this test workflow; create a new PR event, such as a new commit, to refresh both checks. This is the intended test check: `Control repository tests / Control repository unit tests`.

The privileged [configuration validation workflow](.github/workflows/validate.yml) also triggers for PRs targeting `main` when opened, updated, reopened, or retargeted. It does not filter by changed paths, so unrelated PRs receive a successful no-op gate. It checks only the exact `config/organization.yaml` entry in the current base and test-merge trees. It reads that file as data and never checks out or runs PR code. A base-only update does not trigger `pull_request_target`; with strict up-to-date checks enabled, GitHub keeps the PR blocked until its branch is updated against `main`. That branch update triggers a fresh run. Rerunning the original event after `main` advances fails the revision check by design.

Offline validation runs for a changed configuration. Read-only live preflight runs only after offline validation passes and a maintainer approves the protected environment. The public status reports pass or failure without live resource IDs, values, action categories, counts, or raw CLI output. The successful preflight summary contains only a fixed pass message. The PR diff shows the desired configuration, not Octostate's actual reconciliation actions. A maintainer-only report of those live actions is not implemented. Environment approval protects credential release; it does not make ordinary workflow logs or artifacts private. Keep detailed live results out of those outputs and keep Issue #2 open until an access-controlled preview is agreed and implemented.

The trusted workflow includes `always()` finalization and binds each producer's successful result to the current `GITHUB_RUN_ATTEMPT`. To produce a successful status in a full rerun, resolve and publish pending must both come from the new attempt. Partial reruns that reuse successful outputs from an earlier attempt fail closed; on an unrelated PR, validation and preflight must be skipped with empty outputs. These checks guard the final published status after finalization runs. They do not invalidate a prior successful status during the interval before a rerun publishes pending, or if a run is cancelled before then. GitHub can continue to see the earlier App commit status and the separate unprivileged test check as successful on the same SHA. Do not enable these as mandatory merge checks until an independently approved design closes that merge-time window. The polling helper's attempt check is not a merge-time revocation mechanism.

Before enabling the gate, a maintainer must complete these repository settings after both workflows have merged:

- Allow the `pull_request_target` event only for `.github/workflows/validate.yml` in the repository Actions execution policy. GitHub blocks this event by default for public repositories.
- Create the `octostate-preflight` environment. Require review by `octostate-control-maintainers`, enable prevent-self-review, disable administrator bypass, and restrict deployments to protected `main`.
- Install a dedicated preflight GitHub App with repository selection set to **All repositories** so current and future repositories are covered. The workflow checks this installation setting at runtime and fails closed for a selected-repository installation because Octostate could otherwise mistake an inaccessible existing repository for a new one. Grant organization `Members: read` and repository `Administration: read` and `Metadata: read`, which the pinned Octostate preflight needs for its live reads and probes. Add the App client ID as the environment variable `OCTOSTATE_PREFLIGHT_APP_CLIENT_ID` and its private key as `OCTOSTATE_PREFLIGHT_APP_PRIVATE_KEY`.
- Create `octostate-status`, restrict deployments to `main`, and disable administrator bypass. Install a separate status App only on `octostate-control` with `Statuses: write`. Set `OCTOSTATE_STATUS_APP_CLIENT_ID` and `OCTOSTATE_STATUS_APP_PRIVATE_KEY` in that environment.
- Enable required CODEOWNERS approval before relying on the PR-defined test workflow check or releasing protected workflow credentials. Keep the current one-approval rule, squash-only merge rule, and empty bypass list.
- Verify both Apps' installation permissions and environment settings, then exercise an unrelated PR, an invalid configuration, a valid representative configuration, and an App-created PR. Confirm the gate appears on the latest test-merge revision and that failed or unavailable preflight publishes failure. These runs verify workflow behavior but do not establish merge blocking.
- Do not enable required status checks until an independently approved design closes the same-SHA rerun window described above and representative runs verify merge-time behavior. After that, require `Control repository tests / Control repository unit tests` from GitHub Actions and the `Octostate / configuration gate` commit status from the status App, selecting that App as the required source. The App status is published on the verified test-merge commit. Do not require the `Publish final gate result` Actions job as the PR gate: `pull_request_target` runs in the default-branch context, so that job check is not bound to the tested merge commit. Require the branch to be up to date; the final job also fails if status publication or any required phase is unavailable.
- Keep `BOOTSTRAP_ENABLED` unset until the unit-test workflow is required and verified on a PR that includes the bootstrap test suite.

### Initial deployment rollout

The trusted workflow uses `pull_request_target` and is read from the default branch. On PR #6, it cannot run until its first deployment merge places `validate.yml` on `main`. Treat that as a one-time bootstrap dependency, not a successful gate result or a reason to relax protections.

#### Before the initial deployment merge

1. Complete independent code and security reviews of PR #6.
2. Verify that applicable unit tests, vet, build, and workflow validation checks pass.
3. Confirm from the latest PR run that the only CI failure is the expected fresh-gate-status wait: Go tests, vet, and build passed, while `validate.yml` is not yet on `main`. Any other failure blocks the rollout.
4. Obtain maintainer approval for the one-time initial deployment merge under the existing review and repository protection rules. Do not bypass review, mark a failed check successful, or weaken protections.

#### After the initial deployment merge

5. Configure and verify the required Apps, protected environments, `pull_request_target` event policy, and repository settings. Preserve the current approval requirements and empty bypass list.
6. Exercise representative follow-up PRs, including unrelated changes, valid and invalid configuration, a maintainer-approved preflight, and an App-created PR. Verify the gate and fresh status against the latest test-merge revision.
7. Enable and verify mandatory status checks from their intended sources with strict up-to-date checks only after an independently approved design closes the same-SHA rerun window described above and representative runs verify the merge-time behavior. Representative runs alone do not close that window. Preserve existing review rules.
8. Close Issue #2 only after its agreed acceptance criteria, including a reviewable reconciliation preview through an approved protected mechanism, are satisfied.

Automations that create or update proposal PRs must use a GitHub App token or another token that triggers Actions. `GITHUB_TOKEN` does not start this trusted workflow for bot-created PRs.

The workflow pins [Octostate v1.3.0](https://github.com/orang-gaboets/octostate/releases/tag/v1.3.0) and checks the release archive against the published Linux AMD64 digest. It uses `config validate` offline and `config apply --check --require-executable --expected-org orang-gaboets` for the trusted preflight. Unsupported destructive drift is reported by Octostate as skipped. The required-executable flag makes known unfulfillable desired create or update actions fail. Missing required access fails closed. Octostate v1.3.0 collects direct team memberships only: inherited rows are excluded, and unknown membership origins are not retained. The gate cannot verify effective membership; review team membership declarations as direct memberships.

If the test workflow reports no fresh trusted gate status, confirm the `pull_request_target` event policy and status App setup, rerun the trusted gate, then rerun the required PR test check. The test check times out after six minutes if preflight approval or execution takes longer; rerun it after the trusted gate publishes its final status. For other failures, confirm the trusted workflow is using current `main`, then check the preflight environment approval and each App's installation and permissions. The public run intentionally omits raw Octostate diagnostics. Do not treat an approved workflow run as a private report: its logs and artifacts follow repository access. Use a separate maintainer-only reporting channel for detailed live reconciliation results once that mechanism is approved and implemented.
