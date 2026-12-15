package gate

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestValidateWorkflowBuildsGoHelperFromTrustedRevision(t *testing.T) {
	root := repositoryRoot(t)
	source := readContractFile(t, root, ".github/workflows/validate.yml")
	trigger := strings.SplitN(source, "permissions:", 2)[0]
	requireContractContains(t, trigger, "pull_request_target:")
	requireContractContains(t, trigger, "branches:\n      - main")
	for _, action := range []string{"opened", "synchronize", "reopened", "edited"} {
		requireContractContains(t, trigger, "      - "+action)
	}
	requireContractContains(t, source, "permissions: {}")
	requireContractNotContains(t, source, "github.event.pull_request.head.sha }}")
	requireContractNotContains(t, source, "python3 trusted/scripts/")
	requireContractNotContains(t, source, "scripts/validate_pr_config.py")
	if got := strings.Count(source, "uses: actions/checkout@"); got != 5 {
		t.Fatalf("trusted checkout count = %d, want 5", got)
	}
	if got := strings.Count(source, "ref: ${{ github.workflow_sha }}"); got != 5 {
		t.Fatalf("trusted workflow SHA checkout count = %d, want 5", got)
	}
	if got := strings.Count(source, "persist-credentials: false"); got != 5 {
		t.Fatalf("checkout credential persistence count = %d, want 5", got)
	}
	for _, jobName := range []string{"resolve", "publish-pending", "validate", "preflight", "publish-result"} {
		job := contractJob(t, source, jobName)
		requireContractContains(t, job, "uses: actions/setup-go@d8cbb8045d7f43706b9177cceb36c1f91a6644d5 # v7.1.0")
		requireContractContains(t, job, "go-version: 1.27.5")
		requireContractContains(t, job, "working-directory: trusted")
		requireContractContains(t, job, `go build -o "$RUNNER_TEMP/control-gate" ./cmd/control-gate`)
	}
	for jobName, command := range map[string]string{
		"resolve":         "resolve",
		"publish-pending": "pending",
		"validate":        "validate",
		"preflight":       "preflight",
		"publish-result":  "publish",
	} {
		requireContractContains(t, contractJob(t, source, jobName), `"$RUNNER_TEMP/control-gate" `+command)
	}
}

func TestValidateWorkflowPreservesCredentialAndSummaryBoundaries(t *testing.T) {
	root := repositoryRoot(t)
	source := readContractFile(t, root, ".github/workflows/validate.yml")
	validate := contractJob(t, source, "validate")
	preflight := contractJob(t, source, "preflight")
	pending := contractJob(t, source, "publish-pending")
	result := contractJob(t, source, "publish-result")
	requireContractNotContains(t, validate, "OCTOSTATE_GITHUB_TOKEN:")
	requireContractNotContains(t, validate, "OCTOSTATE_PREFLIGHT_APP_PRIVATE_KEY:")
	requireContractContains(t, preflight, "environment:\n      name: octostate-preflight")
	requireContractContains(t, preflight, "OCTOSTATE_GITHUB_TOKEN:")
	requireContractContains(t, preflight, "OCTOSTATE_PREFLIGHT_APP_PRIVATE_KEY:")
	requireContractContains(t, preflight, "OCTOSTATE_PREFLIGHT_INSTALLATION_ID:")
	requireContractNotContains(t, pending+result, "OCTOSTATE_GITHUB_TOKEN:")
	requireContractNotContains(t, pending+result, "OCTOSTATE_PREFLIGHT_APP_PRIVATE_KEY:")
	requireContractContains(t, pending, "environment:\n      name: octostate-status")
	requireContractContains(t, result, "environment:\n      name: octostate-status")
	requireContractContains(t, pending+result, "permission-statuses: write")
	requireContractContains(t, preflight, "permission-members: read")
	requireContractContains(t, preflight, "permission-administration: read")
	requireContractContains(t, preflight, "permission-metadata: read")
	requireContractContains(t, result, "Static coverage for Octostate v1.3.0")
	requireContractContains(t, result, "direct team memberships")
	requireContractContains(t, result, "excludes inherited membership rows")
	requireContractContains(t, result, "does not retain unknown membership origins")
	requireContractContains(t, result, "cannot verify effective membership")
	requireContractNotContains(t, result, "team memberships with direct, inherited, or unknown origin")
	requireContractContains(t, result, "did not pass or was unavailable")
	requireContractContains(t, result, "omits live resource names, identifiers, action categories, counts, and CLI diagnostics")
	requireContractNotContains(t, result, "tee ")
	requireContractNotContains(t, source, "upload-artifact")
	requireContractContains(t, result, "Fail the required gate check unless every required phase passed")
	for _, name := range []string{"RESOLUTION_RESULT", "PENDING_RESULT", "VALIDATION_RESULT", "PREFLIGHT_RESULT", "exit 1"} {
		requireContractContains(t, result, name)
	}
	requireContractContains(t, result, "PENDING_RESULT: ${{ needs.publish-pending.result }}")
}

