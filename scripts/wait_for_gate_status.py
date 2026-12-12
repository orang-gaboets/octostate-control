#!/usr/bin/env python3
"""Require a completed trusted gate result for the current pull_request event."""

from __future__ import annotations

import hashlib
import json
import os
import re
import sys
import time
from pathlib import Path
from urllib.error import HTTPError, URLError
from urllib.parse import parse_qs, urlencode, urlparse
from urllib.request import Request, urlopen


STATUS_CONTEXT = "Octostate / configuration gate"
EXPECTED_REPOSITORY = "orang-gaboets/octostate-control"
PR_ACTIONS = {"opened", "synchronize", "reopened", "edited"}
SHA_PATTERN = re.compile(r"(?:[0-9a-f]{40}|[0-9a-f]{64})\Z")
MAX_RESPONSE_BYTES = 4 * 1024 * 1024
API_TIMEOUT_SECONDS = 10
WAIT_TIMEOUT_SECONDS = 360
POLL_INTERVAL_SECONDS = 30


def event_marker(event: dict) -> str:
    pull_request = event.get("pull_request")
    if not isinstance(pull_request, dict) or event.get("action") not in PR_ACTIONS:
        raise ValueError("Unsupported pull request event")

    number = pull_request.get("number")
    updated_at = pull_request.get("updated_at")
    base = pull_request.get("base")
    head = pull_request.get("head")
    if not isinstance(base, dict) or not isinstance(head, dict):
        raise ValueError("Pull request event metadata is malformed")
    base_sha = base.get("sha")
    head_sha = head.get("sha")
    if (
        isinstance(number, bool)
        or not isinstance(number, int)
        or not isinstance(updated_at, str)
        or not updated_at
        or not isinstance(base_sha, str)
        or not SHA_PATTERN.fullmatch(base_sha)
        or not isinstance(head_sha, str)
        or not SHA_PATTERN.fullmatch(head_sha)
    ):
        raise ValueError("Pull request event metadata is malformed")

    identity = {
        "action": event["action"],
        "number": number,
        "updated_at": updated_at,
        "base_sha": base_sha,
        "head_sha": head_sha,
    }
    serialized = json.dumps(identity, sort_keys=True, separators=(",", ":")).encode()
    return hashlib.sha256(serialized).hexdigest()


def fresh_status_state(statuses: list, marker: str) -> str | None:
    # GitHub returns commit statuses newest first; use the first match for this event.
    for status in statuses:
        if not isinstance(status, dict) or status.get("context") != STATUS_CONTEXT:
            continue
        target_url = status.get("target_url")
        if not isinstance(target_url, str):
            continue
        event_markers = parse_qs(urlparse(target_url).query).get("octostate_event")
        if event_markers != [marker]:
            continue
        state = status.get("state")
        return (
            state
            if isinstance(state, str) and state in {"pending", "success", "failure", "error"}
            else "failure"
        )
    return None


def fetch_statuses(api_url: str, repository: str, sha: str) -> list:
    url = f"{api_url.rstrip('/')}/repos/{repository}/commits/{sha}/statuses?{urlencode({'per_page': 100})}"
    request = Request(
        url,
        headers={
            "Accept": "application/vnd.github+json",
            "X-GitHub-Api-Version": "2022-11-28",
        },
    )
    with urlopen(request, timeout=API_TIMEOUT_SECONDS) as response:
        payload = response.read(MAX_RESPONSE_BYTES + 1)
    if len(payload) > MAX_RESPONSE_BYTES:
        raise ValueError("Status response exceeds the supported size")
    result = json.loads(payload)
    statuses = result.get("statuses") if isinstance(result, dict) else None
    if not isinstance(statuses, list):
        raise ValueError("Status response is malformed")
    return statuses


def wait_for_fresh_status(
    event: dict,
    fetch,
    *,
    timeout_seconds: int = WAIT_TIMEOUT_SECONDS,
    poll_interval_seconds: int = POLL_INTERVAL_SECONDS,
    monotonic=time.monotonic,
    sleep=time.sleep,
) -> str | None:
    marker = event_marker(event)
    deadline = monotonic() + timeout_seconds
    while True:
        try:
            statuses = fetch()
        except (HTTPError, URLError, TimeoutError, OSError, ValueError):
            statuses = []
        state = fresh_status_state(statuses, marker)
        if state in {"success", "failure", "error"}:
            return state

        remaining = deadline - monotonic()
        if remaining <= 0:
            return None
        sleep(min(poll_interval_seconds, remaining))


def main() -> int:
    try:
        if os.environ.get("GITHUB_EVENT_NAME") != "pull_request":
            raise ValueError("Unexpected workflow event")
        if os.environ.get("GITHUB_REPOSITORY") != EXPECTED_REPOSITORY:
            raise ValueError("Unexpected repository")
        sha = os.environ.get("GITHUB_SHA", "")
        if not SHA_PATTERN.fullmatch(sha):
            raise ValueError("Pull request merge revision is unavailable")
        event_path = os.environ.get("GITHUB_EVENT_PATH", "")
        if not event_path:
            raise ValueError("Pull request event is unavailable")
        event = json.loads(Path(event_path).read_text(encoding="utf-8"))
        if not isinstance(event, dict):
            raise ValueError("Pull request event is malformed")

        state = wait_for_fresh_status(
            event,
            lambda: fetch_statuses(
                os.environ.get("GITHUB_API_URL", "https://api.github.com"),
                EXPECTED_REPOSITORY,
                sha,
            ),
        )
    except (OSError, ValueError, json.JSONDecodeError):
        print("::error::Unable to verify the trusted gate status for this pull request event.")
        return 1

    if state == "success":
        print("The trusted gate passed for this pull request event.")
        return 0
    if state in {"failure", "error"}:
        print("::error::The trusted gate failed for this pull request event.")
        return 1

    print("::error::No completed fresh trusted gate status was published for this pull request event.")
    return 1


if __name__ == "__main__":
    sys.exit(main())
