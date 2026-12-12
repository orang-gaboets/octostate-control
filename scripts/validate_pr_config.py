#!/usr/bin/env python3
"""Validate the fixed desired-state file as untrusted data in trusted CI."""

from __future__ import annotations

import argparse
import base64
import binascii
import json
import os
import re
import shutil
import subprocess
import sys
import tempfile
import time
from dataclasses import dataclass
from pathlib import Path
from urllib.error import HTTPError, URLError
from urllib.parse import urlencode
from urllib.request import Request, urlopen

if __package__:
    from .wait_for_gate_status import event_marker
else:
    from wait_for_gate_status import event_marker


EXPECTED_REPOSITORY = "orang-gaboets/octostate-control"
EXPECTED_ORGANIZATION = "orang-gaboets"
CONFIG_PATH = "config/organization.yaml"
STATUS_CONTEXT = "Octostate / configuration gate"
MAX_CONFIG_BYTES = 16 * 1024 * 1024
MAX_API_RESPONSE_BYTES = 24 * 1024 * 1024
API_TIMEOUT_SECONDS = 30
CLI_TIMEOUT_SECONDS = 180
SHA_PATTERN = re.compile(r"(?:[0-9a-f]{40}|[0-9a-f]{64})\Z")
PR_ACTIONS = {"opened", "synchronize", "reopened", "edited"}


class GateError(Exception):
    """A deliberately non-diagnostic error suitable for public CI logs."""


@dataclass(frozen=True)
class Candidate:
    base_sha: str
    head_sha: str
    status_sha: str
    config_blob_sha: str | None
    config_changed: bool


def valid_sha(value: object) -> bool:
    return isinstance(value, str) and SHA_PATTERN.fullmatch(value) is not None


def config_blob(tree: dict) -> str | None:
    if tree.get("truncated") is not False:
        raise ValueError("Git tree is truncated or malformed")

    entries = tree.get("tree")
    if not isinstance(entries, list):
        raise ValueError("Git tree is malformed")

    matches = [entry for entry in entries if isinstance(entry, dict) and entry.get("path") == CONFIG_PATH]
    if len(matches) > 1:
        raise ValueError("Git tree contains duplicate configuration paths")
    if not matches:
        return None

    entry = matches[0]
    if entry.get("type") != "blob" or entry.get("mode") != "100644":
        raise ValueError("Configuration must be a regular file")

    blob_sha = entry.get("sha")
    if not valid_sha(blob_sha):
        raise ValueError("Configuration blob identifier is malformed")
    size = entry.get("size")
    if size is not None:
        if isinstance(size, bool) or not isinstance(size, int) or size < 0:
            raise ValueError("Configuration size is malformed")
        if size > MAX_CONFIG_BYTES:
            raise ValueError("Configuration exceeds the supported size")
    return blob_sha


