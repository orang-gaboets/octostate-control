package gate

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

const cliTimeout = 180 * time.Second

type candidateSource interface {
	CurrentCandidate(context.Context, PullRequestEvent, string) (Candidate, error)
	ConfigBytes(context.Context, string) ([]byte, error)
}

type commandRunner interface {
	LookPath(string) (string, error)
	Run(context.Context, string, []string, []string) ([]byte, []byte, error)
}

type execCommandRunner struct{}

func (execCommandRunner) LookPath(file string) (string, error) {
	return exec.LookPath(file)
}

func (execCommandRunner) Run(ctx context.Context, executable string, args []string, environment []string) ([]byte, []byte, error) {
	command := exec.CommandContext(ctx, executable, args...)
	command.Env = environment
	var stdout, stderr bytes.Buffer
	command.Stdout = &stdout
	command.Stderr = &stderr
	if err := command.Run(); err != nil {
		return stdout.Bytes(), stderr.Bytes(), err
	}
	return stdout.Bytes(), stderr.Bytes(), nil
}

type runDependencies struct {
	client *http.Client
	runner commandRunner
	now    func() time.Time
}

func Run(args []string, getenv func(string) string) error {
	return runWithDependencies(args, getenv, runDependencies{
		client: &http.Client{Timeout: apiTimeout},
		runner: execCommandRunner{},
		now:    time.Now,
	})
}

func runWithDependencies(args []string, getenv func(string) string, dependencies runDependencies) error {
	if len(args) != 1 || getenv == nil || dependencies.client == nil || dependencies.runner == nil || dependencies.now == nil {
		return errors.New("invalid gate command")
	}
	command := args[0]
	if command == "wait-for-gate-status" {
		return WaitForGateStatus(context.Background())
	}
	if command != "resolve" && command != "pending" && command != "validate" && command != "preflight" && command != "publish" {
		return errors.New("invalid gate command")
	}
	api, err := NewGitHubAPI(getenv("GH_TOKEN"), getenv("GITHUB_REPOSITORY"), getenv("GITHUB_API_URL"))
	if err != nil {
		return errors.New("trusted gate operation failed")
	}
	api.client = noRedirectGitHubClient(dependencies.client)
	ctx := context.Background()
	if command == "resolve" {
		event, err := readWorkflowEvent(getenv)
		if err != nil {
			return err
		}
		candidate, err := api.CurrentCandidate(ctx, event, getenv("GITHUB_WORKFLOW_SHA"))
		if err != nil {
			return errors.New("trusted gate operation failed")
		}
		return writeOutputs(getenv("GITHUB_OUTPUT"), candidateOutputs(candidate, getenv("GITHUB_RUN_ATTEMPT")))
	}
	if command == "validate" || command == "preflight" {
		if command == "preflight" {
			if err := verifyPreflightInstallation(ctx, getenv, dependencies.client, dependencies.now()); err != nil {
				_ = writePhaseResult(getenv, "failed")
				return err
			}
		}
		event, candidate, err := loadExpectedCandidate(ctx, api, getenv)
		if err != nil {
			_ = writePhaseResult(getenv, "failed")
			return err
		}
		summary, err := runOctostate(ctx, api, event, getenv("GITHUB_WORKFLOW_SHA"), candidate, command, getenv("OCTOSTATE_GITHUB_TOKEN"), dependencies.runner, getenv, os.Environ())
		if err != nil {
			_ = writePhaseResult(getenv, "failed")
			return err
		}
		if summary != "" {
			if err := writeStepSummary(getenv("GITHUB_STEP_SUMMARY"), summary); err != nil {
				_ = writePhaseResult(getenv, "failed")
				return err
			}
		}
		return writePhaseResult(getenv, "passed")
	}

	event, err := readWorkflowEvent(getenv)
	if err != nil {
		return err
	}
	if command == "pending" {
		_, candidate, err := loadExpectedCandidate(ctx, api, getenv)
		if err != nil {
			return err
		}
		if err := publishStatus(ctx, api, "pending", &candidate, event, getenv); err != nil {
			return err
		}
		return writeOutputs(getenv("GITHUB_OUTPUT"), map[string]string{"run_attempt": getenv("GITHUB_RUN_ATTEMPT")})
	}

	var candidate *Candidate
	if getenv("RESOLUTION_RESULT") == "success" {
		_, expected, err := loadExpectedCandidate(ctx, api, getenv)
		if err == nil {
			candidate = &expected
		}
	}
	state := finalStatusState(candidate, getenv("GITHUB_RUN_ATTEMPT"),
		phaseResult{job: getenv("RESOLUTION_RESULT"), attempt: getenv("RESOLUTION_ATTEMPT")},
		phaseResult{job: getenv("PENDING_RESULT"), attempt: getenv("PENDING_ATTEMPT")},
		phaseResult{job: getenv("VALIDATION_JOB_RESULT"), output: getenv("VALIDATION_RESULT"), attempt: getenv("VALIDATION_ATTEMPT")},
		phaseResult{job: getenv("PREFLIGHT_JOB_RESULT"), output: getenv("PREFLIGHT_RESULT"), attempt: getenv("PREFLIGHT_ATTEMPT")},
	)
	return publishStatus(ctx, api, state, candidate, event, getenv)
}

