package gate

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const (
	statusContext        = "Octostate / configuration gate"
	statusWaitTimeout    = 6 * time.Minute
	statusPollInterval   = 30 * time.Second
	statusRequestTimeout = 10 * time.Second
)

type CommitStatus struct {
	Context   string `json:"context"`
	State     string `json:"state"`
	TargetURL string `json:"target_url"`
}

type EventRef struct {
	Ref string `json:"ref"`
	SHA string `json:"sha"`
}

type PullRequestEventData struct {
	Number         int      `json:"number"`
	UpdatedAt      string   `json:"updated_at"`
	Base           EventRef `json:"base"`
	Head           EventRef `json:"head"`
	MergeCommitSHA string   `json:"merge_commit_sha"`
}

type PullRequestEvent struct {
	Action      string               `json:"action"`
	Repository  EventRepository      `json:"repository"`
	PullRequest PullRequestEventData `json:"pull_request"`
}

type EventRepository struct {
	FullName string `json:"full_name"`
}

type workflowRunPullRequest struct {
	Number int      `json:"number"`
	Base   EventRef `json:"base"`
	Head   EventRef `json:"head"`
}

type workflowRunSnapshot struct {
	ID           int64                    `json:"id"`
	Path         string                   `json:"path"`
	Event        string                   `json:"event"`
	RunAttempt   int                      `json:"run_attempt"`
	PullRequests []workflowRunPullRequest `json:"pull_requests"`
}

func currentTrustedRunAttempt(ctx context.Context, api *GitHubAPI, event PullRequestEvent, runID, attempt string) bool {
	if api == nil || api.repository != expectedRepository || event.Repository.FullName != expectedRepository || event.PullRequest.Number <= 0 ||
		!positiveDigits(runID) || !positiveDigits(attempt) {
		return false
	}
	var run workflowRunSnapshot
	path := "/repos/" + expectedRepository + "/actions/runs/" + runID
	// This repository is public, so authenticate neither the status read nor the run identity check.
	if err := api.getJSON(ctx, path, nil, &run); err != nil {
		return false
	}
	workflowPath, _, _ := strings.Cut(run.Path, "@")
	if strconv.FormatInt(run.ID, 10) != runID || run.Event != "pull_request_target" ||
		workflowPath != ".github/workflows/validate.yml" || strconv.Itoa(run.RunAttempt) != attempt {
		return false
	}
	for _, pr := range run.PullRequests {
		if pr.Number == event.PullRequest.Number && pr.Base.SHA == event.PullRequest.Base.SHA &&
			pr.Head.SHA == event.PullRequest.Head.SHA {
			return true
		}
	}
	return false
}

func eventMarker(event PullRequestEvent) (string, error) {
	if event.Action != "opened" && event.Action != "synchronize" && event.Action != "reopened" && event.Action != "edited" {
		return "", errors.New("unsupported pull request event")
	}
	pr := event.PullRequest
	if pr.Number <= 0 || pr.UpdatedAt == "" || !shaPattern.MatchString(pr.Base.SHA) || !shaPattern.MatchString(pr.Head.SHA) {
		return "", errors.New("malformed pull request event")
	}
	identity := map[string]any{
		"action":     event.Action,
		"number":     pr.Number,
		"updated_at": pr.UpdatedAt,
		"base_sha":   pr.Base.SHA,
		"head_sha":   pr.Head.SHA,
	}
	serialized, err := json.Marshal(identity)
	if err != nil {
		return "", errors.New("malformed pull request event")
	}
	digest := sha256.Sum256(serialized)
	return hex.EncodeToString(digest[:]), nil
}

func freshStatusState(statuses []CommitStatus, marker string) (string, bool) {
	for _, status := range statuses {
		if status.Context != statusContext {
			continue
		}
		target, err := url.Parse(status.TargetURL)
		if err != nil {
			continue
		}
		markers, ok := target.Query()["octostate_event"]
		if !ok || len(markers) != 1 || markers[0] != marker {
			continue
		}
		switch status.State {
		case "pending", "success", "failure", "error":
			return status.State, true
		default:
			return "failure", true
		}
	}
	return "", false
}

