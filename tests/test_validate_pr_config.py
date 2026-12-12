import base64
import json
import subprocess
import tempfile
import unittest
from pathlib import Path
from types import SimpleNamespace
from unittest.mock import patch

from scripts.validate_pr_config import (
    MAX_API_RESPONSE_BYTES,
    MAX_CONFIG_BYTES,
    Candidate,
    GateError,
    GitHubAPI,
    app_jwt,
    config_blob,
    decode_config_blob,
    final_status_state,
    main,
    publish_status,
    publish_pending,
    preflight_summary,
    resolve_candidate,
    run_cli,
    status_description,
    verify_preflight_installation_scope,
)
from scripts.wait_for_gate_status import event_marker


REPOSITORY = "orang-gaboets/octostate-control"
BASE = "a" * 64
HEAD = "b" * 64
MERGE = "c" * 64
BASE_TREE = "f" * 64
MERGE_TREE = "1" * 64
OLD_BLOB = "d" * 64
NEW_BLOB = "e" * 64


def tree(blob_sha=None, mode="100644", entry_type="blob", truncated=False):
    entries = []
    if blob_sha is not None:
        entries.append(
            {
                "path": "config/organization.yaml",
                "mode": mode,
                "type": entry_type,
                "sha": blob_sha,
            }
        )
    return {"truncated": truncated, "tree": entries}


def event():
    return {
        "action": "synchronize",
        "repository": {"full_name": REPOSITORY},
        "pull_request": {
            "number": 12,
            "updated_at": "2026-12-12T08:50:28Z",
            "base": {"ref": "main", "sha": BASE},
            "head": {"sha": HEAD},
        },
    }


def pull_request(merge_sha=MERGE):
    return {
        "number": 12,
        "state": "open",
        "base": {"ref": "main", "sha": BASE},
        "head": {"sha": HEAD},
        "merge_commit_sha": merge_sha,
    }


def merge_commit(parent_base=BASE, parent_head=HEAD):
    return {"sha": MERGE, "parents": [{"sha": parent_base}, {"sha": parent_head}]}


class ResolveCandidateTests(unittest.TestCase):
    def resolve(self, base_tree=None, merge_tree=None, **kwargs):
        return resolve_candidate(
            event=kwargs.pop("event", event()),
            current_pr=kwargs.pop("current_pr", pull_request()),
            merge_commit=kwargs.pop("commit", merge_commit()),
            base_tree=base_tree if base_tree is not None else tree(),
            merge_tree=merge_tree if merge_tree is not None else tree(),
            workflow_sha=kwargs.pop("workflow_sha", BASE),
            repository=kwargs.pop("repository", REPOSITORY),
        )

    def test_both_config_files_absent_is_a_successful_noop(self):
        result = self.resolve()

        self.assertFalse(result.config_changed)
        self.assertIsNone(result.config_blob_sha)
        self.assertEqual(result.status_sha, MERGE)

    def test_unchanged_config_blob_is_a_successful_noop(self):
        result = self.resolve(tree(OLD_BLOB), tree(OLD_BLOB))

        self.assertFalse(result.config_changed)
        self.assertEqual(result.config_blob_sha, OLD_BLOB)

    def test_added_config_blob_requires_validation(self):
        result = self.resolve(tree(), tree(NEW_BLOB))

        self.assertTrue(result.config_changed)
        self.assertEqual(result.config_blob_sha, NEW_BLOB)

    def test_modified_config_blob_requires_validation(self):
        result = self.resolve(tree(OLD_BLOB), tree(NEW_BLOB))

        self.assertTrue(result.config_changed)
        self.assertEqual(result.config_blob_sha, NEW_BLOB)

    def test_config_deletion_fails_closed(self):
        with self.assertRaises(ValueError):
            self.resolve(tree(OLD_BLOB), tree())

    def test_symlink_config_fails_closed(self):
        with self.assertRaises(ValueError):
            self.resolve(tree(), tree(NEW_BLOB, mode="120000"))

    def test_truncated_tree_fails_closed(self):
        with self.assertRaises(ValueError):
            self.resolve(tree(), tree(NEW_BLOB, truncated=True))

    def test_old_event_head_fails_closed(self):
        stale_event = event()
        stale_event["pull_request"]["head"]["sha"] = "f" * 64

        with self.assertRaises(ValueError):
            self.resolve(event=stale_event)

    def test_old_event_base_fails_closed_after_main_advances(self):
        stale_event = event()
        stale_event["pull_request"]["base"]["sha"] = "f" * 64
        latest_pr = pull_request()
        latest_pr["base"]["sha"] = "1" * 64

        with self.assertRaises(ValueError):
            self.resolve(
                event=stale_event,
                current_pr=latest_pr,
                workflow_sha=latest_pr["base"]["sha"],
                commit=merge_commit(parent_base=latest_pr["base"]["sha"]),
            )

    def test_workflow_from_old_base_fails_closed(self):
        with self.assertRaises(ValueError):
            self.resolve(workflow_sha="f" * 64)

    def test_merge_commit_must_contain_current_base_and_head(self):
        with self.assertRaises(ValueError):
            self.resolve(commit=merge_commit(parent_head="f" * 64))

    def test_non_main_target_fails_closed(self):
        wrong_target = event()
        wrong_target["pull_request"]["base"]["ref"] = "release"
        current = pull_request()
        current["base"]["ref"] = "release"

        with self.assertRaises(ValueError):
            self.resolve(event=wrong_target, current_pr=current)

    def test_wrong_repository_fails_closed(self):
        with self.assertRaises(ValueError):
            self.resolve(repository="another-org/control")