func loadExpectedCandidate(ctx context.Context, api *GitHubAPI, getenv func(string) string) (PullRequestEvent, Candidate, error) {
	event, err := readWorkflowEvent(getenv)
	if err != nil {
		return PullRequestEvent{}, Candidate{}, err
	}
	candidate, err := api.CurrentCandidate(ctx, event, getenv("GITHUB_WORKFLOW_SHA"))
	if err != nil {
		return PullRequestEvent{}, Candidate{}, errors.New("trusted gate operation failed")
	}
	expectedBlob := getenv("EXPECTED_CONFIG_BLOB_SHA")
	if expectedBlob == "none" {
		expectedBlob = ""
	}
	expected := Candidate{
		BaseSHA:       getenv("EXPECTED_BASE_SHA"),
		HeadSHA:       getenv("EXPECTED_HEAD_SHA"),
		StatusSHA:     getenv("EXPECTED_STATUS_SHA"),
		ConfigBlobSHA: expectedBlob,
		ConfigChanged: getenv("EXPECTED_CONFIG_CHANGED") == "true",
	}
	if candidate != expected {
		return PullRequestEvent{}, Candidate{}, errors.New("trusted gate candidate changed")
	}
	return event, candidate, nil
}

func readWorkflowEvent(getenv func(string) string) (PullRequestEvent, error) {
	if getenv("GITHUB_EVENT_NAME") != "pull_request_target" {
		return PullRequestEvent{}, errors.New("unexpected workflow event")
	}
	path := getenv("GITHUB_EVENT_PATH")
	if path == "" {
		return PullRequestEvent{}, errors.New("pull request event is unavailable")
	}
	data, err := os.ReadFile(filepath.Clean(path))
	if err != nil {
		return PullRequestEvent{}, errors.New("pull request event is unavailable")
	}
	var event PullRequestEvent
	if err := json.Unmarshal(data, &event); err != nil || !supportedPREvent(event.Action) || event.Action != getenv("GITHUB_EVENT_ACTION") {
		return PullRequestEvent{}, errors.New("pull request event is malformed")
	}
	return event, nil
}

func runOctostate(
	ctx context.Context,
	api candidateSource,
	event PullRequestEvent,
	workflowSHA string,
	candidate Candidate,
	mode string,
	token string,
	runner commandRunner,
	getenv func(string) string,
	baseEnvironment []string,
) (string, error) {
	if api == nil || runner == nil || getenv == nil || !candidate.ConfigChanged || !shaPattern.MatchString(candidate.ConfigBlobSHA) ||
		(mode != "validate" && mode != "preflight") || (mode == "preflight" && token == "") {
		return "", errors.New("trusted gate operation failed")
	}
	current, err := api.CurrentCandidate(ctx, event, workflowSHA)
	if err != nil || current != candidate {
		return "", errors.New("trusted gate candidate changed")
	}
	content, err := api.ConfigBytes(ctx, candidate.ConfigBlobSHA)
	if err != nil {
		return "", errors.New("trusted gate operation failed")
	}
	temporaryDirectory, err := os.MkdirTemp("", "octostate-pr-config-")
	if err != nil {
		return "", errors.New("trusted gate operation failed")
	}
	defer os.RemoveAll(temporaryDirectory)
	configDirectory := filepath.Join(temporaryDirectory, "config")
	if err := os.Mkdir(configDirectory, 0o700); err != nil {
		return "", errors.New("trusted gate operation failed")
	}
	if err := os.WriteFile(filepath.Join(configDirectory, "organization.yaml"), content, 0o600); err != nil {
		return "", errors.New("trusted gate operation failed")
	}
	binary := getenv("OCTOSTATE_BIN")
	if binary == "" {
		binary = "octostate"
	}
	executable, err := runner.LookPath(binary)
	if err != nil {
		return "", errors.New("trusted gate operation failed")
	}
	args := []string{"config"}
	if mode == "validate" {
		args = append(args, "validate", "--config-dir", configDirectory)
	} else {
		args = append(args, "apply", "--config-dir", configDirectory, "--expected-org", "orang-gaboets", "--check", "--require-executable")
	}
	environment := sanitizedCLIEnvironment(baseEnvironment, mode, token)
	commandContext, cancel := context.WithTimeout(ctx, cliTimeout)
	defer cancel()
	stdout, _, err := runner.Run(commandContext, executable, args, environment)
	if err != nil {
		return "", errors.New("Octostate command failed")
	}
	if mode == "preflight" {
		return preflightSummary(stdout)
	}
	return "", nil
}