def resolve_candidate(
    *,
    event: dict,
    current_pr: dict,
    merge_commit: dict,
    base_tree: dict,
    merge_tree: dict,
    workflow_sha: str,
    repository: str,
) -> Candidate:
    event_pr = event.get("pull_request")
    action = event.get("action")
    if action not in PR_ACTIONS or not isinstance(event_pr, dict):
        raise ValueError("Unsupported pull request event")
    if repository != EXPECTED_REPOSITORY:
        raise ValueError("Unexpected repository")
    if event.get("repository", {}).get("full_name") != repository:
        raise ValueError("Event repository does not match the workflow repository")

    event_base = event_pr.get("base", {})
    event_head = event_pr.get("head", {})
    current_base = current_pr.get("base", {})
    current_head = current_pr.get("head", {})
    if event_pr.get("number") != current_pr.get("number") or current_pr.get("state") != "open":
        raise ValueError("Pull request is no longer current and open")
    if event_base.get("ref") != "main" or current_base.get("ref") != "main":
        raise ValueError("Pull request does not target main")

    base_sha = current_base.get("sha")
    head_sha = current_head.get("sha")
    merge_sha = current_pr.get("merge_commit_sha")
    if not all(valid_sha(value) for value in (base_sha, head_sha, merge_sha, workflow_sha)):
        raise ValueError("Pull request revision is unavailable")
    if event_base.get("sha") != base_sha or event_head.get("sha") != head_sha:
        raise ValueError("Pull request event is stale")
    if workflow_sha != base_sha:
        raise ValueError("Workflow source is not the current target revision")

    if merge_commit.get("sha") != merge_sha:
        raise ValueError("Test merge revision is stale")
    parents = merge_commit.get("parents")
    if not isinstance(parents, list) or len(parents) != 2:
        raise ValueError("Test merge commit is malformed")
    if [parent.get("sha") for parent in parents if isinstance(parent, dict)] != [base_sha, head_sha]:
        raise ValueError("Test merge commit does not match the current pull request")

    base_blob_sha = config_blob(base_tree)
    candidate_blob_sha = config_blob(merge_tree)
    if base_blob_sha is not None and candidate_blob_sha is None:
        raise ValueError("Removing desired-state configuration is not supported")

    return Candidate(
        base_sha=base_sha,
        head_sha=head_sha,
        status_sha=merge_sha,
        config_blob_sha=candidate_blob_sha,
        config_changed=base_blob_sha != candidate_blob_sha,
    )


