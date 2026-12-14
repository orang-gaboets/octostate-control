package gate

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"
)

func verifyPreflightInstallation(ctx context.Context, getenv func(string) string, client *http.Client, now time.Time) error {
	if getenv == nil || client == nil {
		return errors.New("preflight installation validation failed")
	}
	clientID := getenv("OCTOSTATE_PREFLIGHT_APP_CLIENT_ID")
	privateKey := getenv("OCTOSTATE_PREFLIGHT_APP_PRIVATE_KEY")
	installationID := getenv("OCTOSTATE_PREFLIGHT_INSTALLATION_ID")
	if clientID == "" || !positiveDigits(installationID) {
		return errors.New("preflight installation validation failed")
	}
	apiURL := strings.TrimRight(getenv("GITHUB_API_URL"), "/")
	if apiURL == "" {
		apiURL = "https://api.github.com"
	}
	base, err := parseHTTPSAPIBaseURL(apiURL)
	if err != nil {
		return errors.New("preflight installation validation failed")
	}
	token, err := CreateAppJWT(clientID, privateKey, now)
	if err != nil {
		return errors.New("preflight installation validation failed")
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(base.String(), "/")+"/app/installations/"+installationID, nil)
	if err != nil {
		return errors.New("preflight installation validation failed")
	}
	request.Header.Set("Accept", "application/vnd.github+json")
	request.Header.Set("Authorization", "Bearer "+token)
	request.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	response, err := noRedirectGitHubClient(client).Do(request)
	if err != nil {
		return errors.New("preflight installation validation failed")
	}
	defer response.Body.Close()
	if response.StatusCode < http.StatusOK || response.StatusCode >= http.StatusMultipleChoices {
		return errors.New("preflight installation validation failed")
	}
	data, err := io.ReadAll(io.LimitReader(response.Body, maxAPIResponse+1))
	if err != nil || int64(len(data)) > maxAPIResponse {
		return errors.New("preflight installation validation failed")
	}
	var installation struct {
		Account struct {
			Login string `json:"login"`
		} `json:"account"`
		TargetType          string          `json:"target_type"`
		RepositorySelection string          `json:"repository_selection"`
		SuspendedAt         json.RawMessage `json:"suspended_at"`
	}
	if err := json.Unmarshal(data, &installation); err != nil {
		return errors.New("preflight installation validation failed")
	}
	suspendedAt := strings.TrimSpace(string(installation.SuspendedAt))
	// GitHub's installation response uses an explicit null for an active installation.
	// Treat an omitted or malformed field as unverifiable and fail closed.
	if installation.TargetType != "Organization" || !strings.EqualFold(installation.Account.Login, "orang-gaboets") ||
		installation.RepositorySelection != "all" || suspendedAt != "null" {
		return errors.New("preflight installation validation failed")
	}
	return nil
}

func positiveDigits(value string) bool {
	if value == "" {
		return false
	}
	positive := false
	for _, char := range value {
		if char < '0' || char > '9' {
			return false
		}
		positive = positive || char != '0'
	}
	return positive
}
