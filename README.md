# octostate-control

`octostate-control` is the GitOps control repository for the `orang-gaboets` GitHub organization. It holds the organization's desired-state configuration and the review workflow around changes to that configuration. This repository is specific to Orang Gaboets; it is an illustrative example, not a supported clone or repository template.

The [Octostate project](https://github.com/orang-gaboets/octostate) provides the external CLI used by this repository's validation workflow. This repository is not the Octostate CLI source. The workflow pins Octostate v1.3.0 and verifies the Linux release archive checksum before use.

## Current status

The repository has PR validation and unprivileged unit-test workflows, plus code-owner guidance. It does not yet contain desired-state configuration, bootstrap automation, organization-request issue forms, or issue-to-PR automation.

| Area | Status |
| --- | --- |
| Desired state | `config/organization.yaml` is the planned location. It is not present yet; Issue [#1](https://github.com/orang-gaboets/octostate-control/issues/1) must verify that the selected Octostate release can generate and validate it. |
| Initial bootstrap | [Issue #1](https://github.com/orang-gaboets/octostate-control/issues/1) is open. It proposes a manually triggered workflow that discovers organization state and opens a baseline PR. Before discovery or repository writes, it must verify active membership in `octostate-control-maintainers` for the original and rerun actors as applicable, and fail closed if authorization is uncertain. Discovery is read-only; the workflow must not apply changes or merge the PR. |
| PR checks | [`.github/workflows/test-control-repository.yml`](.github/workflows/test-control-repository.yml) runs `go test ./...`, `go vet ./...`, and `go build ./...` for every PR to `main`, builds the gate helper, runs the Ruby bootstrap suite when bootstrap code is present, and waits for a trusted gate status tied to the same PR event and workflow attempt. It verifies the linked workflow run through the public Actions API without additional token permissions. It uses the unprivileged `pull_request` event with `contents: read` and no secrets. [`.github/workflows/validate.yml`](.github/workflows/validate.yml) validates changes to `config/organization.yaml` and requests a maintainer-approved, read-only preflight. The Actions event policy, protected environments, Apps, code-owner review, and required checks still need maintainer setup. Because the trusted workflow uses `pull_request_target`, its first deployment requires a one-time maintainer-approved merge under existing protections; follow the [staged rollout sequence](CONTRIBUTING.md#initial-deployment-rollout). After the App status is configured as required, a same-SHA rerun can leave its earlier successful status in place until the rerun publishes pending; current-attempt polling and phase checks do not close that merge-time window. Resolve this separately before enabling mandatory status checks. The public summary is sanitized and is not an action-level reconciliation preview, so keep Issue #2 open until maintainers can inspect a protected report. Neither workflow applies organization changes. |
| Organization requests | No request forms or issue-to-PR automation are available in this repository. The first intended form is **Create repository**; see [Contributing](CONTRIBUTING.md). Other request forms are not available. |
| Live apply | Post-approval apply is a future lifecycle stage, not an implemented capability and not delivered by [Issue #1](https://github.com/orang-gaboets/octostate-control/issues/1) or [Issue #2](https://github.com/orang-gaboets/octostate-control/issues/2). It needs a separate, narrowly scoped credential and a trusted post-merge workflow. |

The test repository [orang-gaboets-test/octostate-control-test](https://github.com/orang-gaboets-test/octostate-control-test) is a design reference only. Its configuration, workflows, forms, credentials, and observed CLI behavior do not establish what this repository or the Octostate CLI currently supports.

## Intended lifecycle

1. A contributor files an organization request. The planned first request form is repository creation; it is not available yet. Until then, submit a regular GitHub issue for maintainer triage.
2. After request handling is implemented, an accepted request is represented as a proposal PR that changes desired state. The issue itself never authorizes an organization mutation.
3. PR checks validate the proposed configuration and run a read-only preflight for changed desired state. The public check reports pass or fail and static coverage limits; its successful preflight summary contains only a fixed pass message, with no live action categories, names, identifiers, values, or counts. The configuration diff shows the proposed desired state, not actual live actions. Results are bound to the current target, head, and test-merge revisions. The generic preflight result does not satisfy the reviewable action-level preview requirement; Issue #2 remains open until an access-controlled maintainer report is approved and implemented.
4. A human maintainer reviews and approves the PR. The default owner is `@orang-gaboets/octostate-control-maintainers`. After this CODEOWNERS file merges, a maintainer must enable required code-owner approval in the `main` branch ruleset; this documentation change does not modify rulesets.
5. A separate, future post-merge workflow may apply the approved state using its own organization-write credential. Neither PR validation nor preflight performs this step.

[Issue #1](https://github.com/orang-gaboets/octostate-control/issues/1)'s initial bootstrap is a distinct path: an authorized maintainer starts discovery, reviews the generated baseline PR, and follows the same validation and approval boundary before any future apply capability.

## Planned repository layout

| Path | Purpose and status |
| --- | --- |
| `README.md`, `CONTRIBUTING.md`, `AGENTS.md` | Architecture, contributor process, and AI-agent boundaries. |
| `.github/CODEOWNERS` | Default review owner for all paths. |
| `config/organization.yaml` | Planned desired state; not present until bootstrap is implemented and verified. |
| `.github/workflows/test-control-repository.yml` | Runs Go tests, vet, and package builds on every PR to `main`, the Ruby bootstrap suite whenever bootstrap code is present, and waits for a trusted gate status matching the current PR event and workflow attempt. |
| `.github/workflows/validate.yml` | Validates desired-state PR changes and runs maintainer-approved read-only preflight. |
| `.github/workflows/` | Bootstrap workflow is planned but not implemented. |
| `.github/ISSUE_TEMPLATE/create-repository.yml` | Intended first organization-request form; not available yet. |

## Credential boundaries

Keep these credentials separate:

| Role | Intended access | Boundary |
| --- | --- | --- |
| Proposal PR creation | Narrow write access to this control repository, sufficient to create a branch and PR. | No organization-write permission. Do not expose it to arbitrary PR code. Use a GitHub App token when the created or updated PR must trigger validation. |
| Read-only preflight | A GitHub App installed on **All repositories** with organization Members read access and repository Administration read and Metadata read access. | Released only to the maintainer-approved `octostate-preflight` environment. The workflow verifies All repositories installation scope and never exposes the credential to untrusted code or uses it to apply changes. |
| Status publication | A separate GitHub App with only `statuses: write` on this control repository. | Used only to publish the fixed `Octostate / configuration gate` status on the verified PR test-merge commit. |
| Live apply | The minimum organization-write access needed by the future apply workflow. | Use only in the trusted post-merge workflow after review and required checks. Keep it separate from PR creation and preflight. |

Never commit credential values, private keys, tokens, or sensitive organization data. Do not print them in logs, artifacts, PR comments, or generated configuration.

## Orang Gaboets-specific setup

For PR #6's first deployment, follow the [initial rollout sequence](CONTRIBUTING.md#initial-deployment-rollout) and keep current review protections intact. Before enabling bootstrap, [Issue #1](https://github.com/orang-gaboets/octostate-control/issues/1) requires maintainers to reuse the existing `octostate-control-maintainers` team for bootstrap authorization and CODEOWNERS. Verify its visibility, active authorized membership, and sufficient repository permissions. Keep `BOOTSTRAP_ENABLED` unset until the unit-test workflow is on `main`, its required check and code-owner review requirement are configured, and a PR containing the bootstrap suite passes it. For PR validation, allow `pull_request_target` only for `.github/workflows/validate.yml`. Configure `octostate-preflight` with this team as a required reviewer, self-review disabled, bypass disabled, and deployment restricted to `main`; configure `octostate-status` for `main` with bypass disabled. Verify the Apps' permissions and both environments, then exercise unrelated, invalid, valid, and App-created PRs. Do not enable mandatory gate status checks solely because representative runs pass: resolve the same-SHA rerun window in which the old successful App commit status and separate test workflow check can remain green before the rerun publishes pending. The polling helper rejects a prior workflow attempt only when it runs; it does not revoke an existing commit status or rerun the unprivileged test workflow. Phase-output attempt binding rejects partial reruns that reuse earlier job outputs, but it also does not close this pre-pending window. After an approved merge-time design closes that window and representative runs verify it, require `Octostate / configuration gate` from the status App and `Control repository tests / Control repository unit tests` from GitHub Actions, with strict up-to-date checks. If trusted preflight takes over six minutes, rerun the required test check after the gate publishes its final status. The App status is published on the verified test-merge commit; the `Publish final gate result` Actions job check is not a substitute because `pull_request_target` runs in the default-branch context. Preserve the existing approval count, squash-only merge rule, and empty bypass list. The current ruleset has no required status context, and required code-owner approval still needs maintainer setup. Other organizations would need to adapt the organization slug, teams, repository and branch rules, GitHub App or credential setup, and approval settings.

See [CONTRIBUTING.md](CONTRIBUTING.md) for request routing and review expectations, and [AGENTS.md](AGENTS.md) for AI-agent constraints. Update this page as the workflows are implemented so current and planned behavior remain distinct.
