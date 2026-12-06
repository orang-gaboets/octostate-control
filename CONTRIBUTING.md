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

Once repository-request handling exists, maintainers will triage the request and prepare a proposal PR that shows the desired-state change. That request form and issue-to-PR automation are outside [Issue #1](https://github.com/orang-gaboets/octostate-control/issues/1) and [Issue #2](https://github.com/orang-gaboets/octostate-control/issues/2) and are not implemented yet. A proposal PR is expected to run the planned [Issue #2](https://github.com/orang-gaboets/octostate-control/issues/2) configuration validation and read-only preflight, then receive human maintainer review. Preflight is not an apply. Any future live apply must run separately after merge with its own organization-write credential.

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
- Run checks relevant to the changed files and describe what you ran. The target repository does not yet have configuration/workflow checks; do not claim planned checks have passed.
- When workflow or configuration behavior is added, tests must cover untrusted PR changes, credential separation, stale revisions, and the read-only nature of preflight as required by [Issue #2](https://github.com/orang-gaboets/octostate-control/issues/2).
- The default CODEOWNERS owner is `@orang-gaboets/octostate-control-maintainers`, currently visible with `maintain` access. This confirms repository access for code-owner review but does not establish bootstrap eligibility; maintainers must separately verify active authorized membership and the remaining prerequisites in [Issue #1](https://github.com/orang-gaboets/octostate-control/issues/1). After `.github/CODEOWNERS` merges, maintainers must enable required code-owner approval in the `main` branch ruleset.
- Approval of a PR is separate from organization apply. No issue, label, or preflight result authorizes an apply by itself.
