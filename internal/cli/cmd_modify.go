package cli

import (
	"fmt"

	"github.com/spf13/cobra"

	"github.com/onancelabs/stitch/internal/gitx"
	"github.com/onancelabs/stitch/internal/stack"
)

func newModifyCmd() *cobra.Command {
	var msg string
	var all, newCommit bool
	cmd := &cobra.Command{
		Use:     "modify",
		Aliases: []string{"m"},
		Short:   "Amend the current branch, then restack the branches above it",
		Long: `Amend the current branch's last commit with the staged changes, then rebase
every branch above it onto the result. Use it whenever you change a branch in
the middle of a stack. A bare 'git commit --amend' leaves the branches above
on the old commit until you run 'st restack'.

-a stages every change first. -m replaces the commit message, and without it
the message stays as it is. -c makes a new commit instead of amending. A
branch with no commit of its own yet needs -c, because amending would rewrite
its parent's commit.

modify saves an undo point once its checks pass, so 'st undo' reverts it. It
refuses to run on trunk or while a restack is paused, and -c refuses when
nothing is staged. A refused modify keeps the previous undo point. If the restack hits a conflict, it
pauses: resolve the files, 'git add' them, and run 'st continue'. modify never
touches the remote. Run 'st submit' to push the result.`,
		Example: `  st modify -a                    # fold every change into this branch's commit
  st modify -am "Fix the model"   # the same, and reword the commit
  st modify -c -am "Add tests"    # add a new commit instead of amending`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := gitx.RequireRepo(); err != nil {
				return err
			}
			if err := ensureNoPausedRestack(); err != nil {
				return err
			}
			cur, err := gitx.CurrentBranch()
			if err != nil {
				return err
			}
			trunk, err := gitx.TrunkName()
			if err != nil {
				return err
			}
			if cur == trunk {
				return fmt.Errorf("refusing to modify trunk (%s)", trunk)
			}
			// Guard: amending when the branch has no commit of its own would
			// rewrite the parent's commit. Require an explicit new commit.
			if !newCommit && stack.IsTracked(cur) {
				m, err := stack.ReadMeta(cur)
				if err != nil {
					return err
				}
				headSha, err := gitx.RevParse("HEAD")
				if err != nil {
					return err
				}
				parentTip, err := gitx.RevParse(m.Parent)
				if err != nil {
					return err
				}
				if headSha == parentTip {
					return fmt.Errorf("%s has no commit of its own to amend. Use 'st modify -c' to add one", cur)
				}
			}
			if all {
				if _, err := gitx.Run("add", "-A"); err != nil {
					return err
				}
			}
			if newCommit && !gitx.HasStaged() {
				return fmt.Errorf("no staged changes to commit")
			}
			if err := stack.SaveUndoPoint("modify"); err != nil {
				return err
			}
			if newCommit {
				cargs := []string{"commit"}
				if msg != "" {
					cargs = append(cargs, "-m", msg)
				}
				if err := gitx.RunIO(cargs...); err != nil {
					return err
				}
			} else {
				cargs := []string{"commit", "--amend"}
				if msg != "" {
					cargs = append(cargs, "-m", msg)
				} else {
					cargs = append(cargs, "--no-edit")
				}
				if err := gitx.RunIO(cargs...); err != nil {
					return err
				}
			}
			// Restack everything stacked above this branch.
			g, err := stack.BuildGraph()
			if err != nil {
				return err
			}
			desc := g.Descendants(cur)
			if len(desc) == 0 {
				return nil
			}
			clean, err := gitx.IsClean()
			if err != nil {
				return err
			}
			if !clean {
				return fmt.Errorf("the commit left the working tree dirty. Commit or stash the rest, then run 'st restack'")
			}
			targets := map[string]bool{}
			for _, b := range desc {
				targets[b] = true
			}
			return stack.ExecuteRestack(stack.BuildPlan(g, targets, cur))
		},
	}
	cmd.Flags().StringVarP(&msg, "message", "m", "", "replace the commit message (default: keep it)")
	cmd.Flags().BoolVarP(&all, "all", "a", false, "stage every change first")
	cmd.Flags().BoolVarP(&newCommit, "commit", "c", false, "make a new commit instead of amending the last one")
	return cmd
}
