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
	"strings"
	"testing"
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
	if got := finalStatusState("success", "failure", &noop, "", ""); got != "failure" {
		t.Fatalf("no-op final state = %q, want failure after pending failure", got)
	}
	if got := finalStatusState("success", "success", &noop, "", ""); got != "success" {
		t.Fatalf("no-op final state = %q, want success", got)
	}
	changed := Candidate{BaseSHA: testBaseSHA, HeadSHA: testHeadSHA, StatusSHA: testMergeSHA, ConfigBlobSHA: testNewBlobSHA, ConfigChanged: true}
	if got := finalStatusState("success", "success", &changed, "passed", "passed"); got != "success" {
		t.Fatalf("changed final state = %q, want success", got)
	}
	for _, failedPhase := range []string{"resolution", "pending", "validation", "preflight"} {
		resolution, pending, validation, preflight := "success", "success", "passed", "passed"
		switch failedPhase {
		case "resolution":
			resolution = "failure"
		case "pending":
			pending = "failure"
		case "validation":
			validation = "failed"
		case "preflight":
			preflight = "failed"
		}
		if got := finalStatusState(resolution, pending, &changed, validation, preflight); got != "failure" {
			t.Errorf("final state with failed %s = %q, want failure", failedPhase, got)
		}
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
			body = jsonString(t, testConfigTree(testNewBlobSHA))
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
