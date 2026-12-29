package forge

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"testing"

	"github.com/google/go-github/v66/github"
)

func TestListOpenPRsFollowsPagesAndSkipsForks(t *testing.T) {
	pages := map[string]string{
		"": `[
			{"number": 1, "draft": true, "head": {"ref": "b1", "repo": {"id": 7}}, "base": {"ref": "main", "repo": {"id": 7}}},
			{"number": 2, "head": {"ref": "b2", "repo": {"id": 99}}, "base": {"ref": "b1", "repo": {"id": 7}}}
		]`,
		"2": `[
			{"number": 3, "head": {"ref": "b3", "repo": {"id": 7}}, "base": {"ref": "b1", "repo": {"id": 7}}},
			{"number": 4, "head": {"ref": "gone", "repo": null}, "base": {"ref": "main", "repo": {"id": 7}}}
		]`,
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		page := r.URL.Query().Get("page")
		if page == "" {
			w.Header().Set("Link", fmt.Sprintf(`<http://%s/repos/o/r/pulls?page=2>; rel="next"`, r.Host))
		}
		fmt.Fprint(w, pages[page])
	}))
	defer srv.Close()

	gh := github.NewClient(nil)
	gh.BaseURL, _ = url.Parse(srv.URL + "/")
	c := &Client{gh: gh, Owner: "o", Repo: "r"}

	got, err := c.ListOpenPRs()
	if err != nil {
		t.Fatal(err)
	}

	want := []OpenPR{{Num: 1, Head: "b1", Base: "main", Draft: true}, {Num: 3, Head: "b3", Base: "b1"}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("ListOpenPRs = %+v, want %+v", got, want)
	}
}
