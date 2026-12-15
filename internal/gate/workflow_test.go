package gate

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestRunOctostateUsesReadOnlyArgsAndIsolatesCredentials(t *testing.T) {
	candidate := Candidate{BaseSHA: testBaseSHA, HeadSHA: testHeadSHA, StatusSHA: testMergeSHA, ConfigBlobSHA: testNewBlobSHA, ConfigChanged: true}
	baseEnvironment := []string{
		"PATH=/usr/bin",
		"GH_TOKEN=gh-token-canary",
		"GITHUB_TOKEN=github-token-canary",
		"OCTOSTATE_GITHUB_TOKEN=octostate-token-canary",
		"OCTOSTATE_PREFLIGHT_APP_CLIENT_ID=app-client-id-canary",
		"OCTOSTATE_PREFLIGHT_APP_PRIVATE_KEY=private-key-canary",
		"OCTOSTATE_PREFLIGHT_INSTALLATION_ID=installation-id-canary",
		"OCTOSTATE_STATUS_APP_PRIVATE_KEY=status-key-canary",
		"OCTOSTATE_STATUS_TOKEN=status-token-canary",
	}
	tests := []struct {
		name        string
		mode        string
		token       string
		stdout      []byte
		wantArgs    []string
		wantSuffix  []string
		wantToken   string
		wantSummary bool
	}{
		{
			name:       "offline validation",
			mode:       "validate",
			stdout:     []byte("validation output is private"),
			wantArgs:   []string{"config", "validate", "--config-dir"},
			wantSuffix: []string{},
			wantToken:  "",
		},
		{
			name:        "read-only preflight",
			mode:        "preflight",
			token:       "read-only-token",
			stdout:      []byte(`{"status":"check","data":{"checked_actions":[{"action":"Create","repository":"private-resource-canary"}],"skipped_actions":[]}}`),
			wantArgs:    []string{"config", "apply", "--config-dir"},
			wantSuffix:  []string{"--expected-org", "orang-gaboets", "--check", "--require-executable"},
			wantToken:   "read-only-token",
			wantSummary: true,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			source := &fakeCandidateSource{current: candidate, config: []byte("organization: orang-gaboets\n")}
			runner := &fakeCommandRunner{stdout: test.stdout}
			getenv := mapGetenv(map[string]string{"OCTOSTATE_BIN": "octostate"})
			summary, err := runOctostate(context.Background(), source, testCandidateEvent(), testBaseSHA, candidate, test.mode, test.token, runner, getenv, baseEnvironment)
			if err != nil {
				t.Fatalf("runOctostate() error = %v", err)
			}
			if source.configSHA != candidate.ConfigBlobSHA {
				t.Fatalf("config blob SHA = %q, want %q", source.configSHA, candidate.ConfigBlobSHA)
			}
			if got := runner.args[:len(test.wantArgs)]; !reflect.DeepEqual(got, test.wantArgs) {
				t.Fatalf("Octostate args prefix = %#v, want %#v", got, test.wantArgs)
			}
			if len(runner.args) != len(test.wantArgs)+1+len(test.wantSuffix) ||
				!reflect.DeepEqual(runner.args[len(test.wantArgs)+1:], test.wantSuffix) {
				t.Fatalf("Octostate args = %#v, want prefix %#v, config directory, suffix %#v", runner.args, test.wantArgs, test.wantSuffix)
			}
			if runner.path != "/tmp/octostate" {
				t.Fatalf("Octostate executable = %q", runner.path)
			}
			if !runner.hasDeadline {
				t.Fatal("Octostate invocation has no timeout deadline")
			}
			if string(runner.configBytes) != string(source.config) {
				t.Fatalf("temporary config = %q, want fetched blob %q", runner.configBytes, source.config)
			}
			environment := environmentMap(runner.environment)
			for _, name := range []string{
				"GH_TOKEN", "GITHUB_TOKEN", "OCTOSTATE_PREFLIGHT_APP_CLIENT_ID", "OCTOSTATE_PREFLIGHT_APP_PRIVATE_KEY",
				"OCTOSTATE_PREFLIGHT_INSTALLATION_ID", "OCTOSTATE_STATUS_APP_PRIVATE_KEY", "OCTOSTATE_STATUS_TOKEN",
			} {
				if _, exists := environment[name]; exists {
					t.Errorf("Octostate environment contains credential %s", name)
				}
			}
			if got := environment["OCTOSTATE_GITHUB_TOKEN"]; got != test.wantToken {
				t.Errorf("Octostate read-only token = %q, want %q", got, test.wantToken)
			}
			if test.wantSummary {
				if !strings.Contains(summary, "The preflight passed.") || strings.Contains(summary, "checked_actions") || strings.Contains(summary, "private-resource-canary") {
					t.Fatalf("preflight summary is not sanitized: %q", summary)
				}
			} else if summary != "" {
				t.Fatalf("validation summary = %q, want empty", summary)
			}
		})
	}
}