class GitHubAPICandidateResolutionTests(unittest.TestCase):
    def test_current_candidate_uses_tree_shas_from_commit_objects(self):
        with tempfile.TemporaryDirectory() as temporary_dir:
            event_path = Path(temporary_dir) / "event.json"
            event_path.write_text(json.dumps(event()), encoding="utf-8")
            api = GitHubAPI("token", REPOSITORY)
            responses = [
                pull_request(),
                {"sha": BASE, "tree": {"sha": BASE_TREE}},
                {
                    "sha": MERGE,
                    "tree": {"sha": MERGE_TREE},
                    "parents": [{"sha": BASE}, {"sha": HEAD}],
                },
                tree(OLD_BLOB),
                tree(NEW_BLOB),
            ]
            with patch.object(api, "get", side_effect=responses) as get:
                with patch.dict(
                    "os.environ",
                    {
                        "GITHUB_EVENT_PATH": str(event_path),
                        "GITHUB_EVENT_NAME": "pull_request_target",
                        "GITHUB_EVENT_ACTION": "synchronize",
                        "GITHUB_WORKFLOW_SHA": BASE,
                    },
                    clear=False,
                ):
                    candidate, _ = api.current_candidate()

        self.assertEqual(candidate, Candidate(BASE, HEAD, MERGE, NEW_BLOB, True))
        self.assertEqual(
            [call.args[0] for call in get.call_args_list],
            [
                f"/repos/{REPOSITORY}/pulls/12",
                f"/repos/{REPOSITORY}/git/commits/{BASE}",
                f"/repos/{REPOSITORY}/git/commits/{MERGE}",
                f"/repos/{REPOSITORY}/git/trees/{BASE_TREE}",
                f"/repos/{REPOSITORY}/git/trees/{MERGE_TREE}",
            ],
        )

    def test_current_candidate_fails_closed_when_commit_has_no_tree_sha(self):
        with tempfile.TemporaryDirectory() as temporary_dir:
            event_path = Path(temporary_dir) / "event.json"
            event_path.write_text(json.dumps(event()), encoding="utf-8")
            api = GitHubAPI("token", REPOSITORY)
            with patch.object(
                api,
                "get",
                side_effect=[
                    pull_request(),
                    {"sha": BASE, "tree": {}},
                    {
                        "sha": MERGE,
                        "tree": {"sha": MERGE_TREE},
                        "parents": [{"sha": BASE}, {"sha": HEAD}],
                    },
                ],
            ) as get:
                with patch.dict(
                    "os.environ",
                    {
                        "GITHUB_EVENT_PATH": str(event_path),
                        "GITHUB_EVENT_NAME": "pull_request_target",
                        "GITHUB_EVENT_ACTION": "synchronize",
                        "GITHUB_WORKFLOW_SHA": BASE,
                    },
                    clear=False,
                ):
                    with self.assertRaises(GateError):
                        api.current_candidate()

        self.assertEqual(get.call_count, 3)


