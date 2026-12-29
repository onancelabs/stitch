package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	keyring "github.com/zalando/go-keyring"

	"github.com/onancelabs/stitch/internal/gitx"
	"github.com/onancelabs/stitch/internal/stack"
)

// withFakeGitHub gives the test repo a bare origin and a fake code host.
func withFakeGitHub(t *testing.T) *fakeForge {
	t.Helper()
	keyring.MockInit()
	t.Setenv("GITHUB_TOKEN", "test-token")
	setupRepoWithOrigin(t)
	return installFakeForge(t)
}

func advanceMain(t *testing.T, file string) {
	t.Helper()
	mustGit(t, "checkout", "-q", "main")
	writeFile(t, file, "trunk\n")
	mustGit(t, "add", "-A")
	mustGit(t, "commit", "-qm", "trunk-advance")
}

func TestSyncAllRestacksBranchCheckedOutInAnotherWorktree(t *testing.T) {
	setupRepo(t)
	writeFile(t, "a.txt", "a\n")
	runSt(t, "create", "-a", "-m", "ca", "a1")
	advanceMain(t, "trunk.txt")
	wt := filepath.Join(t.TempDir(), "wt")
	mustGit(t, "worktree", "add", "-q", wt, "a1")

	runSt(t, "sync", "--no-fetch", "--all")

	g, _ := stack.BuildGraph()
	if g.NeedsRestack("a1") {
		t.Error("a1 should be restacked inside its worktree")
	}
	if !gitx.IsCleanIn(wt) {
		t.Error("the other worktree should be left clean, not mid-rebase")
	}
	if out := mustGit(t, "-C", wt, "ls-files", "trunk.txt"); out != "trunk.txt" {
		t.Error("the other worktree's checkout should show the restacked branch")
	}
}

func TestSyncAllSkipsDirtyWorktreeWithoutPausing(t *testing.T) {
	setupRepo(t)
	writeFile(t, "a.txt", "a\n")
	runSt(t, "create", "-a", "-m", "ca", "a1")
	advanceMain(t, "trunk.txt")
	wt := filepath.Join(t.TempDir(), "wt")
	mustGit(t, "worktree", "add", "-q", wt, "a1")
	writeFile(t, filepath.Join(wt, "a.txt"), "uncommitted\n")

	var err error
	out := captureStdout(t, func() { err = execStitch("sync", "--no-fetch", "--all") })

	if err != nil {
		t.Fatalf("a failure in another stack must not fail sync: %v", err)
	}
	if s, _ := stack.LoadState(); s != nil {
		t.Error("sync must not leave a paused restack for another stack")
	}
	if !strings.Contains(out, "uncommitted changes") || !strings.Contains(out, "a1") {
		t.Errorf("the skipped branch should be reported, got:\n%s", out)
	}
}

func TestRestackFailureOutsideConflictDropsThePlan(t *testing.T) {
	setupRepo(t)
	writeFile(t, "a.txt", "a\n")
	runSt(t, "create", "-a", "-m", "ca", "a1")
	writeFile(t, "a2.txt", "a\n")
	runSt(t, "create", "-a", "-m", "ca2", "a2")
	advanceMain(t, "trunk.txt")
	wt := filepath.Join(t.TempDir(), "wt")
	mustGit(t, "worktree", "add", "-q", wt, "a2")
	writeFile(t, filepath.Join(wt, "a2.txt"), "uncommitted\n")
	mustGit(t, "checkout", "-q", "a1")

	if err := execStitch("restack"); err == nil {
		t.Fatal("restack should fail when a branch's worktree is dirty")
	}
	if s, _ := stack.LoadState(); s != nil {
		t.Error("a non-conflict failure must not leave a paused restack")
	}
	if cur, _ := gitx.CurrentBranch(); cur != "a1" {
		t.Errorf("should return to a1, got %q", cur)
	}
}

func TestSyncFastForwardsTrunkCheckedOutInAnotherWorktree(t *testing.T) {
	setupRepoWithOrigin(t)
	mustGit(t, "push", "-q", "origin", "main")
	mustGit(t, "checkout", "-q", "-b", "elsewhere")
	writeFile(t, "new.txt", "new\n")
	mustGit(t, "add", "-A")
	mustGit(t, "commit", "-qm", "upstream work")
	mustGit(t, "push", "-q", "origin", "elsewhere:main")
	wt := filepath.Join(t.TempDir(), "main-wt")
	mustGit(t, "worktree", "add", "-q", wt, "main")

	runSt(t, "sync", "--no-fetch")

	if mustGit(t, "rev-parse", "main") != mustGit(t, "rev-parse", "origin/main") {
		t.Error("main should be fast-forwarded to origin/main")
	}
	if !gitx.IsCleanIn(wt) {
		t.Errorf("the worktree with main checked out should be updated, not left with phantom changes:\n%s",
			mustGit(t, "-C", wt, "status", "--porcelain"))
	}
}