func TestRunOctostateSanitizesProcessFailure(t *testing.T) {
	candidate := Candidate{BaseSHA: testBaseSHA, HeadSHA: testHeadSHA, StatusSHA: testMergeSHA, ConfigBlobSHA: testNewBlobSHA, ConfigChanged: true}
	source := &fakeCandidateSource{current: candidate, config: []byte("organization: orang-gaboets\n")}
	runner := &fakeCommandRunner{err: errors.New("private-repository-canary")}
	_, err := runOctostate(context.Background(), source, testCandidateEvent(), testBaseSHA, candidate, "validate", "", runner, mapGetenv(nil), []string{"PATH=/usr/bin"})
	if err == nil || strings.Contains(err.Error(), "private-repository-canary") {
		t.Fatalf("runOctostate() error = %v, want generic failure", err)
	}
}

func TestPreflightSummaryRejectsInvalidOrIncompleteCLIOutput(t *testing.T) {
	for _, output := range [][]byte{
		[]byte("not-json"),
		[]byte(`{"status":"apply","data":{"checked_actions":[],"skipped_actions":[]}}`),
		[]byte(`{"status":"check","data":{"checked_actions":[],"skipped_actions":null}}`),
		[]byte(`{"status":"check","data":{"checked_actions":["not-an-action"],"skipped_actions":[]}}`),
	} {
		if _, err := preflightSummary(output); err == nil {
			t.Errorf("preflightSummary(%q) accepted invalid CLI output", output)
		}
	}
}

func TestFinalStatusStateRequiresPendingAndAllChangedConfigPhases(t *testing.T) {
	noop := Candidate{BaseSHA: testBaseSHA, HeadSHA: testHeadSHA, StatusSHA: testMergeSHA}
	current := "1"
	resolution := phaseResult{job: "success", attempt: current}
	pending := phaseResult{job: "success", attempt: current}
	skipped := phaseResult{job: "skipped"}
	if got := finalStatusState(&noop, current, resolution, phaseResult{job: "failure"}, skipped, skipped); got != "failure" {
		t.Fatalf("no-op final state = %q, want failure after pending failure", got)
	}
	if got := finalStatusState(&noop, current, resolution, pending, skipped, skipped); got != "success" {
		t.Fatalf("no-op final state = %q, want success", got)
	}
	changed := Candidate{BaseSHA: testBaseSHA, HeadSHA: testHeadSHA, StatusSHA: testMergeSHA, ConfigBlobSHA: testNewBlobSHA, ConfigChanged: true}
	passed := phaseResult{job: "success", output: "passed", attempt: current}
	if got := finalStatusState(&changed, current, resolution, pending, passed, passed); got != "success" {
		t.Fatalf("changed final state = %q, want success", got)
	}
	if got := finalStatusState(nil, current, resolution, pending, passed, passed); got != "failure" {
		t.Errorf("final state with missing candidate = %q, want failure", got)
	}
	if got := finalStatusState(&changed, "0", resolution, pending, passed, passed); got != "failure" {
		t.Errorf("final state with invalid attempt = %q, want failure", got)
	}
}

func TestCandidateOutputsIncludeProducingAttempt(t *testing.T) {
	candidate := Candidate{BaseSHA: testBaseSHA, HeadSHA: testHeadSHA, StatusSHA: testMergeSHA}
	outputs := candidateOutputs(candidate, "3")
	if outputs["run_attempt"] != "3" {
		t.Fatalf("resolver attempt output = %q, want 3", outputs["run_attempt"])
	}
}

func TestWritePhaseResultIncludesProducingAttempt(t *testing.T) {
	for _, result := range []string{"passed", "failed"} {
		t.Run(result, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "output")
			getenv := mapGetenv(map[string]string{"GITHUB_OUTPUT": path, "GITHUB_RUN_ATTEMPT": "3"})
			if err := writePhaseResult(getenv, result); err != nil {
				t.Fatalf("writePhaseResult() error = %v", err)
			}
			data, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			outputs := make(map[string]string)
			for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
				name, value, ok := strings.Cut(line, "=")
				if !ok {
					t.Fatalf("malformed phase output line %q", line)
				}
				outputs[name] = value
			}
			if outputs["result"] != result || outputs["run_attempt"] != "3" || len(outputs) != 2 {
				t.Fatalf("phase outputs = %#v, want result %q and attempt 3", outputs, result)
			}
		})
	}
}

