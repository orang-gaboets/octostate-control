package gate

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestFetchStatusesDecodesGitHubTopLevelArray(t *testing.T) {
	event := testPREvent()
	marker, err := eventMarker(event)
	if err != nil {
		t.Fatal(err)
	}
	response := fmt.Sprintf(`[
  {
    "url": "https://api.github.com/repos/orang-gaboets/octostate-control/statuses/%s",
    "id": 123,
    "state": "success",
    "description": "passed",
    "target_url": "https://github.com/orang-gaboets/octostate-control/actions/runs/123?octostate_attempt=1&octostate_event=%s",
    "context": "Octostate / configuration gate",
    "created_at": "2026-12-12T08:50:28Z",
    "updated_at": "2026-12-12T08:50:28Z",
    "creator": {"login": "gate-app", "id": 123, "type": "Bot"}
  }
]`, testSHA, marker)
	api := testGitHubAPI(t, response, func(r *http.Request) {
		if r.URL.String() != "https://api.github.com/repos/orang-gaboets/octostate-control/commits/"+testSHA+"/statuses?per_page=100" {
			t.Errorf("unexpected request URL: %s", r.URL.String())
		}
		if r.Method != http.MethodGet {
			t.Errorf("request method = %q, want GET", r.Method)
		}
		if got := r.Header.Get("Authorization"); got != "" {
			t.Errorf("status lookup sent Authorization header %q", got)
		}
	})

	statuses, err := api.fetchStatuses(context.Background(), testSHA)
	if err != nil {
		t.Fatalf("FetchStatuses() error = %v", err)
	}
	if len(statuses) != 1 || statuses[0].State != "success" || statuses[0].Context != "Octostate / configuration gate" {
		t.Fatalf("FetchStatuses() = %#v, want one successful gate status", statuses)
	}
	state, err := WaitForFreshStatus(context.Background(), event, func(context.Context) ([]CommitStatus, error) {
		return statuses, nil
	}, func(_ context.Context, _ PullRequestEvent, runID, attempt string) bool {
		return runID == "123" && attempt == "1"
	}, time.Second, time.Millisecond)
	if err != nil || state != "success" {
		t.Fatalf("WaitForFreshStatus() = (%q, %v), want event-matched success", state, err)
	}
}

func TestFetchStatusesRejectsWrapperObject(t *testing.T) {
	api := testGitHubAPI(t, `{"statuses":[]}`, nil)

	if _, err := api.fetchStatuses(context.Background(), testSHA); err == nil {
		t.Fatal("FetchStatuses() accepted an object instead of GitHub's top-level status array")
	}
}

func TestGitHubAPIRejectsOversizedResponseBodies(t *testing.T) {
	api := testGitHubAPI(t, "", nil)
	api.client = &http.Client{Transport: roundTripFunc(func(request *http.Request) (*http.Response, error) {
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     make(http.Header),
			Body:       io.NopCloser(bytes.NewReader(make([]byte, maxAPIResponse+1))),
			Request:    request,
		}, nil
	})}
	if _, err := api.Request(context.Background(), http.MethodGet, "/test", nil, nil, maxAPIResponse); err == nil {
		t.Fatal("GitHub API accepted a response larger than its configured maximum")
	}
}

func TestNewGitHubAPIRejectsHTTPBaseURL(t *testing.T) {
	if _, err := NewGitHubAPI("app-token", expectedRepository, "http://api.github.com"); err == nil {
		t.Fatal("NewGitHubAPI() accepted an HTTP URL for authenticated API requests")
	}
}

func testGitHubAPI(t *testing.T, response string, inspect func(*http.Request)) *GitHubAPI {
	t.Helper()
	api, err := NewGitHubAPI("", "orang-gaboets/octostate-control", "https://api.github.com")
	if err != nil {
		t.Fatal(err)
	}
	api.client = &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if inspect != nil {
			inspect(r)
		}
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     make(http.Header),
			Body:       io.NopCloser(strings.NewReader(response)),
			Request:    r,
		}, nil
	})}
	return api
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

const testSHA = "cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc"

