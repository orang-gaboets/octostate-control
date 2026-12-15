package gate

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
)

const (
	expectedRepository = "orang-gaboets/octostate-control"
	apiTimeout         = 30 * time.Second
	maxAPIResponse     = 24 << 20
	maxStatusResponse  = 4 << 20
)

var shaPattern = regexp.MustCompile(`^(?:[0-9a-f]{40}|[0-9a-f]{64})$`)

type GitHubAPI struct {
	baseURL    string
	repository string
	token      string
	client     *http.Client
}

func NewGitHubAPI(token, repository, baseURL string) (*GitHubAPI, error) {
	if repository != expectedRepository {
		return nil, errors.New("unexpected repository")
	}
	if baseURL == "" {
		baseURL = "https://api.github.com"
	}
	if _, err := parseHTTPSAPIBaseURL(baseURL); err != nil {
		return nil, errors.New("invalid GitHub API URL")
	}
	return &GitHubAPI{
		baseURL:    strings.TrimRight(baseURL, "/"),
		repository: repository,
		token:      token,
		client:     noRedirectGitHubClient(&http.Client{Timeout: apiTimeout}),
	}, nil
}

func parseHTTPSAPIBaseURL(value string) (*url.URL, error) {
	parsed, err := url.Parse(value)
	if err != nil || parsed.Scheme != "https" || parsed.Host == "" || parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" {
		return nil, errors.New("invalid GitHub API URL")
	}
	return parsed, nil
}

// noRedirectGitHubClient prevents credentials from being forwarded to redirect targets.
func noRedirectGitHubClient(client *http.Client) *http.Client {
	if client == nil {
		return nil
	}
	secureClient := *client
	secureClient.CheckRedirect = func(_ *http.Request, _ []*http.Request) error {
		return http.ErrUseLastResponse
	}
	return &secureClient
}

func (api *GitHubAPI) Request(
	ctx context.Context,
	method string,
	path string,
	query url.Values,
	body any,
	responseLimit int64,
) ([]byte, error) {
	if api == nil || !strings.HasPrefix(path, "/") || responseLimit < 1 {
		return nil, errors.New("invalid GitHub API request")
	}
	target := api.baseURL + path
	if len(query) > 0 {
		target += "?" + query.Encode()
	}

	var requestBody io.Reader
	if body != nil {
		encoded, err := json.Marshal(body)
		if err != nil {
			return nil, errors.New("invalid GitHub API request")
		}
		requestBody = bytes.NewReader(encoded)
	}
	request, err := http.NewRequestWithContext(ctx, method, target, requestBody)
	if err != nil {
		return nil, errors.New("invalid GitHub API request")
	}
	request.Header.Set("Accept", "application/vnd.github+json")
	request.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	if body != nil {
		request.Header.Set("Content-Type", "application/json")
	}
	if api.token != "" {
		request.Header.Set("Authorization", "Bearer "+api.token)
	}

	response, err := api.client.Do(request)
	if err != nil {
		return nil, errors.New("GitHub API request failed")
	}
	defer response.Body.Close()
	if response.StatusCode < http.StatusOK || response.StatusCode >= http.StatusMultipleChoices {
		return nil, errors.New("GitHub API request failed")
	}
	data, err := io.ReadAll(io.LimitReader(response.Body, responseLimit+1))
	if err != nil || int64(len(data)) > responseLimit {
		return nil, errors.New("GitHub API response is invalid")
	}
	return data, nil
}

func (api *GitHubAPI) getJSON(ctx context.Context, path string, query url.Values, response any) error {
	data, err := api.Request(ctx, http.MethodGet, path, query, nil, maxAPIResponse)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(data, response); err != nil {
		return errors.New("GitHub API response is invalid")
	}
	return nil
}

type GitBlob struct {
	Encoding string `json:"encoding"`
	Content  string `json:"content"`
}

func (api *GitHubAPI) ConfigBytes(ctx context.Context, blobSHA string) ([]byte, error) {
	if !shaPattern.MatchString(blobSHA) {
		return nil, errors.New("invalid configuration blob SHA")
	}
	var blob GitBlob
	if err := api.getJSON(ctx, fmt.Sprintf("/repos/%s/git/blobs/%s", api.repository, blobSHA), nil, &blob); err != nil {
		return nil, err
	}
	return decodeConfigBlob(blob)
}

func decodeConfigBlob(blob GitBlob) ([]byte, error) {
	if blob.Encoding != "base64" {
		return nil, errors.New("configuration blob encoding is unsupported")
	}
	encoded := strings.Join(strings.Fields(blob.Content), "")
	if len(encoded) > ((maxConfigBytes+2)/3)*4 {
		return nil, errors.New("configuration exceeds the supported size")
	}
	content, err := base64.StdEncoding.Strict().DecodeString(encoded)
	if err != nil || len(content) > maxConfigBytes {
		return nil, errors.New("configuration blob is malformed")
	}
	return content, nil
}

func FetchStatuses(ctx context.Context, apiURL, repository, sha string) ([]CommitStatus, error) {
	api, err := NewGitHubAPI("", repository, apiURL)
	if err != nil {
		return nil, err
	}
	api.client.Timeout = statusRequestTimeout
	return api.fetchStatuses(ctx, sha)
}

func (api *GitHubAPI) fetchStatuses(ctx context.Context, sha string) ([]CommitStatus, error) {
	if !shaPattern.MatchString(sha) {
		return nil, errors.New("invalid commit SHA")
	}
	query := url.Values{"per_page": {"100"}}
	data, err := api.Request(
		ctx,
		http.MethodGet,
		fmt.Sprintf("/repos/%s/commits/%s/statuses", api.repository, sha),
		query,
		nil,
		maxStatusResponse,
	)
	if err != nil {
		return nil, err
	}
	var statuses []CommitStatus
	if err := json.Unmarshal(data, &statuses); err != nil || statuses == nil {
		return nil, errors.New("GitHub status response is invalid")
	}
	return statuses, nil
}
