package cli

import (
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"testing"
)

func TestLogJSON(t *testing.T) {
	fk := withFakeGitHub(t)
	writeFile(t, "f1.txt", "1\n")
	runSt(t, "create", "-a", "-m", "c1", "b1")
	writeFile(t, "f2.txt", "2\n")
	runSt(t, "create", "-a", "-m", "c2", "b2")
	runSt(t, "submit", "--no-open")
	mustGit(t, "checkout", "-q", "b1")
	writeFile(t, "f1.txt", "1-more\n")
	mustGit(t, "commit", "-qam", "c1-more")
	mustGit(t, "checkout", "-q", "main")
	writeFile(t, "a.txt", "a\n")
	runSt(t, "create", "-a", "-m", "ca", "a1")
	mustGit(t, "checkout", "-q", "main")
	wt := filepath.Join(t.TempDir(), "wt")
	mustGit(t, "worktree", "add", "-q", wt, "a1")
	mustGit(t, "checkout", "-q", "b2")
	fk.stateErrs[101] = errors.New("boom")

	entries := logJSON(t, "log", "--json", "--remote")
	if len(entries) != 2 || entries[0].Branch != "b2" || entries[1].Branch != "b1" {
		t.Fatalf("want the current stack top-down [b2 b1], got %+v", entries)
	}
	b2, b1 := entries[0], entries[1]
	wantB2 := logEntry{Branch: "b2", Parent: "b1", StackBase: "b1", PR: 102, PRState: "open", Current: true, NeedsRestack: true, OnRemote: true, Pushed: true}
	if b2 != wantB2 {
		t.Errorf("b2 = %+v, want %+v", b2, wantB2)
	}
	wantB1 := logEntry{Branch: "b1", Parent: "main", StackBase: "b1", PR: 101, PRState: "draft", OnRemote: true}
	if b1 != wantB1 {
		t.Errorf("b1 = %+v, want %+v", b1, wantB1)
	}

	all := logJSON(t, "log", "--json", "--all")
	var a1 *logEntry
	for i := range all {
		if all[i].Branch == "a1" {
			a1 = &all[i]
		}
	}
	if len(all) != 3 || a1 == nil {
		t.Fatalf("--all should list every tracked branch, got %+v", all)
	}
	if a1.OnRemote || a1.Pushed || a1.PR != 0 || !strings.HasSuffix(a1.Worktree, "wt") {
		t.Errorf("a1 is unpushed, has no PR and is checked out in wt, got %+v", *a1)
	}
}

// logJSON runs st and decodes its stdout, which must be nothing but JSON.
func logJSON(t *testing.T, args ...string) []logEntry {
	t.Helper()
	out := stOut(t, args...)
	var entries []logEntry
	if err := json.Unmarshal([]byte(out), &entries); err != nil {
		t.Fatalf("stdout is not JSON: %v\n%s", err, out)
	}
	return entries
}
