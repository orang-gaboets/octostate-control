package gate

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strconv"
)

const maxConfigBytes = 16 << 20

type Candidate struct {
	BaseSHA       string
	HeadSHA       string
	StatusSHA     string
	ConfigBlobSHA string
	ConfigChanged bool
}

type PullRequestBranch struct {
	Ref string `json:"ref"`
	SHA string `json:"sha"`
}

type PullRequestSnapshot struct {
	Number         int               `json:"number"`
	State          string            `json:"state"`
	UpdatedAt      string            `json:"updated_at"`
	Base           PullRequestBranch `json:"base"`
	Head           PullRequestBranch `json:"head"`
	MergeCommitSHA string            `json:"merge_commit_sha"`
}

type GitTreeRef struct {
	SHA string `json:"sha"`
}

type GitCommitParent struct {
	SHA string `json:"sha"`
}

type GitCommit struct {
	SHA     string            `json:"sha"`
	Tree    GitTreeRef        `json:"tree"`
	Parents []GitCommitParent `json:"parents"`
}

type TreeEntry struct {
	Path string          `json:"path"`
	Mode string          `json:"mode"`
	Type string          `json:"type"`
	SHA  string          `json:"sha"`
	Size json.RawMessage `json:"size"`
}

type GitTree struct {
	Truncated *bool       `json:"truncated"`
	Tree      []TreeEntry `json:"tree"`
}

func (api *GitHubAPI) CurrentCandidate(ctx context.Context, event PullRequestEvent, workflowSHA string) (Candidate, error) {
	if api == nil || api.repository != expectedRepository || !supportedPREvent(event.Action) ||
		event.Repository.FullName != api.repository || event.PullRequest.Number <= 0 {
		return Candidate{}, errors.New("unsupported pull request event")
	}
	prefix := fmt.Sprintf("/repos/%s", api.repository)
	var currentPR PullRequestSnapshot
	if err := api.getJSON(ctx, fmt.Sprintf("%s/pulls/%d", prefix, event.PullRequest.Number), nil, &currentPR); err != nil {
		return Candidate{}, err
	}
	if !shaPattern.MatchString(currentPR.Base.SHA) || !shaPattern.MatchString(currentPR.MergeCommitSHA) {
		return Candidate{}, errors.New("pull request revision is unavailable")
	}
	var baseCommit, mergeCommit GitCommit
	if err := api.getJSON(ctx, fmt.Sprintf("%s/git/commits/%s", prefix, currentPR.Base.SHA), nil, &baseCommit); err != nil {
		return Candidate{}, err
	}
	if baseCommit.SHA != currentPR.Base.SHA || !shaPattern.MatchString(baseCommit.Tree.SHA) {
		return Candidate{}, errors.New("pull request base tree revision is unavailable")
	}
	if err := api.getJSON(ctx, fmt.Sprintf("%s/git/commits/%s", prefix, currentPR.MergeCommitSHA), nil, &mergeCommit); err != nil {
		return Candidate{}, err
	}
	if !shaPattern.MatchString(mergeCommit.SHA) || !shaPattern.MatchString(mergeCommit.Tree.SHA) {
		return Candidate{}, errors.New("pull request tree revision is unavailable")
	}
	query := url.Values{"recursive": {"1"}}
	var baseTree, mergeTree GitTree
	if err := api.getJSON(ctx, fmt.Sprintf("%s/git/trees/%s", prefix, baseCommit.Tree.SHA), query, &baseTree); err != nil {
		return Candidate{}, err
	}
	if err := api.getJSON(ctx, fmt.Sprintf("%s/git/trees/%s", prefix, mergeCommit.Tree.SHA), query, &mergeTree); err != nil {
		return Candidate{}, err
	}
	return ResolveCandidate(event, currentPR, mergeCommit, baseTree, mergeTree, workflowSHA, api.repository)
}