func TestSyncFastForwardsNonTrunkStackBase(t *testing.T) {
	setupRepoWithOrigin(t)
	mustGit(t, "checkout", "-q", "-b", "next")
	mustGit(t, "push", "-q", "origin", "next")
	writeFile(t, "f1.txt", "1\n")
	runSt(t, "create", "-a", "-m", "c1", "b1")

	// Someone merges into next on the remote, and local next stays behind.
	mustGit(t, "checkout", "-q", "-b", "tmp", "next")
	writeFile(t, "merged.txt", "m\n")
	mustGit(t, "add", "-A")
	mustGit(t, "commit", "-qm", "merged into next")
	mustGit(t, "push", "-q", "origin", "tmp:next")
	mustGit(t, "checkout", "-q", "b1")
	mustGit(t, "branch", "-D", "tmp")

	runSt(t, "sync", "--no-fetch")

	if mustGit(t, "rev-parse", "next") != mustGit(t, "rev-parse", "origin/next") {
		t.Error("the stack's base next should be fast-forwarded")
	}
	if n := mustGit(t, "rev-list", "--count", "origin/next..b1"); n != "1" {
		t.Errorf("b1 should sit on the latest next with its one commit, got %s", n)
	}
}

func TestDeletedParentHandsChildrenToGrandparent(t *testing.T) {
	setupRepo(t)
	writeFile(t, "f1.txt", "1\n")
	runSt(t, "create", "-a", "-m", "c1", "b1")
	writeFile(t, "f2.txt", "2\n")
	runSt(t, "create", "-a", "-m", "c2", "b2")
	squashIntoMain(t, "b1")
	mustGit(t, "branch", "-D", "b1")
	mustGit(t, "checkout", "-q", "b2")

	runSt(t, "restack")

	m, _ := stack.ReadMeta("b2")
	if m.Parent != "main" {
		t.Errorf("b2 should be re-parented to main, got %q", m.Parent)
	}
	if n := mustGit(t, "rev-list", "--count", "main..b2"); n != "1" {
		t.Errorf("b2 should carry only its own commit over main, got %s", n)
	}
}

// squashIntoMain lands branch on main as a single squash commit, the way a
// squash-merged PR does.
func squashIntoMain(t *testing.T, branch string) {
	t.Helper()
	mustGit(t, "checkout", "-q", "main")
	mustGit(t, "merge", "-q", "--squash", branch)
	mustGit(t, "commit", "-qm", "squash "+branch)
}

func TestTrackReparentKeepsRecordedBase(t *testing.T) {
	setupRepo(t)
	writeFile(t, "f1.txt", "1\n")
	runSt(t, "create", "-a", "-m", "c1", "b1")
	writeFile(t, "f2.txt", "2\n")
	runSt(t, "create", "-a", "-m", "c2", "b2")
	b1Tip := mustGit(t, "rev-parse", "b1")
	squashIntoMain(t, "b1")
	mustGit(t, "checkout", "-q", "b2")

	runSt(t, "track", "-p", "main")

	m, _ := stack.ReadMeta("b2")
	if m.Parent != "main" || m.ParentRev != b1Tip {
		t.Fatalf("re-parenting should keep the old base %s, got %+v", b1Tip, m)
	}
	runSt(t, "restack")
	if n := mustGit(t, "rev-list", "--count", "main..b2"); n != "1" {
		t.Errorf("b2 should carry only its own commit over main, got %s", n)
	}
}

func TestTrackCreatesParentThatOnlyExistsOnOrigin(t *testing.T) {
	setupRepoWithOrigin(t)
	mustGit(t, "checkout", "-q", "-b", "next")
	mustGit(t, "push", "-q", "origin", "next")
	mustGit(t, "checkout", "-q", "-b", "feat")
	mustGit(t, "branch", "-D", "next")

	runSt(t, "track", "-p", "next")

	if !gitx.BranchExists("next") {
		t.Error("track should create next from origin/next")
	}
}

