package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/onancelabs/stitch/internal/gitx"
	"github.com/onancelabs/stitch/internal/stack"
)

// submitThreeBranchStack builds b1 <- b2 <- b3 on main and opens PRs 101-103.
func submitThreeBranchStack(t *testing.T) *fakeForge {
	t.Helper()
	fk := withFakeGitHub(t)
	for i, b := range []string{"b1", "b2", "b3"} {
		writeFile(t, b+".txt", b+"\n")
		runSt(t, "create", "-a", "-m", "c"+string(rune('1'+i)), b)
	}
	runSt(t, "submit", "--no-open")
	return fk
}

func TestTrackFromPRsRebuildsStackInFreshClone(t *testing.T) {
	fk := submitThreeBranchStack(t)
	fk.byHead["someone-else"], fk.bases[200] = 200, "main"
	cloneOrigin(t)
	mustGit(t, "checkout", "-q", "b2")

	runSt(t, "track", "--from-prs")

	want := map[string]struct {
		parent string
		pr     int
	}{"b1": {"main", 101}, "b2": {"b1", 102}, "b3": {"b2", 103}}
	for b, w := range want {
		m, err := stack.ReadMeta(b)
		if err != nil {
			t.Fatalf("%s should be tracked: %v", b, err)
		}
		if m.Parent != w.parent || m.PR != w.pr {
			t.Errorf("%s: got parent %q PR %d, want %q %d", b, m.Parent, m.PR, w.parent, w.pr)
		}
		if tip := mustGit(t, "rev-parse", w.parent); m.ParentRev != tip {
			t.Errorf("%s: parentRev %s, want %s's tip %s", b, m.ParentRev, w.parent, tip)
		}
	}
	if stack.IsTracked("someone-else") {
		t.Error("a PR on trunk outside the stack must not be tracked")
	}

	before := mustGit(t, "rev-parse", "b1", "b2", "b3")
	runSt(t, "restack")
	if after := mustGit(t, "rev-parse", "b1", "b2", "b3"); after != before {
		t.Errorf("restack after --from-prs should be a no-op:\nbefore %s\nafter  %s", before, after)
	}
}

// cloneOrigin pushes main, clones origin into a new directory and moves into it.
func cloneOrigin(t *testing.T) {
	t.Helper()
	mustGit(t, "push", "-q", "origin", "main")
	bare := mustGit(t, "remote", "get-url", "origin")
	clone := filepath.Join(t.TempDir(), "clone")
	mustGit(t, "clone", "-q", "-b", "main", bare, clone)
	if err := os.Chdir(clone); err != nil {
		t.Fatal(err)
	}
	mustGit(t, "config", "user.email", "t@example.com")
	mustGit(t, "config", "user.name", "Test")
}

func TestTrackFromPRsKeepsParentRevOfTrackedBranch(t *testing.T) {
	submitThreeBranchStack(t)
	m, _ := stack.ReadMeta("b2")
	m.ParentRev = mustGit(t, "rev-parse", "main")
	if err := stack.WriteMeta("b2", m); err != nil {
		t.Fatal(err)
	}

	runSt(t, "track", "--from-prs")

	got, _ := stack.ReadMeta("b2")
	if got.ParentRev != m.ParentRev || got.PR != 102 {
		t.Errorf("b2 is already tracked on b1, so its parentRev should stay %s, got %+v", m.ParentRev, got)
	}
}

func TestTrackFromPRsErrorsWithoutPRs(t *testing.T) {
	withFakeGitHub(t)
	mustGit(t, "checkout", "-q", "-b", "feat")

	err := execStitch("track", "--from-prs")
	if err == nil || !strings.Contains(err.Error(), "no open PR") {
		t.Fatalf("want a no-open-PR error, got %v", err)
	}
	if gitx.OK("rev-parse", "--verify", "--quiet", "refs/stitch/feat") {
		t.Error("nothing should be tracked")
	}
}

func TestTrackFromPRsRefusesParentFlag(t *testing.T) {
	withFakeGitHub(t)
	mustGit(t, "checkout", "-q", "-b", "feat")

	if err := execStitch("track", "--from-prs", "-p", "main"); err == nil {
		t.Error("--from-prs with -p should be refused")
	}
}