class ConfigBlobTests(unittest.TestCase):
    def test_only_the_exact_regular_config_blob_is_accepted(self):
        self.assertEqual(config_blob(tree(NEW_BLOB)), NEW_BLOB)

        self.assertIsNone(
            config_blob(
                {
                    "truncated": False,
                    "tree": [
                        {
                            "path": "config/organization.yaml.bak",
                            "mode": "100644",
                            "type": "blob",
                            "sha": NEW_BLOB,
                        }
                    ],
                }
            )
        )

        with self.assertRaises(ValueError):
            config_blob(tree(NEW_BLOB, entry_type="tree"))

    def test_blob_content_is_decoded_and_limited(self):
        payload = b"organization: orang-gaboets\n"
        encoded = base64.b64encode(payload).decode("ascii")

        self.assertEqual(decode_config_blob({"encoding": "base64", "content": encoded}), payload)

        with patch("scripts.validate_pr_config.MAX_CONFIG_BYTES", 8):
            oversized = base64.b64encode(b"x" * 9).decode("ascii")
            with self.assertRaises(ValueError):
                decode_config_blob({"encoding": "base64", "content": oversized})

    def test_config_size_matches_octostate_limit(self):
        self.assertEqual(MAX_CONFIG_BYTES, 16 * 1024 * 1024)
        self.assertGreater(MAX_API_RESPONSE_BYTES, ((MAX_CONFIG_BYTES + 2) // 3) * 4)

        entry_tree = tree(NEW_BLOB)
        entry_tree["tree"][0]["size"] = 8
        with patch("scripts.validate_pr_config.MAX_CONFIG_BYTES", 8):
            self.assertEqual(config_blob(entry_tree), NEW_BLOB)
            entry_tree["tree"][0]["size"] = 9
            with self.assertRaises(ValueError):
                config_blob(entry_tree)

    def test_unsupported_blob_encoding_fails_closed(self):
        with self.assertRaises(ValueError):
            decode_config_blob({"encoding": "utf-8", "content": "organization: org"})


class PreflightSummaryTests(unittest.TestCase):
    def test_summary_omits_all_live_action_categories_and_details(self):
        output = json.dumps(
            {
                "status": "check",
                "message": "checked 2 GitOps reconciliation action(s)",
                "data": {
                    "desired_config_identity": "config-identity",
                    "organization": "private-org-canary",
                    "plan_summary": {"actions": 2},
                    "checked_actions": [
                        {
                            "resource_type": "repository",
                            "operation": "create",
                            "resource_id": "private-repository-canary",
                            "message": "private-message-canary",
                            "changes": [{"field": "description", "to": "private-value-canary"}],
                        }
                    ],
                    "skipped_actions": [
                        {
                            "resource_type": "team_repo_permission",
                            "operation": "remove",
                            "resource_id": "private-team-canary",
                        }
                    ],
                },
            }
        ).encode("utf-8")

        summary = preflight_summary(output)

        self.assertEqual(
            summary,
            "## Read-only preflight summary\n\n"
            "The preflight passed. This workflow summary omits live organization resource and action details.",
        )
        for canary in (
            "private-org-canary",
            "private-repository-canary",
            "private-message-canary",
            "private-value-canary",
            "private-team-canary",
            "repository create",
            "team repository permission remove",
            "actions: 2",
        ):
            self.assertNotIn(canary, summary)

    def test_non_check_result_fails_closed(self):
        output = json.dumps(
            {
                "status": "success",
                "data": {"checked_actions": [], "skipped_actions": []},
            }
        ).encode("utf-8")

        with self.assertRaises(GateError):
            preflight_summary(output)

    def test_action_category_fields_are_not_published(self):
        output = json.dumps(
            {
                "status": "check",
                "message": "checked 1 GitOps reconciliation action(s)",
                "data": {
                    "checked_actions": [{"resource_type": "untrusted-canary", "operation": "create"}],
                    "skipped_actions": [],
                },
            }
        ).encode("utf-8")

        summary = preflight_summary(output)
        self.assertNotIn("untrusted-canary", summary)
        self.assertNotIn("create", summary)


class GitHubAPIResponseTests(unittest.TestCase):
    @patch("scripts.validate_pr_config.urlopen")
    def test_response_body_has_a_fixed_upper_bound(self, urlopen):
        with patch("scripts.validate_pr_config.MAX_API_RESPONSE_BYTES", 4):
            urlopen.return_value.__enter__.return_value.read.return_value = b"12345"

            with self.assertRaises(GateError):
                GitHubAPI("token", REPOSITORY).get("/repos/orang-gaboets/octostate-control")

        urlopen.return_value.__enter__.return_value.read.assert_called_once_with(5)


class PreflightInstallationTests(unittest.TestCase):
    class Response:
        def __init__(
            self,
            selection="all",
            account="orang-gaboets",
            suspended_at=None,
            target_type="Organization",
        ):
            self.payload = json.dumps(
                {
                    "account": {"login": account},
                    "target_type": target_type,
                    "repository_selection": selection,
                    "suspended_at": suspended_at,
                }
            ).encode("utf-8")

        def __enter__(self):
            return self

        def __exit__(self, *_):
            return False

        def read(self, _limit):
            return self.payload

    @patch.dict(
        "os.environ",
        {
            "OCTOSTATE_PREFLIGHT_APP_CLIENT_ID": "app-client-id",
            "OCTOSTATE_PREFLIGHT_APP_PRIVATE_KEY": "-----BEGIN PRIVATE KEY-----\\nkey\\n-----END PRIVATE KEY-----",
            "OCTOSTATE_PREFLIGHT_INSTALLATION_ID": "12345",
            "GITHUB_API_URL": "https://api.github.com",
        },
        clear=False,
    )
    @patch("scripts.validate_pr_config.urlopen")
    @patch("scripts.validate_pr_config.subprocess.run")
    def test_all_repository_installation_is_accepted(self, run, urlopen):
        run.return_value = SimpleNamespace(returncode=0, stdout=b"signature", stderr=b"")
        urlopen.return_value = self.Response()

        verify_preflight_installation_scope()

        request = urlopen.call_args.args[0]
        self.assertEqual(request.full_url, "https://api.github.com/app/installations/12345")
        self.assertTrue(request.get_header("Authorization").startswith("Bearer "))
        self.assertEqual(run.call_args.args[0][:4], ["openssl", "dgst", "-sha256", "-sign"])

    @patch.dict(
        "os.environ",
        {
            "OCTOSTATE_PREFLIGHT_APP_CLIENT_ID": "app-client-id",
            "OCTOSTATE_PREFLIGHT_APP_PRIVATE_KEY": "-----BEGIN PRIVATE KEY-----\\nkey\\n-----END PRIVATE KEY-----",
            "OCTOSTATE_PREFLIGHT_INSTALLATION_ID": "12345",
        },
        clear=False,
    )
    @patch("scripts.validate_pr_config.urlopen")
    @patch("scripts.validate_pr_config.subprocess.run")
    def test_selected_repository_installation_fails_closed(self, run, urlopen):
        run.return_value = SimpleNamespace(returncode=0, stdout=b"signature", stderr=b"")
        urlopen.return_value = self.Response(selection="selected")

        with self.assertRaises(GateError):
            verify_preflight_installation_scope()

    @patch.dict(
        "os.environ",
        {
            "OCTOSTATE_PREFLIGHT_APP_CLIENT_ID": "app-client-id",
            "OCTOSTATE_PREFLIGHT_APP_PRIVATE_KEY": "-----BEGIN PRIVATE KEY-----\\nkey\\n-----END PRIVATE KEY-----",
            "OCTOSTATE_PREFLIGHT_INSTALLATION_ID": "12345",
        },
        clear=False,
    )
    @patch("scripts.validate_pr_config.urlopen")
    @patch("scripts.validate_pr_config.subprocess.run")
    def test_wrong_account_user_and_suspended_installations_fail_closed(self, run, urlopen):
        run.return_value = SimpleNamespace(returncode=0, stdout=b"signature", stderr=b"")
        for response in (
            self.Response(account="another-org"),
            self.Response(target_type="User"),
            self.Response(suspended_at="2026-01-01T00:00:00Z"),
        ):
            with self.subTest(response=response.payload):
                urlopen.return_value = response
                with self.assertRaises(GateError):
                    verify_preflight_installation_scope()


class AppJWTTests(unittest.TestCase):
    def test_app_jwt_has_valid_rs256_signature_and_short_lived_claims(self):
        with tempfile.TemporaryDirectory(prefix="octostate-jwt-test-") as directory:
            private_key_path = Path(directory) / "private.pem"
            public_key_path = Path(directory) / "public.pem"
            signature_path = Path(directory) / "signature.bin"
            generated = subprocess.run(
                [
                    "openssl",
                    "genpkey",
                    "-algorithm",
                    "RSA",
                    "-pkeyopt",
                    "rsa_keygen_bits:2048",
                    "-out",
                    str(private_key_path),
                ],
                stdout=subprocess.PIPE,
                stderr=subprocess.PIPE,
                timeout=15,
                check=False,
            )
            self.assertEqual(generated.returncode, 0)

            exported = subprocess.run(
                ["openssl", "pkey", "-in", str(private_key_path), "-pubout", "-out", str(public_key_path)],
                stdout=subprocess.PIPE,
                stderr=subprocess.PIPE,
                timeout=15,
                check=False,
            )
            self.assertEqual(exported.returncode, 0)

            now = 1_700_000_000
            with patch("scripts.validate_pr_config.time.time", return_value=now):
                token = app_jwt("app-client-id", private_key_path.read_text(encoding="utf-8"))

            header_part, claims_part, signature_part = token.split(".")

            def decode_part(part):
                padded = part + "=" * (-len(part) % 4)
                return json.loads(base64.urlsafe_b64decode(padded))

            self.assertEqual(decode_part(header_part), {"alg": "RS256", "typ": "JWT"})
            claims = decode_part(claims_part)
            self.assertEqual(claims, {"iat": now - 60, "exp": now + 300, "iss": "app-client-id"})

            signature_path.write_bytes(base64.urlsafe_b64decode(signature_part + "=" * (-len(signature_part) % 4)))
            verified = subprocess.run(
                [
                    "openssl",
                    "dgst",
                    "-sha256",
                    "-verify",
                    str(public_key_path),
                    "-signature",
                    str(signature_path),
                ],
                input=f"{header_part}.{claims_part}".encode("ascii"),
                stdout=subprocess.PIPE,
                stderr=subprocess.PIPE,
                timeout=15,
                check=False,
            )
            self.assertEqual(verified.returncode, 0)


class FakeAPI:
    repository = REPOSITORY

    def __init__(self, candidate, *, run_status="in_progress", run_attempt=1, run_conclusion=None):
        self.candidate = candidate
        self.run_status = run_status
        self.run_attempt = run_attempt
        self.run_conclusion = run_conclusion
        self.calls = []

    def current_candidate(self):
        return self.candidate, event()

    def config_bytes(self, blob_sha):
        self.calls.append(("blob", blob_sha))
        return b"organization: orang-gaboets\n"

    def get(self, path):
        if "/actions/runs/" in path:
            return {
                "status": self.run_status,
                "conclusion": self.run_conclusion,
                "run_attempt": self.run_attempt,
            }
        return {"state": "open", "base": {"sha": BASE}, "head": {"sha": HEAD}}


class CandidateBindingTests(unittest.TestCase):
    def setUp(self):
        self.candidate = Candidate(BASE, HEAD, MERGE, NEW_BLOB, True)

    def expected_environment(self, candidate):
        return {
            "EXPECTED_BASE_SHA": candidate.base_sha,
            "EXPECTED_HEAD_SHA": candidate.head_sha,
            "EXPECTED_STATUS_SHA": candidate.status_sha,
            "EXPECTED_CONFIG_CHANGED": str(candidate.config_changed).lower(),
            "EXPECTED_CONFIG_BLOB_SHA": candidate.config_blob_sha or "none",
        }

    @patch("scripts.validate_pr_config.publish_status")
    def test_pending_requires_the_candidate_resolved_by_the_first_job(self, status):
        api = FakeAPI(self.candidate)
        stale = Candidate(BASE, HEAD, "f" * 64, NEW_BLOB, True)
        with patch.dict("os.environ", self.expected_environment(stale), clear=False):
            with self.assertRaises(GateError):
                publish_pending(api, event())

        status.assert_not_called()

    @patch("scripts.validate_pr_config.publish_status")
    def test_pending_publishes_only_after_expected_candidate_matches(self, status):
        api = FakeAPI(self.candidate)
        with patch.dict("os.environ", self.expected_environment(self.candidate), clear=False):
            publish_pending(api, event())

        status.assert_called_once_with(api, "pending", self.candidate, event())


class FinalStatusStateTests(unittest.TestCase):
    def test_noop_success_requires_pending_status_publication(self):
        candidate = Candidate(BASE, HEAD, MERGE, None, False)

        self.assertEqual(
            final_status_state(
                resolution_result="success",
                pending_result="failure",
                candidate=candidate,
                validation_result="",
                preflight_result="",
            ),
            "failure",
        )
        self.assertEqual(
            final_status_state(
                resolution_result="success",
                pending_result="success",
                candidate=candidate,
                validation_result="",
                preflight_result="",
            ),
            "success",
        )

    def test_changed_config_requires_validation_and_preflight(self):
        candidate = Candidate(BASE, HEAD, MERGE, NEW_BLOB, True)
        arguments = {
            "resolution_result": "success",
            "pending_result": "success",
            "candidate": candidate,
            "validation_result": "passed",
            "preflight_result": "passed",
        }

        self.assertEqual(final_status_state(**arguments), "success")
        self.assertEqual(final_status_state(**{**arguments, "preflight_result": "failed"}), "failure")
        self.assertEqual(final_status_state(**{**arguments, "validation_result": "skipped"}), "failure")

    def test_publish_command_marks_noop_failed_when_pending_publication_failed(self):
        candidate = Candidate(BASE, HEAD, MERGE, None, False)
        api = FakeAPI(candidate)
        with tempfile.TemporaryDirectory(prefix="octostate-publish-test-") as directory:
            event_path = Path(directory) / "event.json"
            event_path.write_text(json.dumps(event()), encoding="utf-8")
            environment = {
                "GITHUB_EVENT_PATH": str(event_path),
                "GITHUB_REPOSITORY": REPOSITORY,
                "GH_TOKEN": "read-token",
                "RESOLUTION_RESULT": "success",
                "PENDING_RESULT": "failure",
                "EXPECTED_BASE_SHA": candidate.base_sha,
                "EXPECTED_HEAD_SHA": candidate.head_sha,
                "EXPECTED_STATUS_SHA": candidate.status_sha,
                "EXPECTED_CONFIG_CHANGED": "false",
                "EXPECTED_CONFIG_BLOB_SHA": "none",
            }
            with patch.dict("os.environ", environment, clear=False):
                with patch("scripts.validate_pr_config.create_api", return_value=api):
                    with patch("scripts.validate_pr_config.publish_status") as status:
                        self.assertEqual(main(["publish"]), 0)

        status.assert_called_once_with(api, "failure", candidate, event())


class CliInvocationTests(unittest.TestCase):
    def setUp(self):
        self.candidate = Candidate(BASE, HEAD, MERGE, NEW_BLOB, True)
        self.api = FakeAPI(self.candidate)

    @patch("scripts.validate_pr_config.subprocess.run")
    @patch("scripts.validate_pr_config.shutil.which", return_value="/tmp/octostate")
    def test_offline_validation_does_not_receive_credentials(self, _which, run):
        run.return_value = SimpleNamespace(returncode=0, stdout=b"", stderr=b"")
        with patch.dict(
            "os.environ",
            {"OCTOSTATE_GITHUB_TOKEN": "read-token", "GITHUB_TOKEN": "repo-token", "GH_TOKEN": "gh-token"},
            clear=False,
        ):
            run_cli(self.api, self.candidate, "validate")

        arguments = run.call_args.args[0]
        environment = run.call_args.kwargs["env"]
        self.assertEqual(arguments[1:3], ["config", "validate"])
        self.assertNotIn("OCTOSTATE_GITHUB_TOKEN", environment)
        self.assertNotIn("GITHUB_TOKEN", environment)
        self.assertNotIn("GH_TOKEN", environment)

    @patch("scripts.validate_pr_config.subprocess.run")
    @patch("scripts.validate_pr_config.shutil.which", return_value="/tmp/octostate")
    def test_preflight_uses_read_only_check_flags_and_environment_token(self, _which, run):
        run.return_value = SimpleNamespace(
            returncode=0,
            stdout=json.dumps(
                {
                    "status": "check",
                    "message": "checked 0 GitOps reconciliation action(s)",
                    "data": {
                        "organization": "orang-gaboets",
                        "plan_summary": {"actions": 0},
                        "checked_actions": [],
                        "skipped_actions": [],
                    },
                }
            ).encode("utf-8"),
            stderr=b"",
        )
        with patch.dict(
            "os.environ",
            {
                "OCTOSTATE_GITHUB_TOKEN": "read-token",
                "OCTOSTATE_PREFLIGHT_APP_PRIVATE_KEY": "private-key-canary",
                "OCTOSTATE_PREFLIGHT_APP_CLIENT_ID": "client-id-canary",
                "OCTOSTATE_PREFLIGHT_INSTALLATION_ID": "12345",
            },
            clear=False,
        ):
            summary = run_cli(self.api, self.candidate, "preflight")

        arguments = run.call_args.args[0]
        environment = run.call_args.kwargs["env"]
        self.assertIn("--check", arguments)
        self.assertIn("--require-executable", arguments)
        self.assertEqual(arguments[arguments.index("--expected-org") + 1], "orang-gaboets")
        self.assertNotIn("read-token", arguments)
        self.assertEqual(environment["OCTOSTATE_GITHUB_TOKEN"], "read-token")
        self.assertNotIn("OCTOSTATE_PREFLIGHT_APP_PRIVATE_KEY", environment)
        self.assertNotIn("OCTOSTATE_PREFLIGHT_APP_CLIENT_ID", environment)
        self.assertNotIn("OCTOSTATE_PREFLIGHT_INSTALLATION_ID", environment)
        self.assertIn("The preflight passed.", summary)
        self.assertNotIn("action types", summary)

    @patch("scripts.validate_pr_config.subprocess.run")
    @patch("scripts.validate_pr_config.shutil.which", return_value="/tmp/octostate")
    def test_cli_failure_details_are_discarded(self, _which, run):
        canary = b"private-repository-name-canary"
        run.return_value = SimpleNamespace(returncode=1, stdout=canary, stderr=canary)

        with patch.dict("os.environ", {"OCTOSTATE_GITHUB_TOKEN": "read-token"}, clear=False):
            with self.assertRaises(GateError) as raised:
                run_cli(self.api, self.candidate, "preflight")

        self.assertNotIn(canary.decode(), str(raised.exception))
        self.assertEqual(run.call_args.kwargs["stdout"], -1)
        self.assertEqual(run.call_args.kwargs["stderr"], -1)


class StatusTests(unittest.TestCase):
    def setUp(self):
        self.candidate = Candidate(BASE, HEAD, MERGE, NEW_BLOB, True)
        self.api = FakeAPI(self.candidate)

    @patch.dict(
        "os.environ",
        {
            "GITHUB_RUN_ID": "123",
            "GITHUB_RUN_ATTEMPT": "1",
            "GITHUB_SERVER_URL": "https://github.com",
            "OCTOSTATE_STATUS_TOKEN": "status-token",
        },
        clear=False,
    )
    @patch("scripts.validate_pr_config.GitHubAPI")
    def test_success_status_is_bound_to_verified_test_merge(self, api_class):
        status_api = api_class.return_value

        publish_status(self.api, "success", self.candidate, event())

        path, body = status_api.post.call_args.args
        self.assertEqual(path, f"/repos/{REPOSITORY}/statuses/{MERGE}")
        self.assertEqual(body["context"], "Octostate / configuration gate")
        self.assertEqual(body["state"], "success")
        self.assertEqual(body["description"], status_description("success"))
        self.assertIn(f"octostate_event={event_marker(event())}", body["target_url"])

    @patch.dict(
        "os.environ",
        {"GITHUB_RUN_ID": "123", "GITHUB_RUN_ATTEMPT": "1", "OCTOSTATE_STATUS_TOKEN": "status-token"},
        clear=False,
    )
    @patch("scripts.validate_pr_config.GitHubAPI")
    def test_cancelled_run_cannot_publish_a_status(self, api_class):
        api = FakeAPI(self.candidate, run_status="completed", run_conclusion="cancelled")

        with self.assertRaises(GateError):
            publish_status(api, "failure", self.candidate, event())

        api_class.assert_not_called()

    @patch.dict(
        "os.environ",
        {"GITHUB_RUN_ID": "123", "GITHUB_RUN_ATTEMPT": "1", "OCTOSTATE_STATUS_TOKEN": "status-token"},
        clear=False,
    )
    @patch("scripts.validate_pr_config.GitHubAPI")
    def test_status_for_a_superseded_candidate_is_rejected(self, api_class):
        latest = Candidate(BASE, "f" * 64, "1" * 64, NEW_BLOB, True)
        api = FakeAPI(latest)

        with self.assertRaises(GateError):
            publish_status(api, "success", self.candidate, event())

        api_class.assert_not_called()

    @patch.dict(
        "os.environ",
        {"GITHUB_RUN_ID": "123", "GITHUB_RUN_ATTEMPT": "1", "OCTOSTATE_STATUS_TOKEN": "status-token"},
        clear=False,
    )
    @patch("scripts.validate_pr_config.GitHubAPI")
    def test_unresolved_revision_fails_on_event_head_fallback(self, api_class):
        status_api = api_class.return_value

        publish_status(self.api, "failure", None, event())

        path, body = status_api.post.call_args.args
        self.assertEqual(path, f"/repos/{REPOSITORY}/statuses/{HEAD}")
        self.assertEqual(body["state"], "failure")

    @patch.dict(
        "os.environ",
        {"GITHUB_RUN_ID": "123", "GITHUB_RUN_ATTEMPT": "1", "OCTOSTATE_STATUS_TOKEN": "status-token"},
        clear=False,
    )
    @patch("scripts.validate_pr_config.GitHubAPI")
    def test_unresolved_revision_uses_event_merge_when_base_is_still_current(self, api_class):
        status_api = api_class.return_value
        current_event = event()
        current_event["pull_request"]["merge_commit_sha"] = MERGE

        publish_status(self.api, "failure", None, current_event)

        path, body = status_api.post.call_args.args
        self.assertEqual(path, f"/repos/{REPOSITORY}/statuses/{MERGE}")
        self.assertEqual(body["state"], "failure")

    def test_public_status_text_contains_no_live_resource_details(self):
        descriptions = [status_description(state) for state in ("pending", "success", "failure")]

        self.assertTrue(all("repository-name-canary" not in value for value in descriptions))
        self.assertTrue(all("private" not in value.lower() for value in descriptions))


if __name__ == "__main__":
    unittest.main()
