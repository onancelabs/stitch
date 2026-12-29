package cli

import (
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/onancelabs/stitch/internal/gitx"
	"github.com/onancelabs/stitch/internal/stack"
)

func newUndoCmd() *cobra.Command {
	var force bool
	cmd := &cobra.Command{
		Use:   "undo",
		Short: "Revert the last restack, modify, sync or delete",
		Long: `Put every tracked branch back where it was before the most recent
'st restack', 'st modify', 'st sync' or 'st delete'. Each of those commands
saves an undo point before it changes anything: the tip commit and the Stitch
metadata of every tracked branch. 'st undo' restores both. It recreates a
branch the command deleted, such as a branch removed by 'st delete' or a
merged branch that 'st sync' cleaned up.

Before it restores anything, 'st undo' saves the current state as the new undo
point, so a second 'st undo' redoes the operation, deletes included. There is
one undo point per repository, shared by all its worktrees. 'st continue' does
not save one, so after a restack that paused on a conflict, 'st undo' returns
to the state from before that restack.

When the operation finishes, Stitch records the tips it left. A branch that
has moved since then, for example because you committed to it, has work that
'st undo' would drop. 'st undo' leaves that branch alone and names it. Pass
--force to move it anyway. Its newer commits stay in the new undo point, so a
second 'st undo' brings them back.

How 'st undo' restores each branch:
  - The current branch: 'git reset --keep'. Your working tree must be clean.
  - A branch checked out in another worktree: 'git reset --keep' inside that
    worktree. That worktree must be clean too.
  - Any other branch: 'git branch -f', which also recreates a deleted branch.

'st merge' saves an undo point through the sync it runs, so 'st undo' after it
restores your local branches. It cannot undo the merge on GitHub.

'st undo' never moves trunk and never touches the remote or a pull request.
If you pushed the rewritten branches, run 'st submit' to push the restored
ones. Tracked branches that are not in the undo point stay as they are.

'st undo' refuses to run, and changes nothing, while a restack is paused in
any worktree, or when a branch it would move is checked out in a worktree with
uncommitted changes. It names the worktree. Run 'st abort' there, or commit or
stash the changes there, then rerun 'st undo'.`,
		Example: `  st restack          # the restack went wrong
  st undo             # every tracked branch is back where it was
  st undo             # run it again to redo the restack
  st undo --force     # also move branches you committed to since`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return undoLastOperation(force)
		},
	}
	cmd.Flags().BoolVar(&force, "force", false, "also move branches that have commits since the operation")
	return cmd
}

// undoMove is one snapshot branch, with the tip it has now ("" when deleted).
type undoMove struct {
	stack.BranchSnapshot
	now string
}

func undoLastOperation(force bool) error {
	if err := gitx.RequireRepo(); err != nil {
		return err
	}
	if err := ensureNoRestackBeforeUndo(); err != nil {
		return err
	}

	point, err := stack.LoadUndoPoint()
	if err != nil {
		return err
	}
	if point == nil {
		return fmt.Errorf("nothing to undo. 'st restack', 'st modify', 'st sync' and 'st delete' save an undo point")
	}

	cur, _ := gitx.CurrentBranch()
	moves, leftAlone := planUndoMoves(point, force)
	if err := ensureMovesCanApply(moves, cur); err != nil {
		return err
	}

	printUndoPlan(point, moves)

	if err := stack.SaveUndoPoint("undo", branchesToRecreate(moves)...); err != nil {
		return err
	}

	for _, m := range moves {
		if err := restoreBranch(m, cur); err != nil {
			return err
		}
	}

	reportLeftAlone(point, leftAlone)
	reportBranchesOutsideUndoPoint(point)
	fmt.Println("Undo complete. Run 'st undo' again to redo.")
	return nil
}

func ensureNoRestackBeforeUndo() error {
	if s, err := stack.LoadState(); stack.RebaseInProgress() || (err == nil && s != nil && len(s.Ops) > 0) {
		return fmt.Errorf("a restack is paused. Run 'st abort' first, then 'st undo'")
	}
	return ensureNoRestackPausedInAnyWorktree()
}

// planUndoMoves pairs each snapshot branch with its tip now. A branch that
// moved since the operation finished is left alone unless force is set.
func planUndoMoves(point *stack.UndoPoint, force bool) (moves []undoMove, leftAlone []string) {
	for _, b := range point.Branches {
		now := stack.BranchTip(b.Name)
		after, recorded := point.After[b.Name]
		if !force && recorded && now != after && now != b.Tip {
			leftAlone = append(leftAlone, b.Name)
			continue
		}
		moves = append(moves, undoMove{BranchSnapshot: b, now: now})
	}
	return moves, leftAlone
}

