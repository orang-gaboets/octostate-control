import json
import unittest
from unittest.mock import patch

from scripts.wait_for_gate_status import (
    STATUS_CONTEXT,
    event_marker,
    fresh_status_state,
    fetch_statuses,
    wait_for_fresh_status,
)


def event():
    return {
        "action": "edited",
        "pull_request": {
            "number": 12,
            "updated_at": "2026-12-12T08:50:28Z",
            "base": {"sha": "a" * 64},
            "head": {"sha": "b" * 64},
        },
    }


def gate_status(state, marker):
    return {
        "context": STATUS_CONTEXT,
        "state": state,
        "target_url": f"https://github.com/orang-gaboets/octostate-control/actions/runs/123?octostate_event={marker}",
    }


class FreshStatusTests(unittest.TestCase):
    def test_old_success_for_same_commit_does_not_match_a_new_pr_event(self):
        old_event = event()
        old_event["pull_request"]["updated_at"] = "2026-12-12T08:40:00Z"

        self.assertIsNone(
            fresh_status_state(
                [gate_status("success", event_marker(old_event))],
                event_marker(event()),
            )
        )

    def test_current_pending_status_is_found_ahead_of_a_previous_success(self):
        marker = event_marker(event())
        statuses = [gate_status("pending", marker), gate_status("success", "old-event")]

        self.assertEqual(fresh_status_state(statuses, marker), "pending")

    def test_current_failure_status_is_returned(self):
        self.assertEqual(
            fresh_status_state(
                [gate_status("failure", event_marker(event()))],
                event_marker(event()),
            ),
            "failure",
        )

    def test_current_success_status_is_returned(self):
        marker = event_marker(event())

        self.assertEqual(fresh_status_state([gate_status("success", marker)], marker), "success")

    def test_other_status_context_does_not_satisfy_the_gate(self):
        status = gate_status("success", event_marker(event()))
        status["context"] = "other check"

        self.assertIsNone(fresh_status_state([status], event_marker(event())))

    def test_wait_requires_final_status_for_current_event(self):
        marker = event_marker(event())
        responses = [
            [gate_status("success", "old-event")],
            [gate_status("pending", marker), gate_status("success", "old-event")],
            [gate_status("success", marker), gate_status("pending", "old-event")],
        ]
        times = iter((0, 1, 2, 3))
        waits = []

        result = wait_for_fresh_status(
            event(),
            lambda: responses.pop(0),
            timeout_seconds=5,
            poll_interval_seconds=1,
            monotonic=lambda: next(times),
            sleep=waits.append,
        )

        self.assertEqual(result, "success")
        self.assertEqual(waits, [1, 1])

    def test_wait_does_not_pass_on_a_fresh_pending_status(self):
        marker = event_marker(event())
        times = iter((0, 1, 2))

        result = wait_for_fresh_status(
            event(),
            lambda: [gate_status("pending", marker)],
            timeout_seconds=1,
            poll_interval_seconds=1,
            monotonic=lambda: next(times),
            sleep=lambda _seconds: None,
        )

        self.assertIsNone(result)

    def test_wait_returns_a_fresh_failure_without_waiting_for_success(self):
        marker = event_marker(event())

        result = wait_for_fresh_status(
            event(),
            lambda: [gate_status("failure", marker)],
            timeout_seconds=5,
            poll_interval_seconds=1,
            monotonic=lambda: 0,
            sleep=lambda _seconds: self.fail("completed failure must return immediately"),
        )

        self.assertEqual(result, "failure")

    def test_wait_times_out_when_only_an_old_success_exists(self):
        old_event = event()
        old_event["pull_request"]["updated_at"] = "2026-12-12T08:40:00Z"
        times = iter((0, 1, 2, 3))

        result = wait_for_fresh_status(
            event(),
            lambda: [gate_status("success", event_marker(old_event))],
            timeout_seconds=2,
            poll_interval_seconds=1,
            monotonic=lambda: next(times),
            sleep=lambda _seconds: None,
        )

        self.assertIsNone(result)


class StatusRequestTests(unittest.TestCase):
    @patch("scripts.wait_for_gate_status.urlopen")
    def test_public_status_lookup_does_not_send_a_token(self, urlopen):
        response = json.dumps({"statuses": []}).encode()
        urlopen.return_value.__enter__.return_value.read.return_value = response

        self.assertEqual(
            fetch_statuses("https://api.github.com", "orang-gaboets/octostate-control", "c" * 64),
            [],
        )

        request = urlopen.call_args.args[0]
        self.assertEqual(
            request.full_url,
            "https://api.github.com/repos/orang-gaboets/octostate-control/commits/"
            + "c" * 64
            + "/statuses?per_page=100",
        )
        self.assertNotIn("Authorization", request.headers)


if __name__ == "__main__":
    unittest.main()
