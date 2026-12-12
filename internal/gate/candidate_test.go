package gate

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"reflect"
	"strconv"
	"strings"
	"testing"
)

var (
	testBaseSHA      = strings.Repeat("a", 64)
	testHeadSHA      = strings.Repeat("b", 64)
	testMergeSHA     = strings.Repeat("c", 64)
	testBaseTreeSHA  = strings.Repeat("f", 64)
	testMergeTreeSHA = strings.Repeat("1", 64)
	testOldBlobSHA   = strings.Repeat("d", 64)
	testNewBlobSHA   = strings.Repeat("e", 64)
)

func TestResolveCandidateClassifiesConfigChanges(t *testing.T) {
	tests := []struct {
		name       string
		baseTree   GitTree
		mergeTree  GitTree
		changed    bool
		configBlob string
	}{
		{"both absent", testConfigTree(""), testConfigTree(""), false, ""},
		{"unchanged", testConfigTree(testOldBlobSHA), testConfigTree(testOldBlobSHA), false, testOldBlobSHA},
		{"added", testConfigTree(""), testConfigTree(testNewBlobSHA), true, testNewBlobSHA},
		{"modified", testConfigTree(testOldBlobSHA), testConfigTree(testNewBlobSHA), true, testNewBlobSHA},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			candidate, err := ResolveCandidate(
				testCandidateEvent(),
				testCurrentPR(),
				testMergeCommit(),
				test.baseTree,
				test.mergeTree,
				testBaseSHA,
				expectedRepository,
			)
			if err != nil {
				t.Fatalf("ResolveCandidate() error = %v", err)
			}
			if candidate.ConfigChanged != test.changed || candidate.ConfigBlobSHA != test.configBlob {
				t.Fatalf("ResolveCandidate() = %#v, want changed=%t blob=%q", candidate, test.changed, test.configBlob)
			}
			if candidate != (Candidate{BaseSHA: testBaseSHA, HeadSHA: testHeadSHA, StatusSHA: testMergeSHA, ConfigBlobSHA: test.configBlob, ConfigChanged: test.changed}) {
				t.Fatalf("ResolveCandidate() = %#v, unexpected candidate", candidate)
			}
		})
	}
}

