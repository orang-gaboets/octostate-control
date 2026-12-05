# octostate-control

`octostate-control` is the GitOps control repository for the `orang-gaboets` GitHub organization. It will hold the organization’s desired-state configuration and the review workflow around changes to that configuration. This repository is specific to Orang Gaboets; it is an illustrative example, not a supported clone or repository template.

The [Octostate project](https://github.com/orang-gaboets/octostate) provides an external CLI that planned automation will invoke. This repository is not the Octostate CLI source. The CLI release, supported commands, configuration-generation support, and exit-code behavior must be verified before workflows depend on them.

## Current status

The repository currently has foundational documentation and code-owner guidance. It does not yet contain the desired-state configuration, automation workflows, organization-request issue forms, or issue-to-PR automation described below.

| Area | Status |
| --- | --- |
| Desired state | `config/organization.yaml` is the planned location. It is not present yet; Issue [#1](https://github.com/orang-gaboets/octostate-control/issues/1) must verify that the selected Octostate release can generate and validate it. |
| Initial bootstrap | [Issue #1](https://github.com/orang-gaboets/octostate-control/issues/1) is open. It proposes a manually triggered, maintainer-authorized workflow that discovers organization state and opens a baseline PR. Before discovery or repository writes, it must verify active membership in `octostate-maintainers` for the original and rerun actors as applicable, and fail closed if authorization is uncertain. Discovery is read-only; the workflow must not apply changes or merge the PR. |
| PR validation | Issue [#2](https://github.com/orang-gaboets/octostate-control/issues/2) is open. It proposes unprivileged configuration validation plus a separate, credentialed read-only reconciliation preflight for PRs. It must not apply changes. |
| Organization requests | No request forms or issue-to-PR automation are available in this repository. The first intended form is **Create repository**; see [Contributing](CONTRIBUTING.md). Other request forms are not available. |
| Live apply | Post-approval apply is a future lifecycle stage, not an implemented capability and not delivered by [Issue #1](https://github.com/orang-gaboets/octostate-control/issues/1) or [Issue #2](https://github.com/orang-gaboets/octostate-control/issues/2). It needs a separate, narrowly scoped credential and a trusted post-merge workflow. |

The test repository [orang-gaboets-test/octostate-control-test](https://github.com/orang-gaboets-test/octostate-control-test) is a design reference only. Its configuration, workflows, forms, credentials, and observed CLI behavior do not establish what this repository or the Octostate CLI currently supports.

## Intended lifecycle

1. A contributor files an organization request. The planned first request form is repository creation; it is not available yet. Until then, submit a regular GitHub issue for maintainer triage.
2. After request handling is implemented, an accepted request is represented as a proposal PR that changes desired state. The issue itself never authorizes an organization mutation.
3. PR checks validate the proposed configuration and produce a read-only preflight summary. [Issue #2](https://github.com/orang-gaboets/octostate-control/issues/2) describes this planned gate. Preflight results must correspond to the reviewed PR revision.
4. A human maintainer reviews and approves the PR. The default owner is `@orang-gaboets/octostate-control-maintainers`. That team was verified as visible with `maintain` access on 2026-12-06. After this CODEOWNERS file merges, a maintainer must enable required code-owner approval in the `main` branch ruleset; this documentation change does not modify rulesets.
5. A separate, future post-merge workflow may apply the approved state using its own organization-write credential. Neither PR validation nor preflight performs this step.

[Issue #1](https://github.com/orang-gaboets/octostate-control/issues/1)’s initial bootstrap is a distinct path: an authorized maintainer starts discovery, reviews the generated baseline PR, and follows the same validation and approval boundary before any future apply capability.

## Planned repository layout

| Path | Purpose and status |
| --- | --- |
| `README.md`, `CONTRIBUTING.md`, `AGENTS.md` | Architecture, contributor process, and AI-agent boundaries. |
| `.github/CODEOWNERS` | Default review owner for all paths. |
| `config/organization.yaml` | Planned desired state; not present until bootstrap is implemented and verified. |
| `.github/workflows/` | Planned bootstrap and PR validation workflows; no such workflows are implemented here yet. |
| `.github/ISSUE_TEMPLATE/create-repository.yml` | Intended first organization-request form; not available yet. |

## Credential boundaries

The exact credential types, secret names, and permission sets are not decided. When automation is implemented, keep these roles separate:

| Role | Intended access | Boundary |
| --- | --- | --- |
| Proposal PR creation | Narrow write access to this control repository, sufficient to create a branch and PR. | No organization-write permission. Do not expose it to arbitrary PR code. |
| Read-only preflight | Read-only access needed to inspect organization state and produce a reconciliation preview. | Never use it to apply changes or expose it to untrusted code. |
| Live apply | The minimum organization-write access needed by the future apply workflow. | Use only in the trusted post-merge workflow after review and required checks. Keep it separate from PR creation and preflight. |

Never commit credential values, private keys, tokens, or sensitive organization data. Do not print them in logs, artifacts, PR comments, or generated configuration.

## Orang Gaboets-specific setup

Before bootstrap, [Issue #1](https://github.com/orang-gaboets/octostate-control/issues/1) requires maintainers to create and configure the `octostate-maintainers` organization team and verify its authorized membership and repository permissions. The code-owner team `octostate-control-maintainers` is a separate team. Other organizations would need to adapt the organization slug, teams, repository and branch rules, GitHub App or credential setup, and approval settings. The eventual Octostate version and credential configuration must be selected and reviewed before workflow implementation.

See [CONTRIBUTING.md](CONTRIBUTING.md) for request routing and review expectations, and [AGENTS.md](AGENTS.md) for AI-agent constraints. Update this page as the workflows are implemented so current and planned behavior remain distinct.