func TestPendingCommandExportsAttemptAfterPublishing(t *testing.T) {
	event := testCandidateEvent()
	event.PullRequest.MergeCommitSHA = testMergeSHA
	eventData, err := json.Marshal(event)
	if err != nil {
		t.Fatal(err)
	}
	eventPath := filepath.Join(t.TempDir(), "event.json")
	if err := os.WriteFile(eventPath, eventData, 0o600); err != nil {
		t.Fatal(err)
	}
	outputPath := filepath.Join(t.TempDir(), "output")
	client, post := statusTestClient(t, testCurrentPR(), "in_progress", 2)
	values := map[string]string{
		"GITHUB_EVENT_NAME":        "pull_request_target",
		"GITHUB_EVENT_ACTION":      event.Action,
		"GITHUB_EVENT_PATH":        eventPath,
		"GITHUB_REPOSITORY":        expectedRepository,
		"GITHUB_WORKFLOW_SHA":      testBaseSHA,
		"GITHUB_RUN_ID":            "123",
		"GITHUB_RUN_ATTEMPT":       "2",
		"GITHUB_SERVER_URL":        "https://github.com",
		"GITHUB_OUTPUT":            outputPath,
		"GH_TOKEN":                 "read-token",
		"OCTOSTATE_STATUS_TOKEN":   "status-token",
		"EXPECTED_BASE_SHA":        testBaseSHA,
		"EXPECTED_HEAD_SHA":        testHeadSHA,
		"EXPECTED_STATUS_SHA":      testMergeSHA,
		"EXPECTED_CONFIG_CHANGED":  "true",
		"EXPECTED_CONFIG_BLOB_SHA": testNewBlobSHA,
	}
	if err := runWithDependencies([]string{"pending"}, mapGetenv(values), runDependencies{
		client: client,
		runner: &fakeCommandRunner{},
		now:    time.Now,
	}); err != nil {
		t.Fatalf("pending command error = %v", err)
	}
	if post.body["state"] != "pending" {
		t.Fatalf("published status = %q, want pending", post.body["state"])
	}
	output, err := os.ReadFile(outputPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(output), "run_attempt=2\n") {
		t.Fatalf("pending step output = %q, want current attempt 2", output)
	}
}

func TestPublishStatusBindsSuccessfulStatusToFreshCandidateAndRun(t *testing.T) {
	candidate := Candidate{BaseSHA: testBaseSHA, HeadSHA: testHeadSHA, StatusSHA: testMergeSHA, ConfigBlobSHA: testNewBlobSHA, ConfigChanged: true}
	event := testCandidateEvent()
	event.PullRequest.MergeCommitSHA = testMergeSHA
	client, post := statusTestClient(t, testCurrentPR(), "in_progress", 1)
	api := newStatusTestAPI(t, client)
	getenv := mapGetenv(map[string]string{
		"GITHUB_RUN_ID":          "123",
		"GITHUB_RUN_ATTEMPT":     "1",
		"GITHUB_WORKFLOW_SHA":    testBaseSHA,
		"GITHUB_SERVER_URL":      "https://github.com",
		"OCTOSTATE_STATUS_TOKEN": "status-token",
	})
	if err := publishStatus(context.Background(), api, "success", &candidate, event, getenv); err != nil {
		t.Fatalf("publishStatus() error = %v", err)
	}
	if post.path != "/repos/orang-gaboets/octostate-control/statuses/"+testMergeSHA {
		t.Fatalf("status POST path = %q", post.path)
	}
	if post.authorization != "Bearer status-token" || post.body["state"] != "success" ||
		post.body["context"] != statusContext || post.body["description"] != "Trusted configuration gate passed." {
		t.Fatalf("status POST = %#v", post)
	}
	targetURL, err := url.Parse(post.body["target_url"])
	if err != nil || targetURL.Query().Get("octostate_event") == "" || targetURL.Query().Get("octostate_attempt") != "1" {
		t.Fatalf("status target URL = %q, missing event marker or current attempt", post.body["target_url"])
	}
}