func TestResolveCandidateRejectsUnsupportedOrStaleInputs(t *testing.T) {
	tests := []struct {
		name   string
		change func(*PullRequestEvent, *PullRequestSnapshot, *GitCommit, *GitTree, *GitTree, *string, *string)
	}{
		{"deleted config", func(_ *PullRequestEvent, _ *PullRequestSnapshot, _ *GitCommit, base, merge *GitTree, _, _ *string) {
			*base = testConfigTree(testOldBlobSHA)
			*merge = testConfigTree("")
		}},
		{"symlink config", func(_ *PullRequestEvent, _ *PullRequestSnapshot, _ *GitCommit, _, merge *GitTree, _, _ *string) {
			*merge = testEntryTree(testTreeEntry(testNewBlobSHA, "120000", "blob", nil))
		}},
		{"executable config", func(_ *PullRequestEvent, _ *PullRequestSnapshot, _ *GitCommit, _, merge *GitTree, _, _ *string) {
			*merge = testEntryTree(testTreeEntry(testNewBlobSHA, "100755", "blob", nil))
		}},
		{"tree instead of blob", func(_ *PullRequestEvent, _ *PullRequestSnapshot, _ *GitCommit, _, merge *GitTree, _, _ *string) {
			*merge = testEntryTree(testTreeEntry(testNewBlobSHA, "100644", "tree", nil))
		}},
		{"duplicate config path", func(_ *PullRequestEvent, _ *PullRequestSnapshot, _ *GitCommit, _, merge *GitTree, _, _ *string) {
			entry := testTreeEntry(testNewBlobSHA, "100644", "blob", nil)
			*merge = GitTree{Truncated: boolPointer(false), Tree: []TreeEntry{entry, entry}}
		}},
		{"truncated tree", func(_ *PullRequestEvent, _ *PullRequestSnapshot, _ *GitCommit, _, merge *GitTree, _, _ *string) {
			*merge = testConfigTree(testNewBlobSHA)
			*merge.Truncated = true
		}},
		{"missing truncation flag", func(_ *PullRequestEvent, _ *PullRequestSnapshot, _ *GitCommit, _, merge *GitTree, _, _ *string) {
			*merge = testConfigTree(testNewBlobSHA)
			merge.Truncated = nil
		}},
		{"missing tree entries", func(_ *PullRequestEvent, _ *PullRequestSnapshot, _ *GitCommit, _, merge *GitTree, _, _ *string) {
			*merge = GitTree{Truncated: boolPointer(false)}
		}},
		{"malformed blob SHA", func(_ *PullRequestEvent, _ *PullRequestSnapshot, _ *GitCommit, _, merge *GitTree, _, _ *string) {
			*merge = testConfigTree("not-a-sha")
		}},
		{"oversized config", func(_ *PullRequestEvent, _ *PullRequestSnapshot, _ *GitCommit, _, merge *GitTree, _, _ *string) {
			size := int64(maxConfigBytes + 1)
			*merge = testEntryTree(testTreeEntry(testNewBlobSHA, "100644", "blob", &size))
		}},
		{"negative config size", func(_ *PullRequestEvent, _ *PullRequestSnapshot, _ *GitCommit, _, merge *GitTree, _, _ *string) {
			size := int64(-1)
			*merge = testEntryTree(testTreeEntry(testNewBlobSHA, "100644", "blob", &size))
		}},
		{"stale base SHA", func(event *PullRequestEvent, _ *PullRequestSnapshot, _ *GitCommit, _, _ *GitTree, _, _ *string) {
			event.PullRequest.Base.SHA = strings.Repeat("9", 64)
		}},
		{"stale updated_at", func(event *PullRequestEvent, _ *PullRequestSnapshot, _ *GitCommit, _, _ *GitTree, _, _ *string) {
			event.PullRequest.UpdatedAt = "2026-12-12T07:50:28Z"
		}},
		{"stale head SHA", func(event *PullRequestEvent, _ *PullRequestSnapshot, _ *GitCommit, _, _ *GitTree, _, _ *string) {
			event.PullRequest.Head.SHA = strings.Repeat("9", 64)
		}},
		{"workflow from old base", func(_ *PullRequestEvent, _ *PullRequestSnapshot, _ *GitCommit, _, _ *GitTree, workflowSHA, _ *string) {
			*workflowSHA = strings.Repeat("9", 64)
		}},
		{"wrong target branch", func(event *PullRequestEvent, current *PullRequestSnapshot, _ *GitCommit, _, _ *GitTree, _, _ *string) {
			event.PullRequest.Base.Ref = "release"
			current.Base.Ref = "release"
		}},
		{"wrong event repository", func(event *PullRequestEvent, _ *PullRequestSnapshot, _ *GitCommit, _, _ *GitTree, _, _ *string) {
			event.Repository.FullName = "another-org/control"
		}},
		{"wrong configured repository", func(_ *PullRequestEvent, _ *PullRequestSnapshot, _ *GitCommit, _, _ *GitTree, _, repository *string) {
			*repository = "another-org/control"
		}},
		{"closed pull request", func(_ *PullRequestEvent, current *PullRequestSnapshot, _ *GitCommit, _, _ *GitTree, _, _ *string) {
			current.State = "closed"
		}},
		{"wrong pull request number", func(event *PullRequestEvent, current *PullRequestSnapshot, _ *GitCommit, _, _ *GitTree, _, _ *string) {
			current.Number = event.PullRequest.Number + 1
		}},
		{"wrong merge SHA", func(_ *PullRequestEvent, current *PullRequestSnapshot, _ *GitCommit, _, _ *GitTree, _, _ *string) {
			current.MergeCommitSHA = strings.Repeat("9", 64)
		}},
		{"wrong merge parents", func(_ *PullRequestEvent, _ *PullRequestSnapshot, commit *GitCommit, _, _ *GitTree, _, _ *string) {
			commit.Parents[1].SHA = strings.Repeat("9", 64)
		}},
		{"wrong parent count", func(_ *PullRequestEvent, _ *PullRequestSnapshot, commit *GitCommit, _, _ *GitTree, _, _ *string) {
			commit.Parents = commit.Parents[:1]
		}},
		{"invalid revision SHA", func(_ *PullRequestEvent, current *PullRequestSnapshot, _ *GitCommit, _, _ *GitTree, _, _ *string) {
			current.Head.SHA = "invalid"
		}},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			event := testCandidateEvent()
			current := testCurrentPR()
			commit := testMergeCommit()
			baseTree := testConfigTree("")
			mergeTree := testConfigTree("")
			workflowSHA := testBaseSHA
			repository := expectedRepository
			test.change(&event, &current, &commit, &baseTree, &mergeTree, &workflowSHA, &repository)
			if _, err := ResolveCandidate(event, current, commit, baseTree, mergeTree, workflowSHA, repository); err == nil {
				t.Fatal("ResolveCandidate() succeeded for unsupported or stale input")
			}
		})
	}
}

