package gate

import (
	"bytes"
	"context"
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
    "target_url": "https://github.com/orang-gaboets/octostate-control/actions/runs/123?octostate_event=%s",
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
	}, 2*time.Millisecond, time.Millisecond)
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
	}, time.Second, time.Millisecond)
	if err != nil {
		t.Fatal(err)
	}
	if state != "success" || calls != 2 {
		t.Fatalf("WaitForFreshStatus() = (%q, %d fetches), want (success, 2 fetches)", state, calls)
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
	}, time.Second, time.Second)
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
	return CommitStatus{
		Context:   "Octostate / configuration gate",
		State:     state,
		TargetURL: "https://github.com/orang-gaboets/octostate-control/actions/runs/123?octostate_event=" + marker,
	}
}