func TestPublishStatusRejectsInactiveOrWrongAttemptRun(t *testing.T) {
	event := testCandidateEvent()
	for _, test := range []struct {
		name       string
		status     string
		apiAttempt int
	}{
		{"completed run", "completed", 1},
		{"wrong attempt", "in_progress", 2},
	} {
		t.Run(test.name, func(t *testing.T) {
			client, post := statusTestClient(t, testCurrentPR(), test.status, test.apiAttempt)
			api := newStatusTestAPI(t, client)
			getenv := mapGetenv(map[string]string{
				"GITHUB_RUN_ID": "123", "GITHUB_RUN_ATTEMPT": "1", "OCTOSTATE_STATUS_TOKEN": "status-token",
			})
			if err := publishStatus(context.Background(), api, "failure", nil, event, getenv); err == nil {
				t.Fatal("publishStatus() accepted an inactive or superseded workflow attempt")
			}
			if post.path != "" {
				t.Fatalf("publishStatus() posted a status for an inactive run: %#v", post)
			}
		})
	}
}

func TestPublishStatusRejectsSupersededCandidate(t *testing.T) {
	current := testCurrentPR()
	current.Head.SHA = strings.Repeat("9", 64)
	client, post := statusTestClient(t, current, "in_progress", 1)
	api := newStatusTestAPI(t, client)
	event := testCandidateEvent()
	candidate := Candidate{BaseSHA: testBaseSHA, HeadSHA: testHeadSHA, StatusSHA: testMergeSHA, ConfigBlobSHA: testNewBlobSHA, ConfigChanged: true}
	getenv := mapGetenv(map[string]string{
		"GITHUB_RUN_ID": "123", "GITHUB_RUN_ATTEMPT": "1", "GITHUB_WORKFLOW_SHA": testBaseSHA,
		"OCTOSTATE_STATUS_TOKEN": "status-token",
	})
	if err := publishStatus(context.Background(), api, "success", &candidate, event, getenv); err == nil {
		t.Fatal("publishStatus() accepted a candidate superseded by a newer PR head")
	}
	if post.path != "" {
		t.Fatalf("publishStatus() posted a status for a stale candidate: %#v", post)
	}
}

func TestPublishFailureUsesSafeEventRevisionFallback(t *testing.T) {
	event := testCandidateEvent()
	client, post := statusTestClient(t, testCurrentPR(), "in_progress", 1)
	api := newStatusTestAPI(t, client)
	getenv := mapGetenv(map[string]string{
		"GITHUB_RUN_ID": "123", "GITHUB_RUN_ATTEMPT": "1", "OCTOSTATE_STATUS_TOKEN": "status-token",
	})
	if err := publishStatus(context.Background(), api, "failure", nil, event, getenv); err != nil {
		t.Fatalf("publishStatus() error = %v", err)
	}
	if want := "/repos/orang-gaboets/octostate-control/statuses/" + testHeadSHA; post.path != want {
		t.Fatalf("status fallback path = %q, want event head %q", post.path, want)
	}
	event.PullRequest.MergeCommitSHA = testMergeSHA
	client, post = statusTestClient(t, testCurrentPR(), "in_progress", 1)
	api = newStatusTestAPI(t, client)
	if err := publishStatus(context.Background(), api, "failure", nil, event, getenv); err != nil {
		t.Fatalf("publishStatus() with current event merge error = %v", err)
	}
	if want := "/repos/orang-gaboets/octostate-control/statuses/" + testMergeSHA; post.path != want {
		t.Fatalf("status fallback path = %q, want current event merge %q", post.path, want)
	}
}

func TestLoadExpectedCandidateRejectsMismatchFromResolveOutput(t *testing.T) {
	event := testCandidateEvent()
	data, err := json.Marshal(event)
	if err != nil {
		t.Fatal(err)
	}
	eventPath := filepath.Join(t.TempDir(), "event.json")
	if err := os.WriteFile(eventPath, data, 0o600); err != nil {
		t.Fatal(err)
	}
	values := map[string]string{
		"GITHUB_EVENT_NAME":        "pull_request_target",
		"GITHUB_EVENT_ACTION":      event.Action,
		"GITHUB_EVENT_PATH":        eventPath,
		"GITHUB_WORKFLOW_SHA":      testBaseSHA,
		"EXPECTED_BASE_SHA":        testBaseSHA,
		"EXPECTED_HEAD_SHA":        testHeadSHA,
		"EXPECTED_STATUS_SHA":      testMergeSHA,
		"EXPECTED_CONFIG_CHANGED":  "true",
		"EXPECTED_CONFIG_BLOB_SHA": testNewBlobSHA,
	}
	client, _ := statusTestClient(t, testCurrentPR(), "in_progress", 1)
	api := newStatusTestAPI(t, client)
	_, candidate, err := loadExpectedCandidate(context.Background(), api, mapGetenv(values))
	if err != nil {
		t.Fatalf("loadExpectedCandidate() error = %v", err)
	}
	if candidate.ConfigBlobSHA != testNewBlobSHA || !candidate.ConfigChanged {
		t.Fatalf("loadExpectedCandidate() = %#v, want current changed candidate", candidate)
	}
	values["EXPECTED_STATUS_SHA"] = strings.Repeat("8", 64)
	if _, _, err := loadExpectedCandidate(context.Background(), api, mapGetenv(values)); err == nil {
		t.Fatal("loadExpectedCandidate() accepted an expected candidate different from the latest resolution")
	}
}

