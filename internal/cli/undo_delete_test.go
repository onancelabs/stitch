package cli

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/onancelabs/stitch/internal/gitx"
	"github.com/onancelabs/stitch/internal/stack"
)

func TestUndoAfterRestackRestoresTipsAndMetadata(t *testing.T) {
	setupRepo(t)
	buildStack(t, "b1", "b2")
	advanceMain(t, "trunk.txt")
	mustGit(t, "checkout", "-q", "b2")
	before := snapshotOf(t, "b1", "b2")

	runSt(t, "restack")
	if mustGit(t, "rev-parse", "b1") == before["b1"].Tip {
		t.Fatal("setup: restack should have moved b1")
	}

	runSt(t, "undo")

	if after := snapshotOf(t, "b1", "b2"); !reflect.DeepEqual(after, before) {
		t.Errorf("undo should restore tips and metadata\nwant %+v\ngot  %+v", before, after)
	}
	if tracked, _ := stack.ListTracked(); len(tracked) != 2 {
		t.Errorf("backup refs must not count as tracked branches, got %v", tracked)
	}
	if !gitx.OK("show-ref", "--verify", "--quiet", "refs/stitch-backup/b1") {
		t.Error("the undo point should keep a backup ref for b1")
	}
}

func TestUndoAfterSyncRecreatesMergedBranch(t *testing.T) {
	fk := withFakeGitHub(t)
	buildStack(t, "b1", "b2")
	runSt(t, "submit", "--no-open")
	before := snapshotOf(t, "b1", "b2")
	fk.states[101] = "merged"

	runSt(t, "sync", "--no-fetch")
	if gitx.BranchExists("b1") {
		t.Fatal("setup: sync should delete the merged b1")
	}

	runSt(t, "undo")

	if after := snapshotOf(t, "b1", "b2"); !reflect.DeepEqual(after, before) {
		t.Errorf("undo should recreate b1 and restore b2\nwant %+v\ngot  %+v", before, after)
	}
}

func TestUndoTwiceRedoes(t *testing.T) {
	setupRepo(t)
	buildStack(t, "b1", "b2")
	advanceMain(t, "trunk.txt")
	mustGit(t, "checkout", "-q", "b2")
	runSt(t, "restack")
	restacked := snapshotOf(t, "b1", "b2")

	runSt(t, "undo")
	runSt(t, "undo")

	if after := snapshotOf(t, "b1", "b2"); !reflect.DeepEqual(after, restacked) {
		t.Errorf("a second undo should return to the restacked state\nwant %+v\ngot  %+v", restacked, after)
	}
}

func TestUndoRefusedWhileRestackPaused(t *testing.T) {
	setupRepo(t)
	writeFile(t, "shared.txt", "v1\n")
	runSt(t, "create", "-a", "-m", "x1", "x1")
	writeFile(t, "shared.txt", "v2\n")
	runSt(t, "create", "-a", "-m", "x2", "x2")
	mustGit(t, "checkout", "-q", "x1")
	writeFile(t, "shared.txt", "v1-modified\n")
	if err := execStitch("modify", "-a", "-m", "x1-mod"); err == nil {
		t.Fatal("setup: expected a restack conflict")
	}

	err := execStitch("undo")

	if err == nil || !strings.Contains(err.Error(), "st abort") {
		t.Fatalf("undo should be refused with a pointer to 'st abort', got %v", err)
	}
}

func TestUndoRefusesWhenBranchIsInDirtyWorktree(t *testing.T) {
	setupRepo(t)
	buildStack(t, "a1", "a2")
	advanceMain(t, "trunk.txt")
	wt := filepath.Join(t.TempDir(), "dirty-wt")
	mustGit(t, "worktree", "add", "-q", wt, "a1")
	runSt(t, "restack", "--all")
	restacked := snapshotOf(t, "a1", "a2")
	writeFile(t, filepath.Join(wt, "a1.txt"), "uncommitted\n")

	err := execStitch("undo")

	if err == nil || !strings.Contains(err.Error(), "dirty-wt") || !strings.Contains(err.Error(), "rerun 'st undo'") {
		t.Fatalf("undo should refuse and name the dirty worktree, got %v", err)
	}
	if after := snapshotOf(t, "a1", "a2"); !reflect.DeepEqual(after, restacked) {
		t.Errorf("a refused undo must move nothing\nwant %+v\ngot  %+v", restacked, after)
	}
	if p, _ := stack.LoadUndoPoint(); p.Op != "restack" {
		t.Errorf("a refused undo must keep the undo point, got op %q", p.Op)
	}
}

func TestUndoLeavesBranchesWithLaterCommitsAlone(t *testing.T) {
	setupRepo(t)
	buildStack(t, "b1", "b2")
	advanceMain(t, "trunk.txt")
	mustGit(t, "checkout", "-q", "b2")
	runSt(t, "restack")
	later1 := commitOn(t, "b1", "later1.txt")
	later2 := commitOn(t, "b2", "later2.txt")

	out := captureStdout(t, func() { runSt(t, "undo") })

	if !gitx.OK("merge-base", "--is-ancestor", later1, "b1") || !gitx.OK("merge-base", "--is-ancestor", later2, "b2") {
		t.Error("undo must keep commits made after the restack")
	}
	if !strings.Contains(out, "b1 has commits since 'restack', left alone") || !strings.Contains(out, "st undo --force") {
		t.Errorf("undo should name the branches it left alone, got:\n%s", out)
	}
}