func TestResolveCandidateRejectsMalformedTreeEntrySize(t *testing.T) {
	size := int64(1)
	tree := testEntryTree(testTreeEntry(testNewBlobSHA, "100644", "blob", &size))
	tree.Tree[0].Size = json.RawMessage("true")
	if _, err := ResolveCandidate(testCandidateEvent(), testCurrentPR(), testMergeCommit(), testConfigTree(""), tree, testBaseSHA, expectedRepository); err == nil {
		t.Fatal("ResolveCandidate() accepted a malformed tree entry size")
	}
}

func TestGitHubCurrentCandidateLooksUpTreesByTreeSHA(t *testing.T) {
	event := testCandidateEvent()
	responses := []string{
		jsonString(t, testCurrentPR()),
		jsonString(t, GitCommit{SHA: testBaseSHA, Tree: GitTreeRef{SHA: testBaseTreeSHA}}),
		jsonString(t, testMergeCommit()),
		jsonString(t, testConfigTree(testOldBlobSHA)),
		jsonString(t, testConfigTree(testNewBlobSHA)),
	}
	var requests []string
	api := testGitHubAPI(t, "", nil)
	api.client = &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		requestPath := r.URL.Path
		if r.URL.RawQuery != "" {
			requestPath += "?" + r.URL.RawQuery
		}
		requests = append(requests, requestPath)
		if len(responses) == 0 {
			t.Fatalf("unexpected GitHub request: %s", r.URL.String())
		}
		body := responses[0]
		responses = responses[1:]
		return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
	})}

	candidate, err := api.CurrentCandidate(context.Background(), event, testBaseSHA)
	if err != nil {
		t.Fatalf("CurrentCandidate() error = %v", err)
	}
	want := Candidate{BaseSHA: testBaseSHA, HeadSHA: testHeadSHA, StatusSHA: testMergeSHA, ConfigBlobSHA: testNewBlobSHA, ConfigChanged: true}
	if candidate != want {
		t.Fatalf("CurrentCandidate() = %#v, want %#v", candidate, want)
	}
	wantRequests := []string{
		"/repos/orang-gaboets/octostate-control/pulls/12",
		"/repos/orang-gaboets/octostate-control/git/commits/" + testBaseSHA,
		"/repos/orang-gaboets/octostate-control/git/commits/" + testMergeSHA,
		"/repos/orang-gaboets/octostate-control/git/trees/" + testBaseTreeSHA + "?recursive=1",
		"/repos/orang-gaboets/octostate-control/git/trees/" + testMergeTreeSHA + "?recursive=1",
	}
	if !reflect.DeepEqual(requests, wantRequests) {
		t.Fatalf("GitHub requests = %#v, want %#v", requests, wantRequests)
	}
}

func TestGitHubCurrentCandidateFailsClosedWithoutCommitTreeSHA(t *testing.T) {
	responses := []string{
		jsonString(t, testCurrentPR()),
		jsonString(t, GitCommit{SHA: testBaseSHA}),
	}
	var calls int
	api := testGitHubAPI(t, "", nil)
	api.client = &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		calls++
		body := responses[0]
		responses = responses[1:]
		return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
	})}
	if _, err := api.CurrentCandidate(context.Background(), testCandidateEvent(), testBaseSHA); err == nil {
		t.Fatal("CurrentCandidate() accepted a commit without a tree SHA")
	}
	if calls != 2 {
		t.Fatalf("CurrentCandidate() made %d requests, want 2", calls)
	}
}

func TestGitHubCurrentCandidateRejectsMalformedTreeResponse(t *testing.T) {
	responses := []string{
		jsonString(t, testCurrentPR()),
		jsonString(t, GitCommit{SHA: testBaseSHA, Tree: GitTreeRef{SHA: testBaseTreeSHA}}),
		jsonString(t, testMergeCommit()),
		`{"truncated":false,"tree":{}}`,
	}
	api := testGitHubAPI(t, "", nil)
	var calls int
	api.client = &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		calls++
		if len(responses) == 0 {
			t.Fatalf("unexpected GitHub request: %s", r.URL.String())
		}
		body := responses[0]
		responses = responses[1:]
		return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
	})}
	if _, err := api.CurrentCandidate(context.Background(), testCandidateEvent(), testBaseSHA); err == nil {
		t.Fatal("CurrentCandidate() accepted a malformed Git tree response")
	}
	if calls != 4 {
		t.Fatalf("CurrentCandidate() made %d requests, want to stop at malformed base tree after 4 requests", calls)
	}
}