func TestPublishFailureRejectsStaleMetadataEvent(t *testing.T) {
	event := testCandidateEvent()
	event.PullRequest.MergeCommitSHA = testMergeSHA
	currentPR := testCurrentPR()
	currentPR.UpdatedAt = "2026-12-12T09:00:00Z"
	client, post := statusTestClient(t, currentPR, "in_progress", 1)
	api := newStatusTestAPI(t, client)
	getenv := mapGetenv(map[string]string{
		"GITHUB_RUN_ID": "123", "GITHUB_RUN_ATTEMPT": "1", "OCTOSTATE_STATUS_TOKEN": "status-token",
	})
	if err := publishStatus(context.Background(), api, "failure", nil, event, getenv); err == nil {
		t.Fatal("publishStatus() accepted a stale metadata event for the current merge commit")
	}
	if post.path != "" {
		t.Fatalf("publishStatus() posted status for stale metadata event: %#v", post)
	}
}

type capturedStatus struct {
	path          string
	authorization string
	body          map[string]string
}

func statusTestClient(t *testing.T, currentPR PullRequestSnapshot, runStatus string, runAttempt int) (*http.Client, *capturedStatus) {
	return statusTestClientForConfig(t, currentPR, runStatus, runAttempt, true)
}

func statusTestClientForConfig(t *testing.T, currentPR PullRequestSnapshot, runStatus string, runAttempt int, configChanged bool) (*http.Client, *capturedStatus) {
	t.Helper()
	post := &capturedStatus{}
	return &http.Client{Transport: roundTripFunc(func(request *http.Request) (*http.Response, error) {
		body := "{}"
		status := http.StatusOK
		switch {
		case request.URL.Path == "/repos/"+expectedRepository+"/actions/runs/123":
			body = jsonString(t, map[string]any{"status": runStatus, "run_attempt": runAttempt})
		case request.URL.Path == "/repos/"+expectedRepository+"/pulls/12":
			body = jsonString(t, currentPR)
		case request.URL.Path == "/repos/"+expectedRepository+"/git/commits/"+testBaseSHA:
			body = jsonString(t, GitCommit{SHA: testBaseSHA, Tree: GitTreeRef{SHA: testBaseTreeSHA}})
		case request.URL.Path == "/repos/"+expectedRepository+"/git/commits/"+testMergeSHA:
			body = jsonString(t, testMergeCommit())
		case request.URL.Path == "/repos/"+expectedRepository+"/git/trees/"+testBaseTreeSHA:
			body = jsonString(t, testConfigTree(""))
		case request.URL.Path == "/repos/"+expectedRepository+"/git/trees/"+testMergeTreeSHA:
			blobSHA := testNewBlobSHA
			if !configChanged {
				blobSHA = ""
			}
			body = jsonString(t, testConfigTree(blobSHA))
		case request.Method == http.MethodPost && strings.Contains(request.URL.Path, "/statuses/"):
			post.path = request.URL.Path
			post.authorization = request.Header.Get("Authorization")
			if err := json.NewDecoder(request.Body).Decode(&post.body); err != nil {
				t.Errorf("decode status POST body: %v", err)
			}
			status = http.StatusCreated
		default:
			t.Fatalf("unexpected GitHub request %s %s", request.Method, request.URL.String())
		}
		return &http.Response{StatusCode: status, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body)), Request: request}, nil
	})}, post
}

func newStatusTestAPI(t *testing.T, client *http.Client) *GitHubAPI {
	t.Helper()
	api, err := NewGitHubAPI("read-token", expectedRepository, "https://api.github.com")
	if err != nil {
		t.Fatal(err)
	}
	api.client = client
	return api
}

type fakeCandidateSource struct {
	current   Candidate
	config    []byte
	configSHA string
	err       error
}

