package forge

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strconv"
	"sync"
	"testing"

	"github.com/google/go-github/v66/github"
)

// stubRequest is one API call the Client made, with its JSON body decoded.
type stubRequest struct {
	Method string
	Path   string
	Query  url.Values
	Body   map[string]any
}

// githubStub is an httptest GitHub API. It answers "METHOD /path" with the
// JSON in replies (status 200), anything else with GitHub's 404.
type githubStub struct {
	replies map[string]string

	mu       sync.Mutex
	requests []stubRequest
}

// newStubbedClient returns a Client for repo o/r whose API calls go to a stub
// serving replies.
func newStubbedClient(t *testing.T, replies map[string]string) (*Client, *githubStub) {
	t.Helper()
	stub := &githubStub{replies: replies}
	srv := httptest.NewServer(stub)
	t.Cleanup(srv.Close)

	gh := github.NewClient(nil)
	base, err := url.Parse(srv.URL + "/")
	if err != nil {
		t.Fatal(err)
	}
	gh.BaseURL = base

	return &Client{gh: gh, Owner: "o", Repo: "r"}, stub
}

func (s *githubStub) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.record(r)

	w.Header().Set("Content-Type", "application/json")
	reply, ok := s.replies[r.Method+" "+r.URL.Path]
	if !ok {
		w.WriteHeader(http.StatusNotFound)
		reply = `{"message":"Not Found","documentation_url":"https://docs.github.com/rest"}`
	}
	_, _ = io.WriteString(w, reply)
}

func (s *githubStub) record(r *http.Request) {
	req := stubRequest{Method: r.Method, Path: r.URL.Path}
	if r.URL.RawQuery != "" {
		req.Query = r.URL.Query()
	}
	if raw, _ := io.ReadAll(r.Body); len(raw) > 0 {
		_ = json.Unmarshal(raw, &req.Body)
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	s.requests = append(s.requests, req)
}

// expectRequests fails the test unless the Client made exactly want, in order.
func (s *githubStub) expectRequests(t *testing.T, want ...stubRequest) {
	t.Helper()
	s.mu.Lock()
	defer s.mu.Unlock()
	if !reflect.DeepEqual(s.requests, want) {
		t.Errorf("requests sent:\n%s\nwant:\n%s", dumpRequests(s.requests), dumpRequests(want))
	}
}

func dumpRequests(reqs []stubRequest) string {
	out, _ := json.MarshalIndent(reqs, "", "  ")
	return string(out)
}

// prJSON is a pull request as the GitHub API returns it, trimmed to the
// fields the Client reads.
func prJSON(num int, state string, draft, merged bool, base, body string) string {
	out, _ := json.Marshal(map[string]any{
		"number":   num,
		"state":    state,
		"draft":    draft,
		"merged":   merged,
		"html_url": "https://github.com/o/r/pull/" + strconv.Itoa(num),
		"body":     body,
		"head":     map[string]any{"ref": "feat", "label": "o:feat"},
		"base":     map[string]any{"ref": base, "label": "o:" + base},
	})
	return string(out)
}