func sanitizedCLIEnvironment(environment []string, mode, token string) []string {
	values := make(map[string]string, len(environment)+1)
	for _, item := range environment {
		name, value, ok := strings.Cut(item, "=")
		if !ok || name == "" {
			continue
		}
		switch name {
		case "OCTOSTATE_GITHUB_TOKEN", "GH_TOKEN", "GITHUB_TOKEN", "OCTOSTATE_PREFLIGHT_APP_CLIENT_ID",
			"OCTOSTATE_PREFLIGHT_APP_PRIVATE_KEY", "OCTOSTATE_PREFLIGHT_INSTALLATION_ID", "OCTOSTATE_STATUS_APP_PRIVATE_KEY", "OCTOSTATE_STATUS_TOKEN":
			continue
		}
		values[name] = value
	}
	if mode == "preflight" {
		values["OCTOSTATE_GITHUB_TOKEN"] = token
	}
	names := make([]string, 0, len(values))
	for name := range values {
		names = append(names, name)
	}
	sort.Strings(names)
	result := make([]string, 0, len(names))
	for _, name := range names {
		result = append(result, name+"="+values[name])
	}
	return result
}

func preflightSummary(output []byte) (string, error) {
	var result map[string]any
	if err := json.Unmarshal(output, &result); err != nil || result["status"] != "check" {
		return "", errors.New("trusted preflight did not pass")
	}
	data, ok := result["data"].(map[string]any)
	if !ok {
		return "", errors.New("trusted preflight did not pass")
	}
	for _, name := range []string{"checked_actions", "skipped_actions"} {
		actions, ok := data[name].([]any)
		if !ok {
			return "", errors.New("trusted preflight did not pass")
		}
		for _, action := range actions {
			if _, ok := action.(map[string]any); !ok {
				return "", errors.New("trusted preflight did not pass")
			}
		}
	}
	return "## Read-only preflight summary\n\nThe preflight passed. This workflow summary omits live organization resource and action details.", nil
}

type phaseResult struct {
	job     string
	output  string
	attempt string
}

func finalStatusState(candidate *Candidate, currentAttempt string, resolution, pending, validation, preflight phaseResult) string {
	if !positiveDigits(currentAttempt) || candidate == nil || !phaseSucceeded(resolution, currentAttempt) || !phaseSucceeded(pending, currentAttempt) {
		return "failure"
	}
	if !candidate.ConfigChanged && validation.job == "skipped" && validation.output == "" && validation.attempt == "" &&
		preflight.job == "skipped" && preflight.output == "" && preflight.attempt == "" {
		return "success"
	}
	if candidate.ConfigChanged && phasePassed(validation, currentAttempt) && phasePassed(preflight, currentAttempt) {
		return "success"
	}
	return "failure"
}

func phaseSucceeded(result phaseResult, currentAttempt string) bool {
	return result.job == "success" && result.attempt == currentAttempt
}

func phasePassed(result phaseResult, currentAttempt string) bool {
	return phaseSucceeded(result, currentAttempt) && result.output == "passed"
}

func candidateOutputs(candidate Candidate, runAttempt string) map[string]string {
	blobSHA := candidate.ConfigBlobSHA
	if blobSHA == "" {
		blobSHA = "none"
	}
	return map[string]string{
		"base_sha":        candidate.BaseSHA,
		"head_sha":        candidate.HeadSHA,
		"status_sha":      candidate.StatusSHA,
		"config_changed":  strconv.FormatBool(candidate.ConfigChanged),
		"config_blob_sha": blobSHA,
		"run_attempt":     runAttempt,
	}
}

func writePhaseResult(getenv func(string) string, result string) error {
	if getenv == nil {
		return errors.New("GitHub output is unavailable")
	}
	return writeOutputs(getenv("GITHUB_OUTPUT"), map[string]string{
		"result":      result,
		"run_attempt": getenv("GITHUB_RUN_ATTEMPT"),
	})
}

func writeOutputs(path string, values map[string]string) error {
	if path == "" {
		return errors.New("GitHub output is unavailable")
	}
	var output strings.Builder
	for name, value := range values {
		if strings.ContainsAny(name+value, "\r\n") || name == "" {
			return errors.New("GitHub output is malformed")
		}
		fmt.Fprintf(&output, "%s=%s\n", name, value)
	}
	file, err := os.OpenFile(filepath.Clean(path), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return errors.New("GitHub output is unavailable")
	}
	defer file.Close()
	if _, err := io.WriteString(file, output.String()); err != nil {
		return errors.New("GitHub output is unavailable")
	}
	return nil
}