// ensureMovesCanApply refuses the whole undo up front, so it never restores
// some branches and then stops on one it cannot move.
func ensureMovesCanApply(moves []undoMove, cur string) error {
	for _, m := range moves {
		if m.now == m.Tip {
			continue
		}

		wt, elsewhere := gitx.WorktreeOf(m.Name)
		switch {
		case m.Absent() && m.Name == cur:
			return fmt.Errorf("undo would delete %s, which is checked out here. Check out another branch, then rerun 'st undo'", m.Name)
		case m.Absent() && elsewhere:
			return fmt.Errorf("undo would delete %s, which is checked out at %s. Switch that worktree to another branch, then rerun 'st undo'", m.Name, wt)
		case m.Name == cur:
			if err := ensureCleanWorktreeForUndo(cur); err != nil {
				return err
			}
		case elsewhere && !gitx.IsCleanIn(wt):
			return fmt.Errorf("undo would move %s, which is checked out at %s with uncommitted changes. Commit or stash them there, then rerun 'st undo'", m.Name, wt)
		}
	}
	return nil
}

func ensureCleanWorktreeForUndo(cur string) error {
	clean, err := gitx.IsClean()
	if err != nil {
		return err
	}
	if !clean {
		return fmt.Errorf("working tree is dirty and undo would move %s. Commit or stash changes first", cur)
	}
	return nil
}

func printUndoPlan(point *stack.UndoPoint, moves []undoMove) {
	fmt.Printf("Undoing '%s' from %s:\n", point.Op, point.Time.Local().Format("2006-01-02 15:04"))

	changed := 0
	for _, m := range moves {
		switch {
		case m.now == m.Tip:
			continue
		case m.Absent():
			fmt.Printf("  %s\t%s -> (deleted)\tdeleted\n", m.Name, short(m.now))
		case m.now == "":
			fmt.Printf("  %s\t(deleted) -> %s\trecreated\n", m.Name, short(m.Tip))
		default:
			fmt.Printf("  %s\t%s -> %s\tmoved\n", m.Name, short(m.now), short(m.Tip))
		}
		changed++
	}
	if changed == 0 {
		fmt.Println("  Every branch tip already matches. Restoring metadata only.")
	}
}

// branchesToRecreate names the branches this undo brings back, so the undo
// point it saves deletes them again on redo.
func branchesToRecreate(moves []undoMove) []string {
	var names []string
	for _, m := range moves {
		if m.now == "" && !m.Absent() {
			names = append(names, m.Name)
		}
	}
	return names
}

// restoreBranch puts the branch and its metadata back as the snapshot has
// them. A branch the snapshot marks absent is deleted with its metadata.
func restoreBranch(m undoMove, cur string) error {
	if m.Absent() {
		return deleteRestoredBranch(m)
	}
	if m.now != m.Tip {
		if err := moveBranchTo(m.Name, m.Tip, cur); err != nil {
			return err
		}
	}
	return stack.WriteMeta(m.Name, m.Meta)
}

func deleteRestoredBranch(m undoMove) error {
	if m.now != "" {
		if _, err := gitx.Run("branch", "-D", m.Name); err != nil {
			return err
		}
	}
	return stack.DeleteMeta(m.Name)
}

func moveBranchTo(branch, tip, cur string) error {
	if branch == cur {
		_, err := gitx.Run("reset", "--quiet", "--keep", tip)
		return err
	}

	if wt, elsewhere := gitx.WorktreeOf(branch); elsewhere {
		_, err := gitx.RunIn(wt, "reset", "--quiet", "--keep", tip)
		return err
	}
	_, err := gitx.Run("branch", "-f", branch, tip)
	return err
}

func reportLeftAlone(point *stack.UndoPoint, names []string) {
	for _, name := range names {
		fmt.Printf("%s has commits since '%s', left alone. Run 'st undo --force' to move it anyway.\n", name, point.Op)
	}
}

func reportBranchesOutsideUndoPoint(point *stack.UndoPoint) {
	inPoint := map[string]bool{}
	for _, b := range point.Branches {
		inPoint[b.Name] = true
	}

	tracked, _ := stack.ListTracked()
	var outside []string
	for _, name := range tracked {
		if !inPoint[name] {
			outside = append(outside, name)
		}
	}
	if len(outside) > 0 {
		fmt.Printf("Left as they are (not in the undo point): %s\n", strings.Join(outside, ", "))
	}
}

func short(sha string) string {
	if len(sha) > 7 {
		return sha[:7]
	}
	return sha
}
