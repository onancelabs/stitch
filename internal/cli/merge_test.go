package cli

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/onancelabs/stitch/internal/gitx"
	"github.com/onancelabs/stitch/internal/stack"
)

// submittedTwoBranchStack builds main <- b1 (PR #101) <- b2 (PR #102), pushed
// and submitted, and leaves HEAD on b2.
func submittedTwoBranchStack(t *testing.T) *fakeForge {
	t.Helper()
	fk := withFakeGitHub(t)
	writeFile(t, "f1.txt", "1\n")
	runSt(t, "create", "-a", "-m", "c1", "b1")
	writeFile(t, "f2.txt", "2\n")
	runSt(t, "create", "-a", "-m", "c2", "b2")
	runSt(t, "submit", "--no-open")
	return fk
}

func TestMergeRetargetsChildrenBeforeMerging(t *testing.T) {
	fk := submittedTwoBranchStack(t)

	runSt(t, "merge", "--no-sync")

	want := []string{"retarget #102 main", "merge #101"}
	if !slices.Equal(fk.calls, want) {
		t.Fatalf("children must be retargeted before the merge, got %v", fk.calls)
	}
	if got := fk.merges[0]; got.method != "squash" || got.headSHA != mustGit(t, "rev-parse", "b1") {
		t.Errorf("merge should squash at b1's tip, got %+v", got)
	}
}

func TestMergeFailureRestoresChildBases(t *testing.T) {
	fk := submittedTwoBranchStack(t)
	fk.mergeErr = errors.New("Pull Request is not mergeable")

	err := execStitch("merge")

	if err == nil || !strings.Contains(err.Error(), "Pull Request is not mergeable") {
		t.Fatalf("merge should report GitHub's error, got %v", err)
	}
	if fk.bases[102] != "b1" {
		t.Errorf("b2's PR should be back on b1, got %q", fk.bases[102])
	}
	if !gitx.BranchExists("b1") || !stack.IsTracked("b1") {
		t.Error("a failed merge must not sync")
	}
}

func TestMergeRefusesBranchAboveTheBottom(t *testing.T) {
	fk := submittedTwoBranchStack(t)

	err := execStitch("merge", "b2")

	if err == nil || !strings.Contains(err.Error(), "PR #101 (b1) has to merge first") {
		t.Fatalf("merging b2 should name PR #101 as the blocker, got %v", err)
	}
	if len(fk.calls) != 0 {
		t.Errorf("no PR should change, got %v", fk.calls)
	}
}

func TestMergeRefusesUnpushedCommits(t *testing.T) {
	fk := submittedTwoBranchStack(t)
	mustGit(t, "checkout", "-q", "b1")
	writeFile(t, "late.txt", "late\n")
	runSt(t, "modify", "-a", "-c", "-m", "late fix")

	err := execStitch("merge")

	if err == nil || !strings.Contains(err.Error(), "st submit") {
		t.Fatalf("merge should ask for a submit first, got %v", err)
	}
	if len(fk.calls) != 0 {
		t.Errorf("no PR should change, got %v", fk.calls)
	}
}

func TestMergeMethodFromConfigAndFlag(t *testing.T) {
	fk := submittedTwoBranchStack(t)
	mustGit(t, "config", "stitch.mergeMethod", "rebase")

	runSt(t, "merge", "--no-sync")
	fk.states[101] = "open"
	runSt(t, "merge", "--no-sync", "--method", "merge")

	if fk.merges[0].method != "rebase" || fk.merges[1].method != "merge" {
		t.Errorf("config should set the method and --method override it, got %+v", fk.merges)
	}
	if err := execStitch("merge", "--method", "octopus"); err == nil {
		t.Error("an unknown method should be refused")
	}
}

func TestMergeSyncsAfterwards(t *testing.T) {
	fk := submittedTwoBranchStack(t)

	runSt(t, "merge")

	if gitx.BranchExists("b1") || stack.IsTracked("b1") {
		t.Error("the merged branch b1 should be cleaned up")
	}
	m2, err := stack.ReadMeta("b2")
	if err != nil || m2.Parent != "main" {
		t.Fatalf("b2 should sit on main, got %+v err=%v", m2, err)
	}
	if n := mustGit(t, "rev-list", "--count", "main..b2"); n != "1" {
		t.Errorf("b2 should be restacked onto main with only its own commit, got %s", n)
	}
	if fk.bases[102] != "main" {
		t.Errorf("b2's PR should target main, got %q", fk.bases[102])
	}
}

func TestMergeNoSyncLeavesLocalStateAlone(t *testing.T) {
	submittedTwoBranchStack(t)

	runSt(t, "merge", "--no-sync")

	if !gitx.BranchExists("b1") || !stack.IsTracked("b1") {
		t.Error("--no-sync should keep b1")
	}
	if m2, _ := stack.ReadMeta("b2"); m2.Parent != "b1" {
		t.Errorf("--no-sync should keep b2 on b1, got %q", m2.Parent)
	}
}

func TestMergeRefusesWhenHostBaseDiffersFromParent(t *testing.T) {
	fk := submittedTwoBranchStack(t)
	fk.bases[101] = "release/1.0"

	err := execStitch("merge", "--no-sync")

	if err == nil || !strings.Contains(err.Error(), "release/1.0") || !strings.Contains(err.Error(), "main") {
		t.Fatalf("merge should refuse and name both bases, got %v", err)
	}
	if len(fk.calls) != 0 {
		t.Errorf("no PR should change, got %v", fk.calls)
	}
}

func TestMergeLeavesPRsBasedElsewhereOnHostAlone(t *testing.T) {
	fk := submittedTwoBranchStack(t)
	fk.bases[102] = "old-base"

	runSt(t, "merge", "--no-sync")

	if fk.bases[102] != "old-base" {
		t.Errorf("#102 is not based on b1 on the host, so it should stay on old-base, got %q", fk.bases[102])
	}
}

func TestMergeRetargetsUntrackedChildPRs(t *testing.T) {
	fk := submittedTwoBranchStack(t)
	fk.byHead["helper"] = 200
	fk.bases[200] = "b1"

	runSt(t, "merge", "--no-sync")

	if fk.bases[200] != "main" {
		t.Errorf("an untracked PR based on b1 should move onto main, got %q", fk.bases[200])
	}
}

func TestMergeFailureRestoresUntrackedChildPRs(t *testing.T) {
	fk := submittedTwoBranchStack(t)
	fk.byHead["helper"] = 200
	fk.bases[200] = "b1"
	fk.mergeErr = errors.New("not mergeable")

	_ = execStitch("merge", "--no-sync")

	if fk.bases[102] != "b1" || fk.bases[200] != "b1" {
		t.Errorf("after a failed merge both child PRs should be back on b1, got #102=%q #200=%q", fk.bases[102], fk.bases[200])
	}
}