func writeStepSummary(path, summary string) error {
	if path == "" || strings.ContainsRune(summary, '\r') {
		return errors.New("GitHub step summary is unavailable")
	}
	file, err := os.OpenFile(filepath.Clean(path), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return errors.New("GitHub step summary is unavailable")
	}
	defer file.Close()
	if _, err := io.WriteString(file, summary+"\n"); err != nil {
		return errors.New("GitHub step summary is unavailable")
	}
	return nil
}

func statusDescription(state string) (string, error) {
	switch state {
	case "pending":
		return "Trusted configuration gate is running.", nil
	case "success":
		return "Trusted configuration gate passed.", nil
	case "failure":
		return "Configuration validation or trusted preflight needs maintainer attention.", nil
	default:
		return "", errors.New("invalid gate status")
	}
}

func publishStatus(ctx context.Context, api *GitHubAPI, state string, candidate *Candidate, event PullRequestEvent, getenv func(string) string) error {
	description, err := statusDescription(state)
	if err != nil || api == nil || getenv == nil || (state == "success" && candidate == nil) {
		return errors.New("trusted gate status could not be published")
	}
	runID, runAttempt := getenv("GITHUB_RUN_ID"), getenv("GITHUB_RUN_ATTEMPT")
	if !positiveDigits(runID) || !positiveDigits(runAttempt) {
		return errors.New("trusted gate status could not be published")
	}
	var run struct {
		Status     string `json:"status"`
		RunAttempt int    `json:"run_attempt"`
	}
	if err := api.getJSON(ctx, fmt.Sprintf("/repos/%s/actions/runs/%s", api.repository, runID), nil, &run); err != nil ||
		run.Status != "in_progress" || strconv.Itoa(run.RunAttempt) != runAttempt {
		return errors.New("trusted gate status could not be published")
	}
	if event.PullRequest.Number <= 0 {
		return errors.New("trusted gate status could not be published")
	}
	var currentPR PullRequestSnapshot
	if err := api.getJSON(ctx, fmt.Sprintf("/repos/%s/pulls/%d", api.repository, event.PullRequest.Number), nil, &currentPR); err != nil {
		return errors.New("trusted gate status could not be published")
	}
	var statusSHA string
	if candidate == nil {
		if state != "failure" || !shaPattern.MatchString(event.PullRequest.Head.SHA) {
			return errors.New("trusted gate status could not be published")
		}
		statusSHA = event.PullRequest.Head.SHA
		if currentPR.State == "open" {
			if currentPR.Head.SHA != statusSHA || currentPR.UpdatedAt != event.PullRequest.UpdatedAt {
				return errors.New("trusted gate status could not be published")
			}
			if currentPR.Base.SHA == event.PullRequest.Base.SHA && shaPattern.MatchString(event.PullRequest.MergeCommitSHA) {
				statusSHA = event.PullRequest.MergeCommitSHA
			}
		}
	} else {
		latest, err := api.CurrentCandidate(ctx, event, getenv("GITHUB_WORKFLOW_SHA"))
		if err != nil || latest != *candidate || currentPR.State != "open" {
			return errors.New("trusted gate status could not be published")
		}
		statusSHA = candidate.StatusSHA
	}
	if !shaPattern.MatchString(statusSHA) {
		return errors.New("trusted gate status could not be published")
	}
	token := getenv("OCTOSTATE_STATUS_TOKEN")
	if token == "" {
		return errors.New("trusted gate status could not be published")
	}
	marker, err := eventMarker(event)
	if err != nil {
		return errors.New("trusted gate status could not be published")
	}
	serverURL := strings.TrimRight(getenv("GITHUB_SERVER_URL"), "/")
	if serverURL == "" {
		serverURL = "https://github.com"
	}
	targetURL := serverURL + "/" + api.repository + "/actions/runs/" + runID + "?" + url.Values{
		"octostate_attempt": {runAttempt},
		"octostate_event":   {marker},
	}.Encode()
	statusAPI, err := NewGitHubAPI(token, api.repository, api.baseURL)
	if err != nil {
		return errors.New("trusted gate status could not be published")
	}
	statusAPI.client = api.client
	if _, err := statusAPI.Request(ctx, http.MethodPost,
		fmt.Sprintf("/repos/%s/statuses/%s", api.repository, statusSHA), nil,
		map[string]string{"state": state, "context": statusContext, "description": description, "target_url": targetURL},
		maxAPIResponse,
	); err != nil {
		return errors.New("trusted gate status could not be published")
	}
	return nil
}
