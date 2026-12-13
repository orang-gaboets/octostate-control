# octostate-control

`octostate-control` is the GitOps control repository for the `orang-gaboets` GitHub organization. It holds the organization's desired-state configuration and the review workflow around changes to that configuration. This repository is specific to Orang Gaboets; it is an illustrative example, not a supported clone or repository template.

The [Octostate project](https://github.com/orang-gaboets/octostate) provides the external CLI used by bootstrap. This repository is not the Octostate CLI source. Bootstrap pins Octostate v1.3.0 and verifies the Linux amd64 release archive against its published SHA-256 before use.

## Current status

The bootstrap job runs only when the repository variable `BOOTSTRAP_ENABLED` is exact lowercase `true`; with that variable unset, GitHub skips the job. This implementation does not configure the variable or environment secrets. Keep bootstrap off until maintainers complete the credential, environment, branch-rule, and private digest setup. The workflow never writes a desired-state file directly to `main`; it can only propose one PR for review. The baseline file will remain absent until that proposal is reviewed and merged.

| Area | Status |
| --- | --- |
| Desired state | `config/organization.yaml` is the baseline location. It is not present until a reviewed bootstrap PR is merged. |
| Initial bootstrap | `.github/workflows/bootstrap-organization.yml` provides a manual, main-only workflow that verifies active membership in `octostate-control-maintainers` for the original and rerun actors, reads organization state, checks it against a private exact-byte review digest, and opens a baseline PR. It does not merge or apply. |
| PR validation | Issue [#2](https://github.com/orang-gaboets/octostate-control/issues/2) remains open. Its unprivileged configuration validation and credentialed read-only PR preflight are not implemented yet. Do not enable bootstrap until those required checks are implemented and configured on `main`; the baseline PR must pass them before merge. |
| Organization requests | No request forms or issue-to-PR automation are available in this repository. The first intended form is **Create repository**; see [Contributing](CONTRIBUTING.md). Other request forms are not available. |
| Live apply | Post-approval apply is a future lifecycle stage, not an implemented capability and not delivered by [Issue #1](https://github.com/orang-gaboets/octostate-control/issues/1) or [Issue #2](https://github.com/orang-gaboets/octostate-control/issues/2). It needs a separate, narrowly scoped credential and a trusted post-merge workflow. |

The test repository [orang-gaboets-test/octostate-control-test](https://github.com/orang-gaboets-test/octostate-control-test) is a design reference only. Its configuration, workflows, forms, credentials, and observed CLI behavior do not establish what this repository or the Octostate CLI currently supports.

## Intended lifecycle

1. A contributor files an organization request. The planned first request form is repository creation; it is not available yet. Until then, submit a regular GitHub issue for maintainer triage.
2. After request handling is implemented, an accepted request is represented as a proposal PR that changes desired state. The issue itself never authorizes an organization mutation.
3. PR checks validate the proposed configuration and produce a read-only preflight summary. [Issue #2](https://github.com/orang-gaboets/octostate-control/issues/2) describes this planned gate. Preflight results must correspond to the reviewed PR revision.
4. A human maintainer reviews and approves the PR. The default owner is `@orang-gaboets/octostate-control-maintainers`. The `main` branch ruleset must require code-owner approval; bootstrap stays disabled until that live rule is verified. This workflow does not modify rulesets.
5. A separate, future post-merge workflow may apply the approved state using its own organization-write credential. Neither PR validation nor preflight performs this step.

[Issue #1](https://github.com/orang-gaboets/octostate-control/issues/1)'s initial bootstrap is a distinct path: an authorized maintainer starts discovery, reviews the generated baseline PR, and follows the same validation and approval boundary before any future apply capability.

## Repository layout

| Path | Purpose and status |
| --- | --- |
| `README.md`, `CONTRIBUTING.md`, `AGENTS.md` | Architecture, contributor process, and AI-agent boundaries. |
| `.github/CODEOWNERS` | Default review owner for all paths. The `main` ruleset must require code-owner approval before bootstrap is enabled. |
| `.github/workflows/bootstrap-organization.yml` | Manual, disabled-by-default baseline generation and PR creation. |
| `.github/scripts/bootstrap_organization.rb` | Actor, public-state, digest, inventory, duplicate, and publication gates used by bootstrap. |
| `.github/scripts/test_bootstrap_organization.rb` | Offline tests using a fake GitHub API and fake Octostate process. |
| `config/organization.yaml` | Desired-state baseline proposed by bootstrap; not present until its PR is reviewed and merged. |
| `.github/workflows/` | Issue #2 validation and PR preflight remain planned. |
| `.github/ISSUE_TEMPLATE/create-repository.yml` | Intended first organization-request form; not available yet. |

## Credential boundaries

Bootstrap uses three separate credentials. Its GitHub Actions token is read-only; neither app receives organization-write permission.

| Role | Intended access | Boundary |
| --- | --- | --- |
| Organization discovery App | `Members: read` and `Metadata: read` for `orang-gaboets`. | Used only to confirm team membership and let Octostate read the modeled organization inventory. It cannot write organization state or repository contents. |
| `GITHUB_TOKEN` | `Contents: read` and `Pull requests: read` in this repository. | Audits `main`, the fixed bootstrap branch, and all PR history. It cannot write. |
| Bootstrap writer App | `Contents: write` and `Pull requests: write`, installed only on `octostate-control`. | Minted after authorization, inventory, exact-byte digest, and offline validation gates pass. It creates one fixed branch, one file commit, and one PR. It has no organization-write permission. |
| Issue #2 read-only preflight | Separate read-only credentials for PR reconciliation. | Must not be exposed to untrusted PR code or used to apply changes. |
| Live apply | Minimum organization-write access for a future trusted post-merge workflow. | Not implemented. Keep it separate from bootstrap, PR creation, and preflight. |

Never commit credential values, private keys, tokens, or sensitive organization data. Do not print them in logs, artifacts, PR comments, or generated configuration.

## Orang Gaboets-specific setup

Before enabling bootstrap, reuse the existing `octostate-control-maintainers` team for authorization and CODEOWNERS; no separate bootstrap team is required. Verify its closed visibility, active authorized membership, and `maintain` access to this repository. The workflow checks that both `github.actor` and `github.triggering_actor` are active team members before discovery and again before its first repository write.

### Configure the workflow

Keep the repository variable `BOOTSTRAP_ENABLED` unset or set to a value other than lowercase `true` until every prerequisite below is complete. The workflow can run only through `workflow_dispatch` selected on `main`; it rejects any enable-switch value other than the exact string `true`.

1. Configure the `bootstrap` GitHub Environment so only `main` can use it. Require review by the existing `octostate-control-maintainers` team, enable **Prevent self-review**, and disable administrator bypass. Verify these protections before enabling bootstrap.
2. Create a read-only discovery GitHub App with only `Members: read` and `Metadata: read`, install it for `orang-gaboets`, and set the `bootstrap` environment variable `BOOTSTRAP_READ_APP_ID` and secret `BOOTSTRAP_READ_APP_PRIVATE_KEY`.
3. Create a separate writer GitHub App with only `Contents: write` and `Pull requests: write`. Install it only on `octostate-control`, then set the `bootstrap` environment variable `BOOTSTRAP_WRITER_APP_ID` and secret `BOOTSTRAP_WRITER_APP_PRIVATE_KEY`. The workflow also restricts the installation token to this repository.
4. Verify `main` requires code-owner approval, retains the required maintainer approval and empty bypass list, and requires the successful Issue #2 validation and preflight checks. This workflow does not change branch rules. Keep bootstrap disabled while Issue #2 is incomplete.
5. Privately generate and review the exact baseline bytes with Octostate v1.3.0. Confirm UTF-8 without a BOM, LF line endings, `organization: orang-gaboets`, all repositories `public`, all teams `closed`, inclusion of `octostate-control-maintainers`, and no pending invitations. Confirm the generated content is suitable for this public repository. Store the lowercase SHA-256 of those exact bytes as the `bootstrap` environment secret `BOOTSTRAP_APPROVED_SHA256`.
6. Only after verifying the environment restriction, app permissions, team membership, branch rules, Issue #2 checks, and reviewed digest, set the repository variable `BOOTSTRAP_ENABLED` to exact lowercase `true`.

The discovery App and Octostate output are used only in the trusted manual run. The generated YAML, generation diagnostics, and validation report stay in the runner's private temporary directory and are deleted by the final cleanup step. The workflow does not create artifacts containing them or print them to the log. The writer App token is not minted until the approved digest matches and Octostate's offline validation succeeds. The Actions token remains read-only.

### Run and troubleshoot

An active member of `octostate-control-maintainers` can use **Actions → Bootstrap organization configuration → Run workflow** and select `main`. There are no user-supplied inputs. Both the original and rerun actors must still be active members.

Octostate v1.3.0 bootstraps members, repositories, teams, team memberships, and team repository permissions. Pending invitations are excluded by default. Settings outside the release's configuration schema, including organization settings and branch protection, are not included. An inaccessible or incomplete inventory, a private repository, a `secret` team, failed validation, or any digest mismatch stops before the writer token or public PR is created. The configuration will be public in this repository and can include member usernames and resource descriptions, so inspect it privately before approving its digest.

- If an exact, one-file bootstrap PR already exists against the current `main` commit, the workflow reports it and makes no changes.
- If `config/organization.yaml` already exists on `main`, a related closed or stale PR exists, the fixed branch is orphaned, or the history is inconsistent, the workflow stops for maintainer triage. It never overwrites, force-pushes, deletes, or automatically repairs the branch.
- If the approved digest no longer matches current organization state, reproduce generation in a trusted private environment, inspect the new output, and update the environment secret only after review. Do not change the secret just to bypass a mismatch.
- If authorization or a GitHub API read fails, verify both actors and the read App's permissions and installation. The workflow intentionally hides raw API and Octostate diagnostics; reproduce a problem only in a trusted private environment.
- If publication stops after creating the branch, inspect the branch and PR history before any manual recovery. Do not reuse or delete it until its contents and base have been reviewed.

Other organizations would need to adapt the organization slug, team, repository, environment, app installations, and branch rules. This repository remains an Orang Gaboets-specific example, not a supported template.

See [CONTRIBUTING.md](CONTRIBUTING.md) for request routing and review expectations, and [AGENTS.md](AGENTS.md) for AI-agent constraints. Update this page as workflows change so current and planned behavior remain distinct.
