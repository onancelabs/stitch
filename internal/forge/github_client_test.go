package forge

import (
	"net/url"
	"testing"
)

const (
	pullsPath   = "/repos/o/r/pulls"
	commentPath = "/repos/o/r/issues/comments/"
)

var openPRsForFeat = url.Values{"head": {"o:feat"}, "state": {"open"}}

func TestEnsurePRReturnsTheKnownPR(t *testing.T) {
	c, stub := newStubbedClient(t, map[string]string{
		"GET " + pullsPath + "/7": prJSON(7, "open", false, false, "parent", ""),
	})

	got, err := c.EnsurePR("feat", "main", "Title", "Body", true, 7)

	if err != nil {
		t.Fatal(err)
	}
	want := PRInfo{Num: 7, URL: "https://github.com/o/r/pull/7", State: "open", Base: "parent"}
	if got != want {
		t.Errorf("EnsurePR = %+v, want %+v", got, want)
	}
	stub.expectRequests(t, stubRequest{Method: "GET", Path: pullsPath + "/7"})
}

func TestEnsurePRFindsAnOpenPRByHeadWhenTheKnownOneClosed(t *testing.T) {
	c, stub := newStubbedClient(t, map[string]string{
		"GET " + pullsPath + "/7": prJSON(7, "closed", false, false, "main", ""),
		"GET " + pullsPath:        "[" + prJSON(8, "open", true, false, "parent", "") + "]",
	})

	got, err := c.EnsurePR("feat", "main", "Title", "Body", true, 7)

	if err != nil {
		t.Fatal(err)
	}
	want := PRInfo{Num: 8, URL: "https://github.com/o/r/pull/8", State: "draft", Base: "parent"}
	if got != want {
		t.Errorf("EnsurePR = %+v, want %+v", got, want)
	}
	stub.expectRequests(t,
		stubRequest{Method: "GET", Path: pullsPath + "/7"},
		stubRequest{Method: "GET", Path: pullsPath, Query: openPRsForFeat},
	)
}

func TestEnsurePRCreatesADraftOnTheGivenBase(t *testing.T) {
	c, stub := newStubbedClient(t, map[string]string{
		"GET " + pullsPath:  "[]",
		"POST " + pullsPath: prJSON(9, "open", true, false, "parent", "Body"),
	})

	got, err := c.EnsurePR("feat", "parent", "Title", "Body", true, 0)

	if err != nil {
		t.Fatal(err)
	}
	want := PRInfo{Num: 9, URL: "https://github.com/o/r/pull/9", State: "draft", Base: "parent", Created: true}
	if got != want {
		t.Errorf("EnsurePR = %+v, want %+v", got, want)
	}
	stub.expectRequests(t,
		stubRequest{Method: "GET", Path: pullsPath, Query: openPRsForFeat},
		stubRequest{Method: "POST", Path: pullsPath, Body: map[string]any{
			"title": "Title", "head": "feat", "base": "parent", "body": "Body", "draft": true,
		}},
	)
}

func TestEditPRSendsOnlyTheFieldsSet(t *testing.T) {
	c, stub := newStubbedClient(t, map[string]string{
		"PATCH " + pullsPath + "/7": prJSON(7, "open", false, false, "main", ""),
	})

	if err := c.EditPR(7, PREdit{Title: "New title"}); err != nil {
		t.Fatal(err)
	}
	if err := c.EditPR(7, PREdit{Base: "parent"}); err != nil {
		t.Fatal(err)
	}

	stub.expectRequests(t,
		stubRequest{Method: "PATCH", Path: pullsPath + "/7", Body: map[string]any{"title": "New title"}},
		stubRequest{Method: "PATCH", Path: pullsPath + "/7", Body: map[string]any{"base": "parent"}},
	)
}

func TestFindOpenPRFiltersByOwnerAndBranch(t *testing.T) {
	c, stub := newStubbedClient(t, map[string]string{
		"GET " + pullsPath: "[" + prJSON(8, "open", false, false, "parent", "") + "]",
	})

	num, base, err := c.FindOpenPR("feat")

	if err != nil || num != 8 || base != "parent" {
		t.Errorf("FindOpenPR = (%d, %q, %v), want (8, \"parent\", nil)", num, base, err)
	}
	stub.expectRequests(t, stubRequest{Method: "GET", Path: pullsPath, Query: openPRsForFeat})
}

func TestFindOpenPRReturnsZeroWhenThereIsNone(t *testing.T) {
	c, _ := newStubbedClient(t, map[string]string{"GET " + pullsPath: "[]"})

	num, base, err := c.FindOpenPR("feat")

	if err != nil || num != 0 || base != "" {
		t.Errorf("FindOpenPR = (%d, %q, %v), want (0, \"\", nil)", num, base, err)
	}
}