func TestEventMarkerMatchesExistingPythonEncoding(t *testing.T) {
	marker, err := eventMarker(testPREvent())
	if err != nil {
		t.Fatal(err)
	}
	if marker != "c45e5c63edf5ce2aeffe676acb72259c7d2b790fe73739cbc99bc8f6a027e537" {
		t.Fatalf("eventMarker() = %q, want existing marker c45e5c63edf5ce2aeffe676acb72259c7d2b790fe73739cbc99bc8f6a027e537", marker)
	}
}

func TestWaitForFreshStatusIgnoresOlderEventStatus(t *testing.T) {
	event := testPREvent()
	olderEvent := testPREvent()
	olderEvent.PullRequest.UpdatedAt = "2026-12-12T08:40:00Z"
	olderMarker, err := eventMarker(olderEvent)
	if err != nil {
		t.Fatal(err)
	}

	state, err := WaitForFreshStatus(context.Background(), event, func(context.Context) ([]CommitStatus, error) {
		return []CommitStatus{statusFor("success", olderMarker)}, nil
	}, currentTestStatusRun, 2*time.Millisecond, time.Millisecond)
	if err != nil {
		t.Fatal(err)
	}
	if state != "" {
		t.Fatalf("WaitForFreshStatus() = %q, want timeout", state)
	}
}

func TestWaitForFreshStatusWaitsForCurrentEventFinalStatus(t *testing.T) {
	event := testPREvent()
	marker, err := eventMarker(event)
	if err != nil {
		t.Fatal(err)
	}
	calls := 0
	state, err := WaitForFreshStatus(context.Background(), event, func(context.Context) ([]CommitStatus, error) {
		calls++
		if calls == 1 {
			return []CommitStatus{statusFor("pending", marker)}, nil
		}
		return []CommitStatus{statusFor("success", marker)}, nil
	}, currentTestStatusRun, time.Second, time.Millisecond)
	if err != nil {
		t.Fatal(err)
	}
	if state != "success" || calls != 2 {
		t.Fatalf("WaitForFreshStatus() = (%q, %d fetches), want (success, 2 fetches)", state, calls)
	}
}

func TestWaitForFreshStatusRejectsSuccessFromPriorTrustedRunAttempt(t *testing.T) {
	event := testPREvent()
	marker, err := eventMarker(event)
	if err != nil {
		t.Fatal(err)
	}
	var attempts []string
	state, err := WaitForFreshStatus(context.Background(), event, func(context.Context) ([]CommitStatus, error) {
		return []CommitStatus{statusForAttempt("success", marker, "1")}, nil
	}, func(_ context.Context, _ PullRequestEvent, runID, attempt string) bool {
		attempts = append(attempts, attempt)
		return runID == "123" && attempt == "2"
	}, 2*time.Millisecond, time.Millisecond)
	if err != nil {
		t.Fatal(err)
	}
	if state != "" || len(attempts) == 0 {
		t.Fatalf("WaitForFreshStatus() = (%q, attempts %v), want timeout after rejecting old attempt", state, attempts)
	}
}

func TestStatusRunIdentityRequiresAnHTTPSCurrentAttemptLink(t *testing.T) {
	marker, err := eventMarker(testPREvent())
	if err != nil {
		t.Fatal(err)
	}
	valid := statusFor("success", marker)
	if runID, attempt, ok := statusRunIdentity(valid, marker); !ok || runID != "123" || attempt != "1" {
		t.Fatalf("statusRunIdentity() = (%q, %q, %t), want (123, 1, true)", runID, attempt, ok)
	}
	tests := map[string]string{
		"http URL":               strings.Replace(valid.TargetURL, "https://", "http://", 1),
		"wrong path":             strings.Replace(valid.TargetURL, "/actions/runs/123", "/actions/runs/not-a-run", 1),
		"missing attempt":        strings.Replace(valid.TargetURL, "octostate_attempt=1&", "", 1),
		"duplicate attempt":      valid.TargetURL + "&octostate_attempt=1",
		"wrong event marker":     strings.Replace(valid.TargetURL, marker, strings.Repeat("0", 64), 1),
		"duplicate event marker": valid.TargetURL + "&octostate_event=" + marker,
		"target URL user info":   strings.Replace(valid.TargetURL, "https://github.com", "https://user@github.com", 1),
	}
	for name, targetURL := range tests {
		t.Run(name, func(t *testing.T) {
			status := valid
			status.TargetURL = targetURL
			if _, _, ok := statusRunIdentity(status, marker); ok {
				t.Fatal("statusRunIdentity() accepted an invalid status link")
			}
		})
	}
}