func TestValidateWorkflowBindsSuccessfulPhasesToCurrentAttempt(t *testing.T) {
	root := repositoryRoot(t)
	source := readContractFile(t, root, ".github/workflows/validate.yml")
	for _, contract := range []struct {
		section string
		text    string
	}{
		{"resolve", "run_attempt: ${{ steps.resolve.outputs.run_attempt }}"},
		{"publish-pending", "run_attempt: ${{ steps.pending.outputs.run_attempt }}"},
		{"publish-pending", "id: pending"},
		{"validate", "run_attempt: ${{ steps.validate.outputs.run_attempt }}"},
		{"preflight", "run_attempt: ${{ steps.preflight.outputs.run_attempt }}"},
		{"publish-result", "RESOLUTION_RESULT: ${{ needs.resolve.result }}"},
		{"publish-result", "PENDING_RESULT: ${{ needs.publish-pending.result }}"},
		{"publish-result", "VALIDATION_JOB_RESULT: ${{ needs.validate.result }}"},
		{"publish-result", "PREFLIGHT_JOB_RESULT: ${{ needs.preflight.result }}"},
		{"publish-result", "RESOLUTION_ATTEMPT: ${{ needs.resolve.outputs.run_attempt }}"},
		{"publish-result", "PENDING_ATTEMPT: ${{ needs.publish-pending.outputs.run_attempt }}"},
		{"publish-result", "VALIDATION_ATTEMPT: ${{ needs.validate.outputs.run_attempt }}"},
		{"publish-result", "PREFLIGHT_ATTEMPT: ${{ needs.preflight.outputs.run_attempt }}"},
		{"publish-result", "CURRENT_ATTEMPT: ${{ github.run_attempt }}"},
	} {
		requireContractContains(t, contractJob(t, source, contract.section), contract.text)
	}
	for _, text := range []string{
		`"$RESOLUTION_ATTEMPT" != "$CURRENT_ATTEMPT"`,
		`"$PENDING_ATTEMPT" != "$CURRENT_ATTEMPT"`,
		`"$VALIDATION_ATTEMPT" != "$CURRENT_ATTEMPT"`,
		`"$PREFLIGHT_ATTEMPT" != "$CURRENT_ATTEMPT"`,
		`"$VALIDATION_OUTPUT" != passed`,
		`"$PREFLIGHT_OUTPUT" != passed`,
		`"$VALIDATION_RESULT" != skipped`,
		`"$PREFLIGHT_RESULT" != skipped`,
	} {
		requireContractContains(t, contractJob(t, source, "publish-result"), text)
	}
}

