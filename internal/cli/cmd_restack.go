package cli

import (
	"fmt"

	"github.com/spf13/cobra"

	"github.com/onancelabs/stitch/internal/gitx"
	"github.com/onancelabs/stitch/internal/stack"
)

func newRestackCmd() *cobra.Command {
	var all bool
	cmd := &cobra.Command{
		Use:     "restack",
		Aliases: []string{"r"},
		Short:   "Rebase the current stack so each branch sits on its parent",
		Long: `Rebase each branch of the current stack onto its parent's tip, parents first.
Each branch replays only its own commits: the ones after the parent commit
Stitch recorded for it. Use it after you change a branch with plain git, after
'st track -p' re-parents a branch, or when 'st log' shows "needs restack".

The current stack is the current branch with its ancestors and descendants.
--all restacks every tracked branch. A branch checked out in another worktree
is restacked inside that worktree when it is clean, and skipped with a note
when it has uncommitted changes.

restack uses local branches only. It warns when a stack's base is behind
origin. Run 'st sync' to fetch and restack onto the latest base.

restack saves an undo point first, so 'st undo' reverts it. It refuses to run
with uncommitted changes or while another restack is paused. On a conflict it
pauses: resolve the files, 'git add' them, and run 'st continue', or run
'st abort' to stop. restack never touches the remote.`,
		Example: `  st restack
  st restack --all    # every tracked stack, not just this one`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := gitx.RequireRepo(); err != nil {
				return err
			}
			if err := ensureNoPausedRestack(); err != nil {
				return err
			}
			clean, err := gitx.IsClean()
			if err != nil {
				return err
			}
			if !clean {
				return fmt.Errorf("working tree is dirty. Commit or stash changes first")
			}
			cur, err := gitx.CurrentBranch()
			if err != nil {
				return err
			}
			g, err := stack.BuildGraph()
			if err != nil {
				return err
			}
			targets := map[string]bool{}
			if all {
				for _, b := range g.Order {
					targets[b] = true
				}
			} else {
				for _, b := range g.Ancestors(cur) {
					targets[b] = true
				}
				for _, b := range g.Descendants(cur) {
					targets[b] = true
				}
			}
			if len(targets) == 0 {
				fmt.Println("Nothing to restack.")
				return nil
			}
			warnIfBasesBehindOrigin(g, targets)
			if err := stack.SaveUndoPoint("restack"); err != nil {
				return err
			}
			return stack.ExecuteRestack(stack.BuildPlan(g, targets, cur))
		},
	}
	cmd.Flags().BoolVar(&all, "all", false, "restack every tracked branch, not just the current stack")
	return cmd
}

// warnIfBasesBehindOrigin flags a stack base that is behind its remote, since
// restack only uses local branches and would build on the stale tip.
func warnIfBasesBehindOrigin(g *stack.Graph, targets map[string]bool) {
	warned := map[string]bool{}
	for b := range targets {
		base := g.Meta[g.StackBase(b)].Parent
		if warned[base] || !gitx.RemoteBranchExists(base) {
			continue
		}
		warned[base] = true
		if _, behind, err := gitx.AheadBehind("origin/"+base, base); err == nil && behind > 0 {
			fmt.Printf("Note: %s is %d commit(s) behind origin/%s. Run 'st sync' to restack onto the latest.\n", base, behind, base)
		}
	}
}

func newContinueCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "continue",
		Short: "Resume a restack that paused on a conflict",
		Long: `Resume a restack that paused on a conflict, whichever command started it:
restack, modify, sync, merge or delete. Resolve the conflicted files and
'git add' them first. continue finishes the paused rebase, records the
branch's new base, and restacks the branches that are left. If files are
still conflicted, it stops and tells you.

Use 'st continue' instead of 'git rebase --continue'. If you already ran
'git rebase --continue', run 'st continue' anyway to restack the rest. To give
up instead, run 'st abort'. continue saves no undo point, so 'st undo' after it
returns to the state from before the paused command.`,
		Example: `  git add src/model.go
  st continue`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := gitx.RequireRepo(); err != nil {
				return err
			}
			return stack.ContinueRestack()
		},
	}
}

func newAbortCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "abort",
		Short: "Stop a paused restack and return to the branch you started on",
		Long: `Stop a restack that paused on a conflict. abort runs 'git rebase --abort',
drops the rest of the restack plan, and checks out the branch you started on.

Branches that finished restacking before the conflict stay restacked. To put
them back as well, run 'st undo' after 'st abort'. abort never touches the
remote.`,
		Example: `  st abort
  st abort && st undo    # also put back the branches that already moved`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := gitx.RequireRepo(); err != nil {
				return err
			}
			return stack.AbortRestack()
		},
	}
}