func (source *fakeCandidateSource) CurrentCandidate(context.Context, PullRequestEvent, string) (Candidate, error) {
	return source.current, source.err
}

func (source *fakeCandidateSource) ConfigBytes(_ context.Context, sha string) ([]byte, error) {
	source.configSHA = sha
	return source.config, source.err
}

type fakeCommandRunner struct {
	path        string
	args        []string
	environment []string
	configBytes []byte
	stdout      []byte
	lookErr     error
	err         error
	hasDeadline bool
}

func (runner *fakeCommandRunner) LookPath(string) (string, error) {
	if runner.lookErr != nil {
		return "", runner.lookErr
	}
	return "/tmp/octostate", nil
}

func (runner *fakeCommandRunner) Run(ctx context.Context, executable string, args []string, environment []string) ([]byte, []byte, error) {
	_, runner.hasDeadline = ctx.Deadline()
	runner.path = executable
	runner.args = append([]string(nil), args...)
	runner.environment = append([]string(nil), environment...)
	for i, arg := range args {
		if arg == "--config-dir" && i+1 < len(args) {
			runner.configBytes, _ = os.ReadFile(filepath.Join(args[i+1], "organization.yaml"))
			break
		}
	}
	return runner.stdout, []byte("private-cli-output"), runner.err
}

func environmentMap(environment []string) map[string]string {
	values := make(map[string]string)
	for _, item := range environment {
		name, value, ok := strings.Cut(item, "=")
		if ok {
			values[name] = value
		}
	}
	return values
}