func TestWaitForFreshStatusReturnsFailureImmediately(t *testing.T) {
	event := testPREvent()
	marker, err := eventMarker(event)
	if err != nil {
		t.Fatal(err)
	}
	state, err := WaitForFreshStatus(context.Background(), event, func(context.Context) ([]CommitStatus, error) {
		return []CommitStatus{statusFor("failure", marker)}, nil
	}, currentTestStatusRun, time.Second, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if state != "failure" {
		t.Fatalf("WaitForFreshStatus() = %q, want failure", state)
	}
}

func testPREvent() PullRequestEvent {
	return PullRequestEvent{
		Action: "edited",
		PullRequest: PullRequestEventData{
			Number:    12,
			UpdatedAt: "2026-12-12T08:50:28Z",
			Base:      EventRef{SHA: strings.Repeat("a", 64)},
			Head:      EventRef{SHA: strings.Repeat("b", 64)},
		},
	}
}

func statusFor(state, marker string) CommitStatus {
	return statusForAttempt(state, marker, "1")
}

func statusForAttempt(state, marker, attempt string) CommitStatus {
	return CommitStatus{
		Context:   "Octostate / configuration gate",
		State:     state,
		TargetURL: "https://github.com/orang-gaboets/octostate-control/actions/runs/123?octostate_attempt=" + attempt + "&octostate_event=" + marker,
	}
}

func currentTestStatusRun(_ context.Context, _ PullRequestEvent, runID, attempt string) bool {
	return runID == "123" && attempt == "1"
}

func TestCurrentTrustedRunAttemptRequiresMatchingCurrentTrustedWorkflow(t *testing.T) {
	event := testPREvent()
	event.Repository.FullName = expectedRepository
	response := map[string]any{
		"id":          123,
		"path":        ".github/workflows/validate.yml@refs/heads/main",
		"event":       "pull_request_target",
		"run_attempt": 2,
		"pull_requests": []any{map[string]any{
			"number": event.PullRequest.Number,
			"base":   event.PullRequest.Base,
			"head":   event.PullRequest.Head,
		}},
	}
	encoded, err := json.Marshal(response)
	if err != nil {
		t.Fatal(err)
	}
	api := testGitHubAPI(t, string(encoded), func(request *http.Request) {
		if request.URL.Path != "/repos/"+expectedRepository+"/actions/runs/123" {
			t.Errorf("workflow run request path = %q", request.URL.Path)
		}
		if request.Header.Get("Authorization") != "" {
			t.Errorf("public workflow run lookup sent authorization")
		}
	})
	if !currentTrustedRunAttempt(context.Background(), api, event, "123", "2") {
		t.Fatal("currentTrustedRunAttempt() rejected the matching trusted run attempt")
	}
	for name, change := range map[string]func(map[string]any){
		"stale attempt":      func(run map[string]any) { run["run_attempt"] = 1 },
		"untrusted workflow": func(run map[string]any) { run["path"] = ".github/workflows/test-control-repository.yml" },
		"wrong event":        func(run map[string]any) { run["event"] = "pull_request" },
		"wrong PR":           func(run map[string]any) { run["pull_requests"] = []any{} },
	} {
		t.Run(name, func(t *testing.T) {
			variant := map[string]any{}
			for key, value := range response {
				variant[key] = value
			}
			change(variant)
			data, err := json.Marshal(variant)
			if err != nil {
				t.Fatal(err)
			}
			api := testGitHubAPI(t, string(data), nil)
			if currentTrustedRunAttempt(context.Background(), api, event, "123", "2") {
				t.Fatal("currentTrustedRunAttempt() accepted an untrusted or stale run")
			}
		})
	}
}
