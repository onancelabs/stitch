package cli

import (
	"fmt"

	"github.com/spf13/cobra"

	"github.com/onancelabs/stitch/internal/gitx"
	"github.com/onancelabs/stitch/internal/stack"
)

func newDeleteCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "delete <branch>",
		Short: "Delete a tracked branch and restack its children onto its parent",
		Long: `Delete a tracked branch, move its children onto its parent, and restack
them. Each child keeps only its own commits: the restack drops the deleted
branch's commits from every branch above it. If the restack hits a conflict,
it pauses as usual. Resolve the conflict and run 'st continue'.

Use 'st delete' instead of 'git branch -D' for a tracked branch. It saves an
undo point before it changes anything, so 'st undo' brings back the branch,
its metadata and its children as they were. If you are on the branch,
'st delete' checks out its parent first.

'st delete' refuses to delete trunk, a branch Stitch does not track, or a
branch checked out in another worktree. If you are on the branch, it also
refuses when the parent is checked out in another worktree. It refuses while
the working tree has uncommitted changes if you are on the branch or the
branch has children, and while a restack is paused in any worktree. A refused
delete changes nothing and keeps the previous undo point.

'st delete' never touches the remote. The branch on origin and its pull
request stay as they are. Close the pull request on GitHub if you no longer
need it.`,
		Example: `  st delete add-api      # remove add-api, its children move onto its parent
  st undo                # changed your mind: add-api and its children are back`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return deleteTrackedBranch(args[0])
		},
	}
}

func deleteTrackedBranch(branch string) error {
	if err := gitx.RequireRepo(); err != nil {
		return err
	}
	if err := ensureNoPausedRestack(); err != nil {
		return err
	}
	if err := ensureNoRestackPausedInAnyWorktree(); err != nil {
		return err
	}
	cur, _ := gitx.CurrentBranch()
	if err := ensureTrackedAndFree(branch); err != nil {
		return err
	}

	g, err := stack.BuildGraph()
	if err != nil {
		return err
	}
	meta := g.Meta[branch]
	descendants := g.Descendants(branch)
	if err := ensureDeleteCanFinish(branch, cur, meta.Parent, descendants); err != nil {
		return err
	}

	if err := stack.SaveUndoPoint("delete " + branch); err != nil {
		return err
	}

	returnTo := cur
	if branch == cur {
		if err := gitx.RunIO("checkout", "--quiet", meta.Parent); err != nil {
			return err
		}
		returnTo = meta.Parent
	}

	if err := moveChildrenToParent(g, branch); err != nil {
		return err
	}
	if err := stack.DeleteMeta(branch); err != nil {
		return err
	}
	if _, err := gitx.Run("branch", "-D", branch); err != nil {
		return err
	}

	printDeleted(branch, meta)
	return restackBranches(descendants, returnTo)
}

func ensureTrackedAndFree(branch string) error {
	trunk, err := gitx.TrunkName()
	if err != nil {
		return err
	}
	if branch == trunk {
		return fmt.Errorf("refusing to delete trunk (%s)", trunk)
	}
	if !gitx.BranchExists(branch) || !stack.IsTracked(branch) {
		return fmt.Errorf("%s is not a tracked branch. Use 'git branch -D' for a branch Stitch does not track", branch)
	}
	if wt, ok := gitx.WorktreeOf(branch); ok {
		return fmt.Errorf("%s is checked out at %s. Switch that worktree to another branch first", branch, wt)
	}
	return nil
}

// ensureDeleteCanFinish refuses before anything changes when the checkout of
// the parent or the restack of the children would fail halfway.
func ensureDeleteCanFinish(branch, cur, parent string, descendants []string) error {
	if branch == cur {
		if wt, ok := gitx.WorktreeOf(parent); ok {
			return fmt.Errorf("deleting %s checks out its parent %s, which is checked out at %s. Switch that worktree to another branch first", branch, parent, wt)
		}
	}
	if branch != cur && len(descendants) == 0 {
		return nil
	}

	clean, err := gitx.IsClean()
	if err != nil {
		return err
	}
	if !clean {
		return fmt.Errorf("working tree is dirty, and deleting %s checks out or restacks other branches. Commit or stash changes first", branch)
	}
	return nil
}

// moveChildrenToParent re-parents each child but keeps its parentRev, the
// deleted branch's commit it sits on, so the restack replays only its own commits.
func moveChildrenToParent(g *stack.Graph, branch string) error {
	parent := g.Meta[branch].Parent
	for _, c := range g.Children[branch] {
		cm := g.Meta[c]
		cm.Parent = parent
		if err := stack.WriteMeta(c, cm); err != nil {
			return err
		}
	}
	return nil
}

func printDeleted(branch string, meta *stack.BranchMeta) {
	fmt.Printf("Deleted %s.\n", branch)
	if meta.PR != 0 && meta.PRState != "merged" && meta.PRState != "closed" {
		fmt.Printf("PR #%d stays open on GitHub. Close it there if you no longer need it.\n", meta.PR)
	}
	fmt.Println("Run 'st undo' to bring it back.")
}

func restackBranches(branches []string, returnTo string) error {
	if len(branches) == 0 {
		return nil
	}

	g, err := stack.BuildGraph()
	if err != nil {
		return err
	}
	targets := map[string]bool{}
	for _, b := range branches {
		targets[b] = true
	}
	return stack.ExecuteRestack(stack.BuildPlan(g, targets, returnTo))
}