func ResolveCandidate(
	event PullRequestEvent,
	currentPR PullRequestSnapshot,
	mergeCommit GitCommit,
	baseTree GitTree,
	mergeTree GitTree,
	workflowSHA string,
	repository string,
) (Candidate, error) {
	if !supportedPREvent(event.Action) || repository != expectedRepository {
		return Candidate{}, errors.New("unsupported pull request event")
	}
	if event.Repository.FullName != repository {
		return Candidate{}, errors.New("event repository does not match workflow repository")
	}
	if event.PullRequest.Number <= 0 || event.PullRequest.Number != currentPR.Number || currentPR.State != "open" {
		return Candidate{}, errors.New("pull request is no longer current and open")
	}
	if event.PullRequest.UpdatedAt == "" || currentPR.UpdatedAt != event.PullRequest.UpdatedAt {
		return Candidate{}, errors.New("pull request event is stale")
	}
	if event.PullRequest.Base.Ref != "main" || currentPR.Base.Ref != "main" {
		return Candidate{}, errors.New("pull request does not target main")
	}
	baseSHA, headSHA, mergeSHA := currentPR.Base.SHA, currentPR.Head.SHA, currentPR.MergeCommitSHA
	if !shaPattern.MatchString(baseSHA) || !shaPattern.MatchString(headSHA) || !shaPattern.MatchString(mergeSHA) || !shaPattern.MatchString(workflowSHA) {
		return Candidate{}, errors.New("pull request revision is unavailable")
	}
	if event.PullRequest.Base.SHA != baseSHA || event.PullRequest.Head.SHA != headSHA {
		return Candidate{}, errors.New("pull request event is stale")
	}
	if workflowSHA != baseSHA {
		return Candidate{}, errors.New("workflow source is not the current target revision")
	}
	if mergeCommit.SHA != mergeSHA || len(mergeCommit.Parents) != 2 ||
		mergeCommit.Parents[0].SHA != baseSHA || mergeCommit.Parents[1].SHA != headSHA {
		return Candidate{}, errors.New("test merge commit does not match the current pull request")
	}

	baseBlobSHA, err := configBlobSHA(baseTree)
	if err != nil {
		return Candidate{}, err
	}
	mergeBlobSHA, err := configBlobSHA(mergeTree)
	if err != nil {
		return Candidate{}, err
	}
	if baseBlobSHA != "" && mergeBlobSHA == "" {
		return Candidate{}, errors.New("removing desired-state configuration is unsupported")
	}
	return Candidate{
		BaseSHA:       baseSHA,
		HeadSHA:       headSHA,
		StatusSHA:     mergeSHA,
		ConfigBlobSHA: mergeBlobSHA,
		ConfigChanged: baseBlobSHA != mergeBlobSHA,
	}, nil
}

func configBlobSHA(tree GitTree) (string, error) {
	if tree.Truncated == nil || *tree.Truncated || tree.Tree == nil {
		return "", errors.New("Git tree is truncated or malformed")
	}
	var config *TreeEntry
	for i := range tree.Tree {
		if tree.Tree[i].Path != "config/organization.yaml" {
			continue
		}
		if config != nil {
			return "", errors.New("Git tree contains duplicate configuration paths")
		}
		config = &tree.Tree[i]
	}
	if config == nil {
		return "", nil
	}
	if config.Type != "blob" || config.Mode != "100644" || !shaPattern.MatchString(config.SHA) {
		return "", errors.New("configuration must be a regular file with a valid blob SHA")
	}
	sizeValue := bytes.TrimSpace(config.Size)
	if len(sizeValue) > 0 && !bytes.Equal(sizeValue, []byte("null")) {
		size, err := strconv.ParseInt(string(sizeValue), 10, 64)
		if err != nil || size < 0 {
			return "", errors.New("configuration size is malformed")
		}
		if size > maxConfigBytes {
			return "", errors.New("configuration exceeds the supported size")
		}
	}
	return config.SHA, nil
}

func supportedPREvent(action string) bool {
	switch action {
	case "opened", "synchronize", "reopened", "edited":
		return true
	default:
		return false
	}
}