func TestUndoForceMovesBranchesWithLaterCommits(t *testing.T) {
	setupRepo(t)
	buildStack(t, "b1", "b2")
	advanceMain(t, "trunk.txt")
	mustGit(t, "checkout", "-q", "b2")
	before := snapshotOf(t, "b1", "b2")
	runSt(t, "restack")
	later := commitOn(t, "b1", "later.txt")
	mustGit(t, "checkout", "-q", "b2")

	runSt(t, "undo", "--force")

	if after := snapshotOf(t, "b1", "b2"); !reflect.DeepEqual(after, before) {
		t.Errorf("--force should restore every branch\nwant %+v\ngot  %+v", before, after)
	}
	runSt(t, "undo")
	if mustGit(t, "rev-parse", "b1") != later {
		t.Error("a second undo should bring back the commit --force moved past")
	}
}

func TestFailedModifyKeepsPreviousUndoPoint(t *testing.T) {
	setupRepo(t)
	buildStack(t, "b1", "b2")
	advanceMain(t, "trunk.txt")
	mustGit(t, "checkout", "-q", "b2")
	before := mustGit(t, "rev-parse", "b1")
	runSt(t, "restack")

	if err := execStitch("modify", "-c", "-m", "nothing staged"); err == nil {
		t.Fatal("setup: modify -c with nothing staged should fail")
	}
	runSt(t, "undo")

	if got := mustGit(t, "rev-parse", "b1"); got != before {
		t.Errorf("undo should still revert the restack after a failed modify, b1 at %s want %s", got, before)
	}
}

func TestUndoRefusedWhileRestackPausedInAnotherWorktree(t *testing.T) {
	setupRepo(t)
	home, wt := pauseRestackInLinkedWorktree(t)

	err := execStitch("undo")

	if err == nil || !strings.Contains(err.Error(), "paused-wt") {
		t.Fatalf("undo should refuse and name the worktree with the paused restack, got %v", err)
	}
	chdir(t, wt)
	writeFile(t, "shared.txt", "resolved\n")
	mustGit(t, "add", "-A")
	runSt(t, "continue")
	chdir(t, home)
	if !gitx.OK("merge-base", "--is-ancestor", "x1", "x2") {
		t.Error("after the refused undo and a continue, x2 should sit on x1")
	}
}

func TestDeleteRefusedWhileRestackPausedInAnotherWorktree(t *testing.T) {
	setupRepo(t)
	pauseRestackInLinkedWorktree(t)

	err := execStitch("delete", "x3")

	if err == nil || !strings.Contains(err.Error(), "paused-wt") {
		t.Fatalf("delete should refuse and name the worktree with the paused restack, got %v", err)
	}
	if !gitx.BranchExists("x3") || !stack.IsTracked("x3") {
		t.Error("a refused delete must keep the branch")
	}
}

func TestDeleteWithDirtyTreeAndChildrenChangesNothing(t *testing.T) {
	setupRepo(t)
	buildStack(t, "b1", "b2", "b3")
	writeFile(t, "b3.txt", "dirty\n")

	err := execStitch("delete", "b2")

	if err == nil || !strings.Contains(err.Error(), "dirty") {
		t.Fatalf("delete should refuse a dirty tree when the branch has children, got %v", err)
	}
	if m, _ := stack.ReadMeta("b3"); !gitx.BranchExists("b2") || m.Parent != "b2" {
		t.Error("a refused delete must leave b2 and b3 as they were")
	}
	if p, _ := stack.LoadUndoPoint(); p != nil {
		t.Errorf("a refused delete must not save an undo point, got op %q", p.Op)
	}
}

func TestDeleteRefusesWhenParentIsCheckedOutElsewhere(t *testing.T) {
	setupRepo(t)
	buildStack(t, "b1", "b2")
	mustGit(t, "worktree", "add", "-q", filepath.Join(t.TempDir(), "parent-wt"), "b1")

	err := execStitch("delete", "b2")

	if err == nil || !strings.Contains(err.Error(), "parent-wt") {
		t.Fatalf("delete should refuse and name the worktree that has the parent, got %v", err)
	}
	if !gitx.BranchExists("b2") {
		t.Error("a refused delete must keep b2")
	}
	if p, _ := stack.LoadUndoPoint(); p != nil {
		t.Errorf("a refused delete must not save an undo point, got op %q", p.Op)
	}
}