func TestUnprivilegedWorkflowRunsGoSuiteAndFreshStatusWait(t *testing.T) {
	root := repositoryRoot(t)
	source := readContractFile(t, root, ".github/workflows/test-control-repository.yml")
	trigger := strings.SplitN(source, "jobs:", 2)[0]
	requireContractContains(t, source, "name: Control repository tests")
	requireContractContains(t, source, "unit-tests:")
	requireContractContains(t, source, "name: Control repository unit tests")
	if got := workflowJobCount(source); got != 1 {
		t.Fatalf("test workflow job count = %d, want one combined required job", got)
	}
	requireContractContains(t, trigger, "pull_request:")
	requireContractContains(t, trigger, "branches:\n      - main")
	for _, action := range []string{"opened", "synchronize", "reopened", "edited"} {
		requireContractContains(t, trigger, "      - "+action)
	}
	requireContractNotContains(t, trigger, "paths:")
	requireContractContains(t, source, "permissions:\n  contents: read")
	requireContractContains(t, source, "persist-credentials: false")
	requireContractNotContains(t, source, "environment:")
	requireContractNotContains(t, source, "secrets.")
	requireContractNotContains(t, source, "OCTOSTATE_")
	requireContractNotContains(t, source, "pull_request_target:")
	requireContractNotContains(t, source, "python3 -B -m unittest")
	requireContractContains(t, source, "go test ./...")
	requireContractContains(t, source, "go vet ./...")
	requireContractContains(t, source, "go build ./...")
	requireContractContains(t, source, `go build -o "$RUNNER_TEMP/control-gate" ./cmd/control-gate`)
	requireContractContains(t, source, `"$RUNNER_TEMP/control-gate" wait-for-gate-status`)
	requireContractNotContains(t, source, "continue-on-error:")
	requireContractNotContains(t, source, "|| true")
	for _, command := range []string{"go test ./...", "go vet ./...", "go build ./...", `go build -o "$RUNNER_TEMP/control-gate" ./cmd/control-gate`} {
		if sourceIndex(source, command) > sourceIndex(source, `"$RUNNER_TEMP/control-gate" wait-for-gate-status`) {
			t.Errorf("status wait runs before %s", command)
		}
	}
	requireContractContains(t, source, "ruby .github/scripts/test_bootstrap_organization.rb")
	requireContractContains(t, source, "if [[ -e \"$path\" ]]; then")
	requireContractContains(t, source, "bootstrap_present=true")
	requireContractContains(t, source, "if [[ \"$bootstrap_present\" == true && ! -f .github/scripts/test_bootstrap_organization.rb ]]; then")
	requireContractContains(t, source, `echo "present=$bootstrap_present" >> "$GITHUB_OUTPUT"`)
	if got := strings.Count(source, "if: steps.bootstrap.outputs.present == 'true'"); got != 2 {
		t.Fatalf("conditional Ruby step count = %d, want 2", got)
	}
	requireContractContains(t, source, "uses: actions/checkout@d23441a48e516b6c34aea4fa41551a30e30af803")
	requireContractContains(t, source, "uses: ruby/setup-ruby@d04e0ade5751d863a3a446549819cebffb0a6973")
	requireContractContains(t, source, "ruby-version: 3.4.13")
	requireContractContains(t, source, "uses: actions/setup-go@d8cbb8045d7f43706b9177cceb36c1f91a6644d5 # v7.1.0")
	requireContractContains(t, source, "go-version: 1.27.5")
	for _, helper := range []string{"scripts/validate_pr_config.py", "scripts/wait_for_gate_status.py"} {
		if _, err := os.Stat(filepath.Join(root, helper)); !os.IsNotExist(err) {
			t.Errorf("obsolete Python helper %s still exists", helper)
		}
	}
}

func contractJob(t *testing.T, source, name string) string {
	t.Helper()
	lines := strings.Split(source, "\n")
	start := -1
	for i, line := range lines {
		if line == "  "+name+":" {
			start = i + 1
			break
		}
	}
	if start < 0 {
		t.Fatalf("missing workflow job %q", name)
	}
	end := len(lines)
	for i := start; i < len(lines); i++ {
		if strings.HasPrefix(lines[i], "  ") && !strings.HasPrefix(lines[i], "    ") {
			end = i
			break
		}
	}
	return strings.Join(lines[start:end], "\n")
}

func workflowJobCount(source string) int {
	jobStart := strings.Index(source, "jobs:\n")
	if jobStart < 0 {
		return 0
	}
	count := 0
	for _, line := range strings.Split(source[jobStart+len("jobs:\n"):], "\n") {
		if strings.HasPrefix(line, "  ") && !strings.HasPrefix(line, "    ") && strings.HasSuffix(strings.TrimSpace(line), ":") {
			count++
		}
	}
	return count
}

func repositoryRoot(t *testing.T) string {
	t.Helper()
	directory, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	for {
		if _, err := os.Stat(filepath.Join(directory, "go.mod")); err == nil {
			return directory
		}
		parent := filepath.Dir(directory)
		if parent == directory {
			t.Fatal("could not find repository root")
		}
		directory = parent
	}
}

func readContractFile(t *testing.T, root, name string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(root, name))
	if err != nil {
		t.Fatalf("read %s: %v", name, err)
	}
	return string(data)
}

func requireContractContains(t *testing.T, source, text string) {
	t.Helper()
	if !strings.Contains(source, text) {
		t.Errorf("workflow contract is missing %q", text)
	}
}

func requireContractNotContains(t *testing.T, source, text string) {
	t.Helper()
	if strings.Contains(source, text) {
		t.Errorf("workflow contract unexpectedly contains %q", text)
	}
}

func sourceIndex(source, text string) int {
	index := strings.Index(source, text)
	if index < 0 {
		return len(source) + 1
	}
	return index
}