func TestUpsertStackCommentEditsTheKnownComment(t *testing.T) {
	c, stub := newStubbedClient(t, map[string]string{
		"PATCH " + commentPath + "55": `{"id":55,"body":"new map"}`,
	})

	id, err := c.UpsertStackComment(7, 55, "new map")

	if err != nil || id != 55 {
		t.Errorf("UpsertStackComment = (%d, %v), want (55, nil)", id, err)
	}
	stub.expectRequests(t, stubRequest{Method: "PATCH", Path: commentPath + "55", Body: map[string]any{"body": "new map"}})
}

func TestUpsertStackCommentAdoptsAMarkedComment(t *testing.T) {
	c, stub := newStubbedClient(t, map[string]string{
		"GET /repos/o/r/issues/7/comments": `[{"id":60,"body":"LGTM"},{"id":61,"body":"` + stackMarkerStart + `\nold map"}]`,
		"PATCH " + commentPath + "61":      `{"id":61,"body":"new map"}`,
	})

	id, err := c.UpsertStackComment(7, 55, "new map")

	if err != nil || id != 61 {
		t.Errorf("UpsertStackComment = (%d, %v), want (61, nil)", id, err)
	}
	stub.expectRequests(t,
		stubRequest{Method: "PATCH", Path: commentPath + "55", Body: map[string]any{"body": "new map"}},
		stubRequest{Method: "GET", Path: "/repos/o/r/issues/7/comments"},
		stubRequest{Method: "PATCH", Path: commentPath + "61", Body: map[string]any{"body": "new map"}},
	)
}

func TestUpsertStackCommentCreatesOneWhenNoneIsMarked(t *testing.T) {
	c, stub := newStubbedClient(t, map[string]string{
		"GET /repos/o/r/issues/7/comments":  `[{"id":60,"body":"LGTM"}]`,
		"POST /repos/o/r/issues/7/comments": `{"id":70,"body":"new map"}`,
	})

	id, err := c.UpsertStackComment(7, 0, "new map")

	if err != nil || id != 70 {
		t.Errorf("UpsertStackComment = (%d, %v), want (70, nil)", id, err)
	}
	stub.expectRequests(t,
		stubRequest{Method: "GET", Path: "/repos/o/r/issues/7/comments"},
		stubRequest{Method: "POST", Path: "/repos/o/r/issues/7/comments", Body: map[string]any{"body": "new map"}},
	)
}

func TestStripStackBodyRemovesTheLegacyBlock(t *testing.T) {
	body := "Intro.\n\n" + stackMarkerStart + "\nold map\n" + stackMarkerEnd
	c, stub := newStubbedClient(t, map[string]string{
		"GET " + pullsPath + "/7":   prJSON(7, "open", false, false, "main", body),
		"PATCH " + pullsPath + "/7": prJSON(7, "open", false, false, "main", "Intro."),
	})

	if err := c.StripStackBody(7); err != nil {
		t.Fatal(err)
	}

	stub.expectRequests(t,
		stubRequest{Method: "GET", Path: pullsPath + "/7"},
		stubRequest{Method: "PATCH", Path: pullsPath + "/7", Body: map[string]any{"body": "Intro."}},
	)
}

func TestStripStackBodyLeavesAPlainDescriptionAlone(t *testing.T) {
	c, stub := newStubbedClient(t, map[string]string{
		"GET " + pullsPath + "/7": prJSON(7, "open", false, false, "main", "Written by hand."),
	})

	if err := c.StripStackBody(7); err != nil {
		t.Fatal(err)
	}

	stub.expectRequests(t, stubRequest{Method: "GET", Path: pullsPath + "/7"})
}

func TestPRState(t *testing.T) {
	cases := []struct {
		name          string
		state         string
		draft, merged bool
		want          string
	}{
		{"merged", "closed", false, true, "merged"},
		{"closed", "closed", false, false, "closed"},
		{"draft", "open", true, false, "draft"},
		{"open", "open", false, false, "open"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c, stub := newStubbedClient(t, map[string]string{
				"GET " + pullsPath + "/7": prJSON(7, tc.state, tc.draft, tc.merged, "main", ""),
			})

			got, err := c.PRState(7)

			if err != nil || got != tc.want {
				t.Errorf("PRState = (%q, %v), want (%q, nil)", got, err, tc.want)
			}
			stub.expectRequests(t, stubRequest{Method: "GET", Path: pullsPath + "/7"})
		})
	}
}

func TestMergePRSendsTheMethodAndExpectedHead(t *testing.T) {
	c, stub := newStubbedClient(t, map[string]string{
		"PUT " + pullsPath + "/7/merge": `{"sha":"abc123","merged":true,"message":"Pull Request successfully merged"}`,
	})

	if err := c.MergePR(7, "squash", "deadbeef"); err != nil {
		t.Fatal(err)
	}

	stub.expectRequests(t, stubRequest{
		Method: "PUT",
		Path:   pullsPath + "/7/merge",
		Body:   map[string]any{"merge_method": "squash", "sha": "deadbeef"},
	})
}

func TestMergePRReportsARefusedMerge(t *testing.T) {
	c, _ := newStubbedClient(t, map[string]string{})

	if err := c.MergePR(7, "merge", "deadbeef"); err == nil {
		t.Fatal("MergePR succeeded against a host that refused it")
	}
}
