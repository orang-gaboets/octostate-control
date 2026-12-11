import re
import unittest
from pathlib import Path


WORKFLOW = Path(__file__).parents[1] / ".github/workflows/validate.yml"
HELPER = Path(__file__).parents[1] / "scripts/validate_pr_config.py"


class WorkflowContractTests(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls.source = WORKFLOW.read_text(encoding="utf-8")

    def job(self, name):
        match = re.search(
            rf"(?ms)^  {re.escape(name)}:\n(.*?)(?=^  [a-z][a-z-]*:\n|\Z)",
            self.source,
        )
        self.assertIsNotNone(match, f"missing workflow job {name}")
        return match.group(1)

    def test_pull_request_target_is_limited_to_main_and_expected_events(self):
        trigger = self.source.split("permissions:", maxsplit=1)[0]

        self.assertIn("pull_request_target:", trigger)
        self.assertIn("branches:\n      - main", trigger)
        for action in ("opened", "synchronize", "reopened", "edited"):
            self.assertIn(f"      - {action}", trigger)

    def test_workflow_uses_only_trusted_revision_and_never_checks_out_pr_head(self):
        self.assertIn("permissions: {}", self.source)
        self.assertEqual(self.source.count("uses: actions/checkout@"), 5)
        self.assertEqual(self.source.count("ref: ${{ github.workflow_sha }}"), 5)
        self.assertEqual(self.source.count("persist-credentials: false"), 5)
        self.assertNotIn("github.event.pull_request.head.sha }}", self.source)
        self.assertNotIn("actions/checkout@", self.source.replace("uses: actions/checkout@", ""))

    def test_privileged_credentials_are_separated_by_job_and_environment(self):
        validate = self.job("validate")
        preflight = self.job("preflight")
        pending = self.job("publish-pending")
        result = self.job("publish-result")

        self.assertNotIn("OCTOSTATE_GITHUB_TOKEN", validate)
        self.assertNotIn("OCTOSTATE_PREFLIGHT_APP_PRIVATE_KEY", validate)
        self.assertIn("environment:\n      name: octostate-preflight", preflight)
        self.assertIn("OCTOSTATE_GITHUB_TOKEN:", preflight)
        self.assertIn("OCTOSTATE_PREFLIGHT_APP_PRIVATE_KEY:", preflight)
        self.assertIn("OCTOSTATE_PREFLIGHT_INSTALLATION_ID:", preflight)
        self.assertIn("verify_preflight_installation_scope()", HELPER.read_text(encoding="utf-8"))
        self.assertNotIn("OCTOSTATE_GITHUB_TOKEN", pending + result)
        self.assertNotIn("OCTOSTATE_PREFLIGHT_APP_PRIVATE_KEY", pending + result)
        self.assertIn("environment:\n      name: octostate-status", pending)
        self.assertIn("environment:\n      name: octostate-status", result)
        self.assertIn("permission-statuses: write", pending + result)
        self.assertIn("permission-members: read", preflight)
        self.assertIn("permission-administration: read", preflight)
        self.assertIn("permission-metadata: read", preflight)

    def test_public_summary_is_static_and_omits_live_diagnostics(self):
        summary = self.job("publish-result")

        self.assertIn("Static coverage for Octostate v1.3.0", summary)
        self.assertIn("direct team memberships", summary)
        self.assertIn("excludes inherited membership rows", summary)
        self.assertIn("does not retain unknown membership origins", summary)
        self.assertIn("cannot verify effective membership", summary)
        self.assertNotIn("team memberships with direct, inherited, or unknown origin", summary)
        self.assertIn("did not pass or was unavailable", summary)
        self.assertIn("omits live resource names, identifiers, action categories, counts, and CLI diagnostics", summary)
        self.assertNotIn("tee ", summary)
        self.assertNotIn("upload-artifact", self.source)

    def test_preflight_summary_is_sanitized_and_written_to_the_step_summary(self):
        helper = HELPER.read_text(encoding="utf-8")

        self.assertIn('"checked_actions"', helper)
        self.assertIn('"skipped_actions"', helper)
        self.assertIn("live organization resource and action details", helper)
        self.assertIn("write_step_summary(summary)", helper)

    def test_final_gate_job_fails_if_a_required_phase_or_status_publication_fails(self):
        result = self.job("publish-result")

        self.assertIn("Fail the required gate check unless every required phase passed", result)
        self.assertIn("RESOLUTION_RESULT", result)
        self.assertIn("PENDING_RESULT", result)
        self.assertIn("VALIDATION_RESULT", result)
        self.assertIn("PREFLIGHT_RESULT", result)
        self.assertIn("exit 1", result)

    def test_final_status_receives_pending_publication_result(self):
        result = self.job("publish-result")

        self.assertIn("PENDING_RESULT: ${{ needs.publish-pending.result }}", result)


if __name__ == "__main__":
    unittest.main()