func statusRunIdentity(status CommitStatus, marker string) (string, string, bool) {
	target, err := url.Parse(status.TargetURL)
	if err != nil || target.Scheme != "https" || target.Host == "" || target.User != nil {
		return "", "", false
	}
	pathPrefix := "/" + expectedRepository + "/actions/runs/"
	if !strings.HasPrefix(target.Path, pathPrefix) {
		return "", "", false
	}
	runID := strings.TrimPrefix(target.Path, pathPrefix)
	query := target.Query()
	markers, hasMarker := query["octostate_event"]
	attempts, hasAttempt := query["octostate_attempt"]
	if !positiveDigits(runID) || !hasMarker || len(markers) != 1 || markers[0] != marker ||
		!hasAttempt || len(attempts) != 1 || !positiveDigits(attempts[0]) {
		return "", "", false
	}
	return runID, attempts[0], true
}

func WaitForFreshStatus(
	ctx context.Context,
	event PullRequestEvent,
	fetch func(context.Context) ([]CommitStatus, error),
	verifyRun func(context.Context, PullRequestEvent, string, string) bool,
	timeout time.Duration,
	pollInterval time.Duration,
) (string, error) {
	marker, err := eventMarker(event)
	if err != nil {
		return "", err
	}
	if fetch == nil || verifyRun == nil || timeout <= 0 || pollInterval <= 0 {
		return "", errors.New("invalid status wait configuration")
	}
	deadline := time.Now().Add(timeout)
	for {
		statuses, fetchErr := fetch(ctx)
		if fetchErr == nil {
			state, found := freshStatusState(statuses, marker)
			if found && state != "pending" {
				for _, status := range statuses {
					if status.Context != statusContext || status.State == "pending" {
						continue
					}
					runID, attempt, valid := statusRunIdentity(status, marker)
					if !valid || !verifyRun(ctx, event, runID, attempt) {
						continue
					}
					if status.State == "success" {
						return "success", nil
					}
					return "failure", nil
				}
			}
		}
		remaining := time.Until(deadline)
		if remaining <= 0 {
			return "", nil
		}
		delay := min(pollInterval, remaining)
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			if !timer.Stop() {
				<-timer.C
			}
			return "", ctx.Err()
		case <-timer.C:
		}
	}
}

func WaitForGateStatus(ctx context.Context) error {
	if os.Getenv("GITHUB_EVENT_NAME") != "pull_request" || os.Getenv("GITHUB_REPOSITORY") != expectedRepository {
		return errors.New("unexpected workflow event")
	}
	sha := os.Getenv("GITHUB_SHA")
	if !shaPattern.MatchString(sha) {
		return errors.New("pull request merge revision is unavailable")
	}
	eventPath := os.Getenv("GITHUB_EVENT_PATH")
	if eventPath == "" {
		return errors.New("pull request event is unavailable")
	}
	data, err := os.ReadFile(filepath.Clean(eventPath))
	if err != nil {
		return errors.New("pull request event is unavailable")
	}
	var event PullRequestEvent
	if json.Unmarshal(data, &event) != nil {
		return errors.New("pull request event is malformed")
	}
	apiURL := strings.TrimRight(os.Getenv("GITHUB_API_URL"), "/")
	if apiURL == "" {
		apiURL = "https://api.github.com"
	}
	api, err := NewGitHubAPI("", expectedRepository, apiURL)
	if err != nil {
		return errors.New("trusted gate status API is unavailable")
	}
	api.client.Timeout = statusRequestTimeout
	state, err := WaitForFreshStatus(ctx, event, func(ctx context.Context) ([]CommitStatus, error) {
		return api.fetchStatuses(ctx, sha)
	}, func(ctx context.Context, event PullRequestEvent, runID, attempt string) bool {
		return currentTrustedRunAttempt(ctx, api, event, runID, attempt)
	}, statusWaitTimeout, statusPollInterval)
	if err != nil || state != "success" {
		return errors.New("trusted gate status did not pass for this pull request event")
	}
	return nil
}
