package cli

import (
	"os"
	"testing"

	"github.com/onancelabs/stitch/internal/gitx"
	"github.com/onancelabs/stitch/internal/stack"
)

func buildBigBranch(t *testing.T) {
	t.Helper()
	mustGit(t, "checkout", "-q", "-b", "big")
	if err := os.MkdirAll("model", 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll("api", 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, "model/m.txt", "model\n")
	writeFile(t, "api/a.txt", "api\n")
	writeFile(t, "readme.txt", "docs\n")
	mustGit(t, "rm", "-q", "base.txt")
	mustGit(t, "add", "-A")
	mustGit(t, "commit", "-qm", "wip one")
	writeFile(t, "api/a.txt", "api v2\n")
	mustGit(t, "commit", "-aqm", "wip two")
}

func TestSplitBuildsAStackThatMatchesTheSource(t *testing.T) {
	setupRepo(t)
	buildBigBranch(t)

	runSt(t, "split", "big",
		"--layer", "big-model=model",
		"--layer", "big-api=api",
		"--layer", "big-rest=.")

	if mustGit(t, "rev-parse", "big-rest^{tree}") != mustGit(t, "rev-parse", "big^{tree}") {
		t.Error("the top of the split should match the source tree exactly")
	}
	if files := mustGit(t, "diff", "--name-only", "main", "big-model"); files != "model/m.txt" {
		t.Errorf("the first layer should hold only model changes, got %q", files)
	}
	if files := mustGit(t, "diff", "--name-only", "big-model", "big-api"); files != "api/a.txt" {
		t.Errorf("the second layer should hold only api changes, got %q", files)
	}
	for b, parent := range map[string]string{"big-model": "main", "big-api": "big-model", "big-rest": "big-api"} {
		if m, err := stack.ReadMeta(b); err != nil || m.Parent != parent {
			t.Errorf("%s should be tracked on %s, got %+v %v", b, parent, m, err)
		}
	}
	g, _ := stack.BuildGraph()
	for _, b := range []string{"big-model", "big-api", "big-rest"} {
		if g.NeedsRestack(b) {
			t.Errorf("%s should not need a restack", b)
		}
	}
}

func TestSplitRollsBackWhenALayerMatchesNothing(t *testing.T) {
	setupRepo(t)
	buildBigBranch(t)

	if err := execStitch("split", "big", "--layer", "big-model=model", "--layer", "big-none=nothing-here"); err == nil {
		t.Fatal("a layer with no changes should fail")
	}

	if gitx.BranchExists("big-model") || gitx.BranchExists("big-none") || stack.IsTracked("big-model") {
		t.Error("a failed split should remove the branches it made")
	}
	if cur, _ := gitx.CurrentBranch(); cur != "big" {
		t.Errorf("should return to big, got %q", cur)
	}
}

func TestSplitHandlesNonASCIIPaths(t *testing.T) {
	setupRepo(t)
	mustGit(t, "checkout", "-q", "-b", "big")
	writeFile(t, "café.txt", "crème\n")
	writeFile(t, "plain.txt", "plain\n")
	mustGit(t, "add", "-A")
	mustGit(t, "commit", "-qm", "wip")

	runSt(t, "split", "big", "--layer", "big-cafe=café.txt", "--layer", "big-rest=.")

	if mustGit(t, "rev-parse", "big-rest^{tree}") != mustGit(t, "rev-parse", "big^{tree}") {
		t.Error("the top of the split should match the source tree exactly")
	}
}