func TestPublishRequiresSuccessfulCurrentAttemptJobResults(t *testing.T) {
	tests := []publishStatusTestCase{
		{
			name:              "changed config succeeds when every phase passed in current attempt",
			configChanged:     true,
			currentAttempt:    "1",
			resolutionJob:     "success",
			pendingJob:        "success",
			resolutionAttempt: "1",
			pendingAttempt:    "1",
			validationJob:     "success",
			validationOutput:  "passed",
			validationAttempt: "1",
			preflightJob:      "success",
			preflightOutput:   "passed",
			preflightAttempt:  "1",
			want:              "success",
		},
		{
			name:           "resolution failure cannot publish success",
			configChanged:  true,
			currentAttempt: "1",
			resolutionJob:  "failure",
			pendingJob:     "skipped",
			validationJob:  "skipped",
			preflightJob:   "skipped",
			want:           "failure",
		},
		{
			name:              "resolution cancellation cannot publish success",
			configChanged:     true,
			currentAttempt:    "1",
			resolutionJob:     "cancelled",
			pendingJob:        "skipped",
			resolutionAttempt: "1",
			validationJob:     "skipped",
			preflightJob:      "skipped",
			want:              "failure",
		},
		{
			name:              "resolution skip cannot publish success",
			configChanged:     true,
			currentAttempt:    "1",
			resolutionJob:     "skipped",
			pendingJob:        "skipped",
			resolutionAttempt: "1",
			validationJob:     "skipped",
			preflightJob:      "skipped",
			want:              "failure",
		},
		{
			name:              "pending cancellation cannot publish success",
			configChanged:     true,
			currentAttempt:    "1",
			resolutionJob:     "success",
			pendingJob:        "cancelled",
			resolutionAttempt: "1",
			pendingAttempt:    "1",
			validationJob:     "skipped",
			preflightJob:      "skipped",
			want:              "failure",
		},
		{
			name:              "pending skip cannot publish success",
			configChanged:     true,
			currentAttempt:    "1",
			resolutionJob:     "success",
			pendingJob:        "skipped",
			resolutionAttempt: "1",
			pendingAttempt:    "1",
			validationJob:     "skipped",
			preflightJob:      "skipped",
			want:              "failure",
		},
		{
			name:              "pending failure cannot publish success",
			configChanged:     true,
			currentAttempt:    "1",
			resolutionJob:     "success",
			pendingJob:        "failure",
			resolutionAttempt: "1",
			pendingAttempt:    "1",
			validationJob:     "success",
			validationOutput:  "passed",
			validationAttempt: "1",
			preflightJob:      "success",
			preflightOutput:   "passed",
			preflightAttempt:  "1",
			want:              "failure",
		},
		{
			name:              "missing resolver attempt cannot publish success",
			configChanged:     true,
			currentAttempt:    "1",
			resolutionJob:     "success",
			pendingJob:        "success",
			pendingAttempt:    "1",
			validationJob:     "success",
			validationOutput:  "passed",
			validationAttempt: "1",
			preflightJob:      "success",
			preflightOutput:   "passed",
			preflightAttempt:  "1",
			want:              "failure",
		},
		{
			name:              "validation failure overrides stale passed output",
			configChanged:     true,
			currentAttempt:    "1",
			resolutionJob:     "success",
			pendingJob:        "success",
			resolutionAttempt: "1",
			pendingAttempt:    "1",
			validationJob:     "failure",
			validationOutput:  "passed",
			validationAttempt: "1",
			preflightJob:      "success",
			preflightOutput:   "passed",
			preflightAttempt:  "1",
			want:              "failure",
		},
		{
			name:              "validation job success with failed step output cannot publish success",
			configChanged:     true,
			currentAttempt:    "1",
			resolutionJob:     "success",
			pendingJob:        "success",
			resolutionAttempt: "1",
			pendingAttempt:    "1",
			validationJob:     "success",
			validationOutput:  "failed",
			validationAttempt: "1",
			preflightJob:      "success",
			preflightOutput:   "passed",
			preflightAttempt:  "1",
			want:              "failure",
		},
		{
			name:              "validation cancellation overrides stale passed output",
			configChanged:     true,
			currentAttempt:    "1",
			resolutionJob:     "success",
			pendingJob:        "success",
			resolutionAttempt: "1",
			pendingAttempt:    "1",
			validationJob:     "cancelled",
			validationOutput:  "passed",
			validationAttempt: "1",
			preflightJob:      "success",
			preflightOutput:   "passed",
			preflightAttempt:  "1",
			want:              "failure",
		},
		{
			name:              "validation skip overrides stale passed output",
			configChanged:     true,
			currentAttempt:    "1",
			resolutionJob:     "success",
			pendingJob:        "success",
			resolutionAttempt: "1",
			pendingAttempt:    "1",
			validationJob:     "skipped",
			validationOutput:  "passed",
			validationAttempt: "1",
			preflightJob:      "success",
			preflightOutput:   "passed",
			preflightAttempt:  "1",
			want:              "failure",
		},
		{
			name:              "preflight failure overrides stale passed output",
			configChanged:     true,
			currentAttempt:    "1",
			resolutionJob:     "success",
			pendingJob:        "success",
			resolutionAttempt: "1",
			pendingAttempt:    "1",
			validationJob:     "success",
			validationOutput:  "passed",
			validationAttempt: "1",
			preflightJob:      "failure",
			preflightOutput:   "passed",
			preflightAttempt:  "1",
			want:              "failure",
		},
		{
			name:              "preflight job success with failed step output cannot publish success",
			configChanged:     true,
			currentAttempt:    "1",
			resolutionJob:     "success",
			pendingJob:        "success",
			resolutionAttempt: "1",
			pendingAttempt:    "1",
			validationJob:     "success",
			validationOutput:  "passed",
			validationAttempt: "1",
			preflightJob:      "success",
			preflightOutput:   "failed",
			preflightAttempt:  "1",
			want:              "failure",
		},
		{
			name:              "preflight cancellation overrides stale passed output",
			configChanged:     true,
			currentAttempt:    "1",
			resolutionJob:     "success",
			pendingJob:        "success",
			resolutionAttempt: "1",
			pendingAttempt:    "1",
			validationJob:     "success",
			validationOutput:  "passed",
			validationAttempt: "1",
			preflightJob:      "cancelled",
			preflightOutput:   "passed",
			preflightAttempt:  "1",
			want:              "failure",
		},
		{
			name:              "preflight skip overrides stale passed output",
			configChanged:     true,
			currentAttempt:    "1",
			resolutionJob:     "success",
			pendingJob:        "success",
			resolutionAttempt: "1",
			pendingAttempt:    "1",
			validationJob:     "success",
			validationOutput:  "passed",
			validationAttempt: "1",
			preflightJob:      "skipped",
			preflightOutput:   "passed",
			preflightAttempt:  "1",
			want:              "failure",
		},
		{
			name:              "partial changed-config rerun cannot reuse prior phase attempts",
			configChanged:     true,
			currentAttempt:    "2",
			resolutionJob:     "success",
			pendingJob:        "success",
			resolutionAttempt: "2",
			pendingAttempt:    "2",
			validationJob:     "success",
			validationOutput:  "passed",
			validationAttempt: "1",
			preflightJob:      "success",
			preflightOutput:   "passed",
			preflightAttempt:  "1",
			want:              "failure",
		},
		{
			name:              "unrelated no-op succeeds with current resolver and pending and intentional skips",
			configChanged:     false,
			currentAttempt:    "1",
			resolutionJob:     "success",
			pendingJob:        "success",
			resolutionAttempt: "1",
			pendingAttempt:    "1",
			validationJob:     "skipped",
			preflightJob:      "skipped",
			want:              "success",
		},
		{
			name:              "partial no-op rerun cannot reuse prior resolver and pending outputs",
			configChanged:     false,
			currentAttempt:    "2",
			resolutionJob:     "success",
			pendingJob:        "success",
			resolutionAttempt: "1",
			pendingAttempt:    "1",
			validationJob:     "skipped",
			preflightJob:      "skipped",
			want:              "failure",
		},
		{
			name:              "no-op rejects unexpected validation success",
			configChanged:     false,
			currentAttempt:    "1",
			resolutionJob:     "success",
			pendingJob:        "success",
			resolutionAttempt: "1",
			pendingAttempt:    "1",
			validationJob:     "success",
			validationOutput:  "passed",
			validationAttempt: "1",
			preflightJob:      "skipped",
			want:              "failure",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got := publishStatusForTest(t, test)
			if got != test.want {
				t.Fatalf("published status = %q, want %q", got, test.want)
			}
		})
	}
}