func TestUndoTwiceRedoesDelete(t *testing.T) {
	setupRepo(t)
	buildStack(t, "b1", "b2", "b3")
	mustGit(t, "checkout", "-q", "b1")
	runSt(t, "delete", "b2")
	deleted := snapshotOf(t, "b1", "b3")

	runSt(t, "undo")
	runSt(t, "undo")

	if gitx.BranchExists("b2") || stack.IsTracked("b2") {
		t.Error("the second undo should delete b2 again")
	}
	if after := snapshotOf(t, "b1", "b3"); !reflect.DeepEqual(after, deleted) {
		t.Errorf("the second undo should return to the state after the delete\nwant %+v\ngot  %+v", deleted, after)
	}
}

func TestDeleteMiddleBranchDropsItsCommits(t *testing.T) {
	setupRepo(t)
	buildStack(t, "b1", "b2", "b3")

	runSt(t, "delete", "b2")

	m, _ := stack.ReadMeta("b3")
	if m.Parent != "b1" {
		t.Errorf("b3 should move onto b1, got parent %q", m.Parent)
	}
	if n := mustGit(t, "rev-list", "--count", "main..b3"); n != "2" {
		t.Errorf("b3 should carry b1's commit and its own, got %s", n)
	}
	if mustGit(t, "ls-tree", "--name-only", "b3", "b2.txt") != "" {
		t.Error("b3 must not keep b2's commit")
	}
	if gitx.BranchExists("b2") || stack.IsTracked("b2") {
		t.Error("b2 should be deleted and untracked")
	}
}

func TestDeleteCurrentBranchMovesToParent(t *testing.T) {
	setupRepo(t)
	buildStack(t, "b1", "b2")

	runSt(t, "delete", "b2")

	if cur, _ := gitx.CurrentBranch(); cur != "b1" {
		t.Errorf("deleting the current branch should check out its parent b1, got %q", cur)
	}
	if gitx.BranchExists("b2") {
		t.Error("b2 should be deleted")
	}
}

func TestDeleteRefusals(t *testing.T) {
	setupRepo(t)
	buildStack(t, "b1")
	mustGit(t, "branch", "loose")

	for _, branch := range []string{"main", "loose"} {
		if err := execStitch("delete", branch); err == nil {
			t.Errorf("deleting %s should be refused", branch)
		}
	}
}

func TestUndoAfterDeleteRestoresBranchAndChildren(t *testing.T) {
	setupRepo(t)
	buildStack(t, "b1", "b2", "b3")
	before := snapshotOf(t, "b1", "b2", "b3")

	runSt(t, "delete", "b2")
	runSt(t, "undo")

	if after := snapshotOf(t, "b1", "b2", "b3"); !reflect.DeepEqual(after, before) {
		t.Errorf("undo should bring b2 back with b3 on top of it\nwant %+v\ngot  %+v", before, after)
	}
}

// buildStack creates one branch per name, each stacked on the last with a
// commit that adds <name>.txt.
func buildStack(t *testing.T, names ...string) {
	t.Helper()
	for _, name := range names {
		writeFile(t, name+".txt", name+"\n")
		runSt(t, "create", "-a", "-m", "c-"+name, name)
	}
}

func snapshotOf(t *testing.T, branches ...string) map[string]stack.BranchSnapshot {
	t.Helper()
	snap := map[string]stack.BranchSnapshot{}
	for _, b := range branches {
		m, err := stack.ReadMeta(b)
		if err != nil {
			t.Fatalf("%s: %v", b, err)
		}
		snap[b] = stack.BranchSnapshot{Name: b, Tip: mustGit(t, "rev-parse", b), Meta: m}
	}
	return snap
}

// commitOn commits a new file on branch and returns the new tip.
func commitOn(t *testing.T, branch, file string) string {
	t.Helper()
	mustGit(t, "checkout", "-q", branch)
	writeFile(t, file, "x\n")
	mustGit(t, "add", "-A")
	mustGit(t, "commit", "-qm", "later work on "+branch)
	return mustGit(t, "rev-parse", branch)
}

// pauseRestackInLinkedWorktree builds x1 <- x2 <- x3, then leaves a modify of
// x1 paused on a conflict in a worktree named paused-wt. HEAD stays on main.
func pauseRestackInLinkedWorktree(t *testing.T) (home, wt string) {
	t.Helper()
	writeFile(t, "shared.txt", "v1\n")
	runSt(t, "create", "-a", "-m", "x1", "x1")
	writeFile(t, "shared.txt", "v2\n")
	runSt(t, "create", "-a", "-m", "x2", "x2")
	writeFile(t, "x3.txt", "x3\n")
	runSt(t, "create", "-a", "-m", "x3", "x3")
	mustGit(t, "checkout", "-q", "main")

	home, _ = os.Getwd()
	wt = filepath.Join(t.TempDir(), "paused-wt")
	mustGit(t, "worktree", "add", "-q", wt, "x1")
	chdir(t, wt)
	writeFile(t, "shared.txt", "v1-modified\n")
	if err := execStitch("modify", "-a", "-m", "x1-mod"); err == nil {
		t.Fatal("setup: expected a restack conflict in the worktree")
	}
	chdir(t, home)
	return home, wt
}

func chdir(t *testing.T, dir string) {
	t.Helper()
	if err := os.Chdir(dir); err != nil {
		t.Fatal(err)
	}
}
