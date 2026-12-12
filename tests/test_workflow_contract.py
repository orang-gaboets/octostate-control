import re
import unittest
from pathlib import Path


WORKFLOW = Path(__file__).parents[1] / ".github/workflows/validate.yml"
TEST_WORKFLOW = Path(__file__).parents[1] / ".github/workflows/test-control-repository.yml"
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


class UnprivilegedUnitWorkflowContractTests(unittest.TestCase):
    def setUp(self):
        self.assertTrue(TEST_WORKFLOW.is_file(), "missing unprivileged pull_request test workflow")
        self.source = TEST_WORKFLOW.read_text(encoding="utf-8")

    def test_workflow_and_job_have_stable_required_check_names(self):
        self.assertIn("name: Control repository tests", self.source)
        self.assertIn("unit-tests:", self.source)
        self.assertIn("name: Control repository unit tests", self.source)

    def test_pull_request_runs_for_main_pr_lifecycle_without_path_filters(self):
        trigger = self.source.split("jobs:", maxsplit=1)[0]

        self.assertIn("pull_request:", trigger)
        self.assertIn("branches:\n      - main", trigger)
        for action in ("opened", "synchronize", "reopened", "edited"):
            self.assertIn(f"      - {action}", trigger)
        self.assertNotIn("paths:", trigger)

    def test_test_workflow_has_only_read_permissions_and_no_credentials(self):
        self.assertIn("permissions:\n  contents: read", self.source)
        self.assertIn("persist-credentials: false", self.source)
        self.assertNotIn("environment:", self.source)
        self.assertNotIn("secrets.", self.source)
        self.assertNotIn("OCTOSTATE_", self.source)
        self.assertNotIn("pull_request_target:", self.source)

    def test_python_suite_runs_and_failures_are_not_suppressed(self):
        self.assertIn("python3 -B -m unittest discover -s tests", self.source)
        self.assertNotIn("continue-on-error:", self.source)
        self.assertNotIn("|| true", self.source)

    def test_go_suite_and_gate_wait_are_part_of_the_required_job(self):
        go_tests = self.source.index("go test ./...")
        python_tests = self.source.index("python3 -B -m unittest discover -s tests")
        ruby_tests = self.source.index("ruby .github/scripts/test_bootstrap_organization.rb")
        freshness_check = self.source.index('"$RUNNER_TEMP/control-gate" wait-for-gate-status')

        self.assertLess(go_tests, freshness_check)
        self.assertGreater(freshness_check, python_tests)
        self.assertGreater(freshness_check, ruby_tests)

    def test_bootstrap_suite_is_required_when_bootstrap_code_is_present(self):
        for path in (
            ".github/workflows/bootstrap-organization.yml",
            ".github/scripts/bootstrap_organization.rb",
            ".github/scripts/test_bootstrap_organization.rb",
        ):
            self.assertIn(path, self.source)
        self.assertIn(".github/scripts/test_bootstrap_organization.rb", self.source)
        self.assertIn('if [[ -e "$path" ]]; then', self.source)
        self.assertIn("bootstrap_present=true", self.source)
        self.assertIn(
            'if [[ "$bootstrap_present" == true && ! -f .github/scripts/test_bootstrap_organization.rb ]]; then',
            self.source,
        )
        self.assertIn("exit 1", self.source)
        self.assertIn('echo "present=$bootstrap_present" >> "$GITHUB_OUTPUT"', self.source)
        self.assertEqual(
            self.source.count("if: steps.bootstrap.outputs.present == 'true'"),
            2,
        )
        self.assertIn("ruby .github/scripts/test_bootstrap_organization.rb", self.source)

    def test_actions_are_pinned_and_ruby_matches_bootstrap_suite(self):
        self.assertIn(
            "uses: actions/checkout@d23441a48e516b6c34aea4fa41551a30e30af803",
            self.source,
        )
        self.assertIn(
            "uses: ruby/setup-ruby@d04e0ade5751d863a3a446549819cebffb0a6973",
            self.source,
        )
        self.assertIn("ruby-version: 3.4.13", self.source)
        self.assertIn(
            "uses: actions/setup-go@d8cbb8045d7f43706b9177cceb36c1f91a6644d5",
            self.source,
        )
        self.assertIn("go-version: 1.27.5", self.source)


if __name__ == "__main__":
    unittest.main()