type publishStatusTestCase struct {
	name              string
	configChanged     bool
	currentAttempt    string
	resolutionJob     string
	pendingJob        string
	resolutionAttempt string
	pendingAttempt    string
	validationJob     string
	validationOutput  string
	validationAttempt string
	preflightJob      string
	preflightOutput   string
	preflightAttempt  string
	want              string
}

func publishStatusForTest(t *testing.T, test publishStatusTestCase) string {
	t.Helper()
	event := testCandidateEvent()
	event.PullRequest.MergeCommitSHA = testMergeSHA
	eventJSON, err := json.Marshal(event)
	if err != nil {
		t.Fatal(err)
	}
	eventPath := filepath.Join(t.TempDir(), "event.json")
	if err := os.WriteFile(eventPath, eventJSON, 0o600); err != nil {
		t.Fatal(err)
	}
	runAttempt := test.currentAttempt
	apiAttempt := 1
	if runAttempt == "2" {
		apiAttempt = 2
	}
	client, post := statusTestClientForConfig(t, testCurrentPR(), "in_progress", apiAttempt, test.configChanged)
	expectedBlob := testNewBlobSHA
	if !test.configChanged {
		expectedBlob = "none"
	}
	values := map[string]string{
		"GITHUB_EVENT_NAME":        "pull_request_target",
		"GITHUB_EVENT_ACTION":      event.Action,
		"GITHUB_EVENT_PATH":        eventPath,
		"GITHUB_REPOSITORY":        expectedRepository,
		"GITHUB_WORKFLOW_SHA":      testBaseSHA,
		"GITHUB_RUN_ID":            "123",
		"GITHUB_RUN_ATTEMPT":       runAttempt,
		"GITHUB_SERVER_URL":        "https://github.com",
		"GH_TOKEN":                 "read-token",
		"OCTOSTATE_STATUS_TOKEN":   "status-token",
		"EXPECTED_BASE_SHA":        testBaseSHA,
		"EXPECTED_HEAD_SHA":        testHeadSHA,
		"EXPECTED_STATUS_SHA":      testMergeSHA,
		"EXPECTED_CONFIG_CHANGED":  strconv.FormatBool(test.configChanged),
		"EXPECTED_CONFIG_BLOB_SHA": expectedBlob,
		"RESOLUTION_RESULT":        test.resolutionJob,
		"RESOLUTION_ATTEMPT":       test.resolutionAttempt,
		"PENDING_RESULT":           test.pendingJob,
		"PENDING_ATTEMPT":          test.pendingAttempt,
		"VALIDATION_JOB_RESULT":    test.validationJob,
		"VALIDATION_RESULT":        test.validationOutput,
		"VALIDATION_ATTEMPT":       test.validationAttempt,
		"PREFLIGHT_JOB_RESULT":     test.preflightJob,
		"PREFLIGHT_RESULT":         test.preflightOutput,
		"PREFLIGHT_ATTEMPT":        test.preflightAttempt,
	}
	err = runWithDependencies([]string{"publish"}, mapGetenv(values), runDependencies{
		client: client,
		runner: &fakeCommandRunner{},
		now:    time.Now,
	})
	if err != nil {
		t.Fatalf("publish command error = %v", err)
	}
	return post.body["state"]
}