func TestGitHubConfigBytesDecodesOnlyBoundedBase64Blobs(t *testing.T) {
	content := []byte("organization: orang-gaboets\n")
	response := jsonString(t, GitBlob{Encoding: "base64", Content: base64.StdEncoding.EncodeToString(content)})
	api := testGitHubAPI(t, response, func(request *http.Request) {
		if request.URL.Path != "/repos/"+expectedRepository+"/git/blobs/"+testNewBlobSHA {
			t.Errorf("config blob request path = %q", request.URL.Path)
		}
	})
	got, err := api.ConfigBytes(context.Background(), testNewBlobSHA)
	if err != nil {
		t.Fatalf("ConfigBytes() error = %v", err)
	}
	if string(got) != string(content) {
		t.Fatalf("ConfigBytes() = %q, want %q", got, content)
	}

	for name, malformed := range map[string]string{
		"unsupported encoding": `{"encoding":"utf-8","content":"organization"}`,
		"invalid base64":       `{"encoding":"base64","content":"%%"}`,
	} {
		t.Run(name, func(t *testing.T) {
			api := testGitHubAPI(t, malformed, nil)
			if _, err := api.ConfigBytes(context.Background(), testNewBlobSHA); err == nil {
				t.Fatal("ConfigBytes() accepted unsupported or malformed content")
			}
		})
	}
}

func TestDecodeConfigBlobEnforcesTheExactOctostateSizeLimit(t *testing.T) {
	content := bytes.Repeat([]byte("x"), maxConfigBytes)
	decoded, err := decodeConfigBlob(GitBlob{Encoding: "base64", Content: base64.StdEncoding.EncodeToString(content)})
	if err != nil {
		t.Fatalf("decodeConfigBlob() rejected a %d-byte config: %v", maxConfigBytes, err)
	}
	if len(decoded) != maxConfigBytes {
		t.Fatalf("decoded config size = %d, want %d", len(decoded), maxConfigBytes)
	}
	overLimit := append(content, 'x')
	if _, err := decodeConfigBlob(GitBlob{Encoding: "base64", Content: base64.StdEncoding.EncodeToString(overLimit)}); err == nil {
		t.Fatalf("decodeConfigBlob() accepted config larger than %d bytes", maxConfigBytes)
	}
}

func TestConfigTreeAllowsTheExactOctostateSizeLimit(t *testing.T) {
	size := int64(maxConfigBytes)
	tree := testEntryTree(testTreeEntry(testNewBlobSHA, "100644", "blob", &size))
	if _, err := configBlobSHA(tree); err != nil {
		t.Fatalf("configBlobSHA() rejected a config at the %d-byte limit: %v", maxConfigBytes, err)
	}
}

func testCandidateEvent() PullRequestEvent {
	event := testPREvent()
	event.Action = "synchronize"
	event.Repository = EventRepository{FullName: expectedRepository}
	event.PullRequest.Base = EventRef{Ref: "main", SHA: testBaseSHA}
	event.PullRequest.Head = EventRef{SHA: testHeadSHA}
	return event
}

func testCurrentPR() PullRequestSnapshot {
	return PullRequestSnapshot{
		Number:         12,
		State:          "open",
		UpdatedAt:      "2026-12-12T08:50:28Z",
		Base:           PullRequestBranch{Ref: "main", SHA: testBaseSHA},
		Head:           PullRequestBranch{SHA: testHeadSHA},
		MergeCommitSHA: testMergeSHA,
	}
}

func testMergeCommit() GitCommit {
	return GitCommit{
		SHA:  testMergeSHA,
		Tree: GitTreeRef{SHA: testMergeTreeSHA},
		Parents: []GitCommitParent{
			{SHA: testBaseSHA},
			{SHA: testHeadSHA},
		},
	}
}

func testConfigTree(blobSHA string) GitTree {
	if blobSHA == "" {
		return GitTree{Truncated: boolPointer(false), Tree: []TreeEntry{}}
	}
	return testEntryTree(testTreeEntry(blobSHA, "100644", "blob", nil))
}

func testEntryTree(entry TreeEntry) GitTree {
	return GitTree{Truncated: boolPointer(false), Tree: []TreeEntry{entry}}
}

func testTreeEntry(blobSHA, mode, entryType string, size *int64) TreeEntry {
	entry := TreeEntry{Path: "config/organization.yaml", Mode: mode, Type: entryType, SHA: blobSHA}
	if size != nil {
		entry.Size = json.RawMessage(strconv.FormatInt(*size, 10))
	}
	return entry
}

func boolPointer(value bool) *bool {
	return &value
}

func jsonString(t *testing.T, value any) string {
	t.Helper()
	data, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}