func TestTrackTakesParentFromOpenPR(t *testing.T) {
	fk := withFakeGitHub(t)
	mustGit(t, "checkout", "-q", "-b", "next")
	mustGit(t, "checkout", "-q", "-b", "feat")
	fk.byHead["feat"], fk.bases[73] = 73, "next"

	if err := execStitch("track", "-p", "main"); err == nil || !strings.Contains(err.Error(), "#73") {
		t.Fatalf("tracking onto a different parent than the PR's base should be refused, got %v", err)
	}

	runSt(t, "track")
	m, _ := stack.ReadMeta("feat")
	if m.Parent != "next" || m.PR != 73 {
		t.Errorf("track should adopt PR #73 and its base, got %+v", m)
	}
}

func TestUntrackStale(t *testing.T) {
	fk := withFakeGitHub(t)
	writeFile(t, "f1.txt", "1\n")
	runSt(t, "create", "-a", "-m", "c1", "b1")
	writeFile(t, "f2.txt", "2\n")
	runSt(t, "create", "-a", "-m", "c2", "b2")
	writeFile(t, "f3.txt", "3\n")
	runSt(t, "create", "-a", "-m", "c3", "b3")
	runSt(t, "submit", "--no-open")
	fk.states[101] = "closed"
	mustGit(t, "push", "-q", "origin", "--delete", "b2")

	if err := execStitch("untrack", "--stale", "--yes"); err != nil {
		t.Fatal(err)
	}

	if stack.IsTracked("b1") || stack.IsTracked("b2") {
		t.Error("closed b1 and remote-deleted b2 should be untracked")
	}
	m, _ := stack.ReadMeta("b3")
	if m.Parent != "main" {
		t.Errorf("b3 should be re-parented past both stale branches to main, got %q", m.Parent)
	}
	if !gitx.BranchExists("b1") {
		t.Error("untrack must keep the git branch")
	}
}

func TestLogShowsCurrentStackUnlessAll(t *testing.T) {
	setupRepo(t)
	writeFile(t, "a.txt", "a\n")
	runSt(t, "create", "-a", "-m", "ca", "a1")
	mustGit(t, "checkout", "-q", "main")
	writeFile(t, "b.txt", "b\n")
	runSt(t, "create", "-a", "-m", "cb", "b1")

	if out := stOut(t, "log"); strings.Contains(out, "a1") || !strings.Contains(out, "b1") {
		t.Errorf("log should show only the current stack:\n%s", out)
	}
	if out := stOut(t, "log", "--all"); !strings.Contains(out, "a1") {
		t.Errorf("log --all should show every stack:\n%s", out)
	}
	mustGit(t, "checkout", "-q", "main")
	if out := stOut(t, "log"); !strings.Contains(out, "a1") || !strings.Contains(out, "b1") {
		t.Errorf("on trunk, log should show every stack:\n%s", out)
	}
}

func TestSyncAllLeavesAPausedRebaseInAnotherWorktreeAlone(t *testing.T) {
	setupRepo(t)
	writeFile(t, "a.txt", "a\n")
	runSt(t, "create", "-a", "-m", "ca", "a1")
	advanceMain(t, "trunk.txt")
	wt := filepath.Join(t.TempDir(), "wt")
	mustGit(t, "worktree", "add", "-q", wt, "a1")
	// A clean tree, but stopped at an 'edit' in the user's own rebase.
	mustGit(t, "-C", wt, "-c", "sequence.editor=sed -i.bak s/^pick/edit/", "rebase", "-i", "HEAD~1")

	runSt(t, "sync", "--no-fetch", "--all")

	if p := mustGit(t, "-C", wt, "rev-parse", "--git-path", "rebase-merge"); !dirExists(filepath.Join(wt, p)) && !dirExists(p) {
		t.Error("the user's paused rebase in the other worktree must survive")
	}
}

func dirExists(p string) bool {
	fi, err := os.Stat(p)
	return err == nil && fi.IsDir()
}

func TestMergeFromLinkedWorktreeDetachesWhenTrunkIsCheckedOut(t *testing.T) {
	fk := withFakeGitHub(t)
	writeFile(t, "f1.txt", "1\n")
	runSt(t, "create", "-a", "-m", "c1", "b1")
	runSt(t, "submit", "--no-open")
	mustGit(t, "checkout", "-q", "main")
	wt := filepath.Join(t.TempDir(), "wt")
	mustGit(t, "worktree", "add", "-q", wt, "b1")
	chdir(t, wt)

	out := captureStdout(t, func() { runSt(t, "merge") })

	if len(fk.merges) != 1 {
		t.Fatalf("the PR should merge, got %v", fk.merges)
	}
	if gitx.BranchExists("b1") || stack.IsTracked("b1") {
		t.Errorf("the merged b1 should be cleaned up, got:\n%s", out)
	}
	if !strings.Contains(out, "HEAD is detached at main") {
		t.Errorf("sync should say HEAD is detached, got:\n%s", out)
	}
}