def decode_config_blob(blob: dict) -> bytes:
    if blob.get("encoding") != "base64" or not isinstance(blob.get("content"), str):
        raise ValueError("Git blob encoding is unsupported")
    encoded = "".join(blob["content"].split())
    if len(encoded) > ((MAX_CONFIG_BYTES + 2) // 3) * 4:
        raise ValueError("Configuration exceeds the supported size")
    try:
        content = base64.b64decode(encoded, validate=True)
    except (binascii.Error, ValueError) as error:
        raise ValueError("Git blob content is malformed") from error
    if len(content) > MAX_CONFIG_BYTES:
        raise ValueError("Configuration exceeds the supported size")
    return content


def preflight_summary(output: bytes) -> str:
    try:
        result = json.loads(output)
    except (json.JSONDecodeError, UnicodeDecodeError) as error:
        raise GateError() from error
    if not isinstance(result, dict) or result.get("status") != "check":
        raise GateError()
    data = result.get("data")
    if (
        not isinstance(data, dict)
        or not isinstance(data.get("checked_actions"), list)
        or not isinstance(data.get("skipped_actions"), list)
    ):
        raise GateError()
    if any(
        not isinstance(action, dict)
        for actions in (data["checked_actions"], data["skipped_actions"])
        for action in actions
    ):
        raise GateError()

    return "\n".join(
        (
            "## Read-only preflight summary",
            "",
            "The preflight passed. This workflow summary omits live organization resource and action details.",
        )
    )


def write_step_summary(markdown: str):
    summary_path = os.environ.get("GITHUB_STEP_SUMMARY")
    if not summary_path:
        raise GateError()
    with Path(summary_path).open("a", encoding="utf-8") as summary:
        summary.write(markdown + "\n")


def base64url_json(value: dict) -> str:
    encoded = json.dumps(value, separators=(",", ":")).encode("utf-8")
    return base64.urlsafe_b64encode(encoded).decode("ascii").rstrip("=")


def app_jwt(client_id: str, private_key: str) -> str:
    now = int(time.time())
    signing_input = ".".join(
        (
            base64url_json({"alg": "RS256", "typ": "JWT"}),
            base64url_json({"iat": now - 60, "exp": now + 300, "iss": client_id}),
        )
    )
    normalized_key = private_key.replace("\\n", "\n").strip()
    if not normalized_key.startswith("-----BEGIN"):
        raise GateError()

    with tempfile.TemporaryDirectory(prefix="octostate-app-jwt-") as directory:
        key_path = Path(directory) / "app-private-key.pem"
        key_path.write_text(normalized_key + "\n", encoding="utf-8")
        key_path.chmod(0o600)
        try:
            signature = subprocess.run(
                ["openssl", "dgst", "-sha256", "-sign", str(key_path)],
                input=signing_input.encode("ascii"),
                stdout=subprocess.PIPE,
                stderr=subprocess.PIPE,
                timeout=15,
                check=False,
            )
        except (OSError, subprocess.TimeoutExpired) as error:
            raise GateError() from error
        if signature.returncode != 0 or not signature.stdout:
            raise GateError()

    encoded_signature = base64.urlsafe_b64encode(signature.stdout).decode("ascii").rstrip("=")
    return f"{signing_input}.{encoded_signature}"


def verify_preflight_installation_scope():
    client_id = os.environ.get("OCTOSTATE_PREFLIGHT_APP_CLIENT_ID", "")
    private_key = os.environ.get("OCTOSTATE_PREFLIGHT_APP_PRIVATE_KEY", "")
    installation_id = os.environ.get("OCTOSTATE_PREFLIGHT_INSTALLATION_ID", "")
    if not client_id or not private_key or not installation_id.isdigit() or installation_id == "0":
        raise GateError()

    token = app_jwt(client_id, private_key)
    api_url = os.environ.get("GITHUB_API_URL", "https://api.github.com").rstrip("/")
    request = Request(
        f"{api_url}/app/installations/{installation_id}",
        headers={
            "Accept": "application/vnd.github+json",
            "Authorization": f"Bearer {token}",
            "X-GitHub-Api-Version": "2022-11-28",
        },
    )
    try:
        with urlopen(request, timeout=API_TIMEOUT_SECONDS) as response:
            payload = response.read(MAX_API_RESPONSE_BYTES + 1)
        if len(payload) > MAX_API_RESPONSE_BYTES:
            raise GateError()
        installation = json.loads(payload)
    except (HTTPError, URLError, TimeoutError, json.JSONDecodeError, UnicodeDecodeError, OSError) as error:
        raise GateError() from error

    account = installation.get("account", {})
    if (
        installation.get("target_type") != "Organization"
        or str(account.get("login", "")).casefold() != EXPECTED_ORGANIZATION.casefold()
        or installation.get("repository_selection") != "all"
        or installation.get("suspended_at") is not None
    ):
        raise GateError()


class GitHubAPI:
    def __init__(self, token: str, repository: str):
        if repository != EXPECTED_REPOSITORY or not token:
            raise GateError()
        self.repository = repository
        self.base_url = os.environ.get("GITHUB_API_URL", "https://api.github.com").rstrip("/")
        self.token = token

    def request(self, path: str, *, query: dict | None = None, body: dict | None = None):
        url = f"{self.base_url}{path}"
        if query:
            url = f"{url}?{urlencode(query)}"
        data = json.dumps(body).encode("utf-8") if body is not None else None
        request = Request(
            url,
            data=data,
            method="POST" if body is not None else "GET",
            headers={
                "Accept": "application/vnd.github+json",
                "Authorization": f"Bearer {self.token}",
                "X-GitHub-Api-Version": "2022-11-28",
                "Content-Type": "application/json",
            },
        )
        try:
            with urlopen(request, timeout=API_TIMEOUT_SECONDS) as response:
                payload = response.read(MAX_API_RESPONSE_BYTES + 1)
            if len(payload) > MAX_API_RESPONSE_BYTES:
                raise GateError()
            return json.loads(payload)
        except (HTTPError, URLError, TimeoutError, json.JSONDecodeError, OSError) as error:
            raise GateError() from error

    def get(self, path: str, *, query: dict | None = None):
        return self.request(path, query=query)

    def post(self, path: str, body: dict):
        return self.request(path, body=body)

    def current_candidate(self) -> tuple[Candidate, dict]:
        repository = self.repository
        event_path = os.environ.get("GITHUB_EVENT_PATH")
        if not event_path:
            raise GateError()
        try:
            event = json.loads(Path(event_path).read_text(encoding="utf-8"))
        except (OSError, json.JSONDecodeError, UnicodeDecodeError) as error:
            raise GateError() from error
        if not isinstance(event, dict):
            raise GateError()

        if os.environ.get("GITHUB_EVENT_NAME") != "pull_request_target":
            raise GateError()
        action = os.environ.get("GITHUB_EVENT_ACTION")
        if action not in PR_ACTIONS or event.get("action") != action:
            raise GateError()

        event_pr = event.get("pull_request")
        if not isinstance(event_pr, dict) or not isinstance(event_pr.get("number"), int):
            raise GateError()
        number = event_pr["number"]
        prefix = f"/repos/{repository}"
        current_pr = self.get(f"{prefix}/pulls/{number}")
        base_sha = current_pr.get("base", {}).get("sha")
        merge_sha = current_pr.get("merge_commit_sha")
        if not valid_sha(base_sha) or not valid_sha(merge_sha):
            raise GateError()
        base_commit = self.get(f"{prefix}/git/commits/{base_sha}")
        merge_commit = self.get(f"{prefix}/git/commits/{merge_sha}")
        if not isinstance(base_commit, dict) or not isinstance(merge_commit, dict):
            raise GateError()
        base_tree_info = base_commit.get("tree")
        merge_tree_info = merge_commit.get("tree")
        if (
            base_commit.get("sha") != base_sha
            or not isinstance(base_tree_info, dict)
            or not isinstance(merge_tree_info, dict)
        ):
            raise GateError()
        base_tree_sha = base_tree_info.get("sha")
        merge_tree_sha = merge_tree_info.get("sha")
        if not valid_sha(base_tree_sha) or not valid_sha(merge_tree_sha):
            raise GateError()
        base_tree = self.get(f"{prefix}/git/trees/{base_tree_sha}", query={"recursive": "1"})
        merge_tree = self.get(f"{prefix}/git/trees/{merge_tree_sha}", query={"recursive": "1"})
        try:
            candidate = resolve_candidate(
                event=event,
                current_pr=current_pr,
                merge_commit=merge_commit,
                base_tree=base_tree,
                merge_tree=merge_tree,
                workflow_sha=os.environ.get("GITHUB_WORKFLOW_SHA", ""),
                repository=repository,
            )
        except (AttributeError, TypeError, ValueError) as error:
            raise GateError() from error
        return candidate, event

    def config_bytes(self, blob_sha: str) -> bytes:
        if not valid_sha(blob_sha):
            raise GateError()
        try:
            return decode_config_blob(self.get(f"/repos/{self.repository}/git/blobs/{blob_sha}"))
        except (AttributeError, TypeError, ValueError) as error:
            raise GateError() from error


def write_outputs(values: dict[str, str]):
    output_path = os.environ.get("GITHUB_OUTPUT")
    if not output_path:
        raise GateError()
    with Path(output_path).open("a", encoding="utf-8") as output:
        for name, value in values.items():
            if "\n" in value or "\r" in value:
                raise GateError()
            output.write(f"{name}={value}\n")


def candidate_outputs(candidate: Candidate):
    return {
        "base_sha": candidate.base_sha,
        "head_sha": candidate.head_sha,
        "status_sha": candidate.status_sha,
        "config_changed": str(candidate.config_changed).lower(),
        "config_blob_sha": candidate.config_blob_sha or "none",
    }


def check_revision(api: GitHubAPI, candidate: Candidate):
    current, _ = api.current_candidate()
    if current != candidate:
        raise GateError()


def load_expected_candidate(api: GitHubAPI) -> Candidate:
    candidate, _ = api.current_candidate()
    expected = Candidate(
        base_sha=os.environ.get("EXPECTED_BASE_SHA", ""),
        head_sha=os.environ.get("EXPECTED_HEAD_SHA", ""),
        status_sha=os.environ.get("EXPECTED_STATUS_SHA", ""),
        config_blob_sha=(
            None
            if os.environ.get("EXPECTED_CONFIG_BLOB_SHA") in (None, "", "none")
            else os.environ["EXPECTED_CONFIG_BLOB_SHA"]
        ),
        config_changed=os.environ.get("EXPECTED_CONFIG_CHANGED") == "true",
    )
    if candidate != expected:
        raise GateError()
    return candidate


def publish_pending(api: GitHubAPI, event: dict):
    candidate = load_expected_candidate(api)
    publish_status(api, "pending", candidate, event)


def final_status_state(
    *,
    resolution_result: str,
    pending_result: str,
    candidate: Candidate | None,
    validation_result: str,
    preflight_result: str,
) -> str:
    if resolution_result != "success" or pending_result != "success" or candidate is None:
        return "failure"
    if not candidate.config_changed:
        return "success"
    if validation_result == "passed" and preflight_result == "passed":
        return "success"
    return "failure"


def run_cli(api: GitHubAPI, candidate: Candidate, command: str) -> str | None:
    if not candidate.config_changed or not candidate.config_blob_sha:
        raise GateError()
    check_revision(api, candidate)
    content = api.config_bytes(candidate.config_blob_sha)
    with tempfile.TemporaryDirectory(prefix="octostate-pr-config-") as temporary_dir:
        config_dir = Path(temporary_dir) / "config"
        config_dir.mkdir()
        (config_dir / "organization.yaml").write_bytes(content)
        binary = shutil.which(os.environ.get("OCTOSTATE_BIN", "octostate"))
        if binary is None:
            raise GateError()

        environment = os.environ.copy()
        for name in (
            "OCTOSTATE_GITHUB_TOKEN",
            "GH_TOKEN",
            "GITHUB_TOKEN",
            "OCTOSTATE_PREFLIGHT_APP_CLIENT_ID",
            "OCTOSTATE_PREFLIGHT_APP_PRIVATE_KEY",
            "OCTOSTATE_PREFLIGHT_INSTALLATION_ID",
            "OCTOSTATE_STATUS_APP_PRIVATE_KEY",
            "OCTOSTATE_STATUS_TOKEN",
        ):
            environment.pop(name, None)

        if command == "validate":
            arguments = [binary, "config", "validate", "--config-dir", str(config_dir)]
        else:
            token = os.environ.get("OCTOSTATE_GITHUB_TOKEN")
            if not token:
                raise GateError()
            arguments = [
                binary,
                "config",
                "apply",
                "--config-dir",
                str(config_dir),
                "--expected-org",
                EXPECTED_ORGANIZATION,
                "--check",
                "--require-executable",
            ]
            environment["OCTOSTATE_GITHUB_TOKEN"] = token

        try:
            result = subprocess.run(
                arguments,
                env=environment,
                stdin=subprocess.DEVNULL,
                stdout=subprocess.PIPE,
                stderr=subprocess.PIPE,
                timeout=CLI_TIMEOUT_SECONDS,
                check=False,
            )
        except (OSError, subprocess.TimeoutExpired) as error:
            raise GateError() from error
        if result.returncode != 0:
            raise GateError()
        return preflight_summary(result.stdout) if command == "preflight" else None


def status_description(state: str) -> str:
    return {
        "pending": "Trusted configuration gate is running.",
        "success": "Trusted configuration gate passed.",
        "failure": "Configuration validation or trusted preflight needs maintainer attention.",
    }[state]


def publish_status(api: GitHubAPI, state: str, candidate: Candidate | None, event: dict):
    if state not in {"pending", "success", "failure"}:
        raise GateError()
    if state == "success" and candidate is None:
        raise GateError()

    run_id = os.environ.get("GITHUB_RUN_ID", "")
    run_attempt = os.environ.get("GITHUB_RUN_ATTEMPT", "")
    if not run_id.isdigit() or not run_attempt.isdigit():
        raise GateError()
    run = api.get(f"/repos/{api.repository}/actions/runs/{run_id}")
    if run.get("status") != "in_progress" or str(run.get("run_attempt")) != run_attempt:
        raise GateError()

    event_pr = event.get("pull_request", {})
    number = event_pr.get("number")
    if not isinstance(number, int):
        raise GateError()
    current_pr = api.get(f"/repos/{api.repository}/pulls/{number}")

    if candidate is None:
        if state != "failure":
            raise GateError()
        status_sha = event_pr.get("head", {}).get("sha")
        if current_pr.get("state") == "open" and current_pr.get("head", {}).get("sha") == status_sha:
            event_base = event_pr.get("base", {})
            current_base = current_pr.get("base", {})
            event_merge_sha = event_pr.get("merge_commit_sha")
            if event_base.get("sha") == current_base.get("sha") and valid_sha(event_merge_sha):
                status_sha = event_merge_sha
        elif current_pr.get("state") == "open":
            raise GateError()
    else:
        latest, _ = api.current_candidate()
        if latest != candidate or current_pr.get("state") != "open":
            raise GateError()
        status_sha = candidate.status_sha

    if not valid_sha(status_sha):
        raise GateError()
    token = os.environ.get("OCTOSTATE_STATUS_TOKEN")
    if not token:
        raise GateError()

    status_api = GitHubAPI(token, api.repository)
    target_url = (
        f"{os.environ.get('GITHUB_SERVER_URL', 'https://github.com').rstrip('/')}/"
        f"{api.repository}/actions/runs/{run_id}?"
        f"{urlencode({'octostate_event': event_marker(event)})}"
    )
    status_api.post(
        f"/repos/{api.repository}/statuses/{status_sha}",
        {
            "state": state,
            "context": STATUS_CONTEXT,
            "description": status_description(state),
            "target_url": target_url,
        },
    )


def create_api():
    repository = os.environ.get("GITHUB_REPOSITORY", "")
    token = os.environ.get("GH_TOKEN", "")
    return GitHubAPI(token, repository)


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser()
    parser.add_argument("command", choices=("resolve", "validate", "preflight", "pending", "publish"))
    arguments = parser.parse_args(argv)

    try:
        api = create_api()
        if arguments.command == "resolve":
            candidate, _ = api.current_candidate()
            write_outputs(candidate_outputs(candidate))
            return 0

        if arguments.command in {"validate", "preflight"}:
            if arguments.command == "preflight":
                verify_preflight_installation_scope()
            candidate = load_expected_candidate(api)
            summary = run_cli(api, candidate, arguments.command)
            if summary is not None:
                write_step_summary(summary)
            write_outputs({"result": "passed"})
            return 0

        candidate = None
        event_path = os.environ.get("GITHUB_EVENT_PATH", "")
        if not event_path:
            raise GateError()
        event = json.loads(Path(event_path).read_text(encoding="utf-8"))
        if arguments.command == "pending":
            publish_pending(api, event)
            return 0

        resolution_succeeded = os.environ.get("RESOLUTION_RESULT") == "success"
        if resolution_succeeded:
            try:
                candidate = load_expected_candidate(api)
            except GateError:
                candidate = None

        state = final_status_state(
            resolution_result=os.environ.get("RESOLUTION_RESULT", ""),
            pending_result=os.environ.get("PENDING_RESULT", ""),
            candidate=candidate,
            validation_result=os.environ.get("VALIDATION_RESULT", ""),
            preflight_result=os.environ.get("PREFLIGHT_RESULT", ""),
        )
        publish_status(api, state, candidate, event)
        return 0
    except Exception:
        if arguments.command in {"validate", "preflight"}:
            try:
                write_outputs({"result": "failed"})
            except (GateError, OSError):
                pass
        return 1


if __name__ == "__main__":
    sys.exit(main())
