package cli

import (
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/onancelabs/stitch/internal/auth"
	"github.com/onancelabs/stitch/internal/forge"
	"github.com/onancelabs/stitch/internal/gitx"
	"github.com/onancelabs/stitch/internal/stack"
)

func newSyncCmd() *cobra.Command {
	var noFetch, all bool
	cmd := &cobra.Command{
		Use:   "sync",
		Short: "Fetch, fast-forward trunk, drop merged branches, and restack the current stack",
		Long: `Fetch origin, fast-forward trunk and each stack's base branch, delete
branches whose PRs merged (squash merges included), then restack the current
stack. Other stacks are left alone unless you pass --all, in which case a
stack that fails to restack is skipped and reported instead of pausing.

A branch checked out in another worktree is restacked inside that worktree
when it is clean, and skipped with a note when it is not.`,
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
				return fmt.Errorf("working tree is dirty; commit or stash changes first")
			}
			trunk, err := gitx.TrunkName()
			if err != nil {
				return err
			}

			hasOrigin := gitx.OK("remote", "get-url", "origin")
			if hasOrigin && !noFetch {
				if err := fetchOrigin(); err != nil {
					return err
				}
			}
			if hasOrigin {
				if err := fastForwardStackBases(trunk); err != nil {
					return err
				}
				cleanupMergedIfAuthed(trunk)
			}

			return restackAfterSync(all)
		},
	}
	cmd.Flags().BoolVar(&noFetch, "no-fetch", false, "skip git fetch")
	cmd.Flags().BoolVar(&all, "all", false, "restack every tracked stack, not just the current one")
	return cmd
}

// fetchOrigin fetches quietly and summarises pruning in one line, so the
// output that matters isn't buried under every deleted remote branch.
func fetchOrigin() error {
	before := remoteBranches()
	fmt.Println("Fetching origin...")
	if err := gitx.RunIO("fetch", "--prune", "--quiet", "origin"); err != nil {
		return err
	}
	after := remoteBranches()
	pruned := 0
	for b := range before {
		if !after[b] {
			pruned++
		}
	}
	if pruned > 0 {
		fmt.Printf("Pruned %d deleted remote branch(es).\n", pruned)
	}
	return nil
}

func remoteBranches() map[string]bool {
	out, _ := gitx.Run("for-each-ref", "--format=%(refname)", "refs/remotes/origin/")
	set := map[string]bool{}
	for _, r := range strings.Fields(out) {
		set[r] = true
	}
	return set
}

// fastForwardStackBases brings trunk, and every untracked branch a stack is
// based on, up to its origin counterpart.
func fastForwardStackBases(trunk string) error {
	g, err := stack.BuildGraph()
	if err != nil {
		return err
	}
	cur, _ := gitx.CurrentBranch()

	bases := []string{trunk}
	for _, root := range g.Roots() {
		if root != trunk {
			bases = append(bases, root)
		}
	}
	for _, b := range bases {
		if err := fastForwardFromOrigin(b, cur); err != nil {
			return err
		}
	}
	return nil
}

// fastForwardFromOrigin moves branch up to origin/<branch> when that is a
// fast-forward. A worktree that has the branch checked out is updated in place,
// so its files and index never fall behind the branch they show.
func fastForwardFromOrigin(branch, cur string) error {
	remote := "origin/" + branch
	if !gitx.RemoteBranchExists(branch) {
		return nil
	}

	if !gitx.BranchExists(branch) {
		if _, err := gitx.Run("branch", branch, remote); err != nil {
			return err
		}
		fmt.Printf("Created %s from %s.\n", branch, remote)
		return nil
	}
	if gitx.OK("merge-base", "--is-ancestor", remote, branch) {
		return nil
	}
	if !gitx.OK("merge-base", "--is-ancestor", branch, remote) {
		fmt.Printf("Note: %s diverged from %s; leaving it as-is.\n", branch, remote)
		return nil
	}

	wt, elsewhere := gitx.WorktreeOf(branch)
	switch {
	case branch == cur:
		if err := gitx.RunIO("merge", "--ff-only", "--quiet", remote); err != nil {
			return fmt.Errorf("could not fast-forward %s: %v", branch, err)
		}
	case elsewhere && !gitx.IsCleanIn(wt):
		fmt.Printf("Note: %s is checked out at %s with uncommitted changes, so it was not fast-forwarded.\n", branch, wt)
		return nil
	case elsewhere:
		if _, err := gitx.RunIn(wt, "merge", "--ff-only", "--quiet", remote); err != nil {
			fmt.Printf("Note: could not fast-forward %s in %s: %v\n", branch, wt, err)
			return nil
		}
	default:
		if _, err := gitx.Run("update-ref", "refs/heads/"+branch, remote); err != nil {
			return err
		}
	}
	fmt.Printf("Fast-forwarded %s to %s.\n", branch, remote)
	return nil
}

// cleanupMergedIfAuthed detects merged PRs (squash merges included) when the
// code host is reachable. Without a token, sync still does its local half.
func cleanupMergedIfAuthed(trunk string) {
	token, err := auth.ResolveToken(auth.DefaultHost)
	if err != nil {
		fmt.Println("(No GitHub token; skipping merged-PR cleanup. Run 'st auth' to enable.)")
		return
	}
	originURL, err := gitx.Run("remote", "get-url", "origin")
	if err != nil {
		return
	}
	f, err := newForge(originURL, token)
	if err != nil {
		return
	}
	if err := cleanupMerged(f, trunk); err != nil {
		fmt.Printf("Note: merged-PR cleanup skipped: %v\n", err)
	}
}

// restackAfterSync restacks the current stack, pausing on a conflict there.
// With all, every other stack is restacked too, and a failing one is skipped
// and reported. Without it, other stacks are only counted.
func restackAfterSync(all bool) error {
	cur, err := gitx.CurrentBranch()
	if err != nil {
		return err
	}
	g, err := stack.BuildGraph()
	if err != nil {
		return err
	}
	if len(g.Order) == 0 {
		fmt.Println("No tracked branches to restack.")
		return nil
	}

	others, currentOps := g.PartitionForSync(cur)
	if all {
		if failures := stack.RestackStacksIsolated(others); len(failures) > 0 {
			reportSkippedStacks(failures)
		}
	} else if stale := countStaleStacks(g, others); stale > 0 {
		fmt.Printf("%d other stack(s) need restacking. Run 'st sync --all', or 'st restack' on each.\n", stale)
	}

	if len(currentOps) == 0 {
		_, _ = gitx.Run("checkout", cur)
		return nil
	}
	return stack.ExecuteRestack(&stack.State{Ops: currentOps, Return: cur})
}

func countStaleStacks(g *stack.Graph, stacks []stack.Stack) int {
	n := 0
	for _, st := range stacks {
		for _, op := range st.Ops {
			if g.NeedsRestack(op.Branch) {
				n++
				break
			}
		}
	}
	return n
}

// reportSkippedStacks prints the stacks sync left untouched because restacking
// them failed. They are not the current stack, so they never blocked the sync.
// The user resolves each by checking it out and running 'st restack'.
func reportSkippedStacks(failures []stack.StackFailure) {
	fmt.Printf("\n%d stack(s) skipped (your other stacks weren't changed):\n", len(failures))
	for _, f := range failures {
		fmt.Printf("  %s\t%s on %s\t→ `git checkout %s && st restack`\n", f.Base, f.Reason, f.Branch, f.Branch)
	}
	fmt.Println()
}

// cleanupMerged asks the forge which tracked branches have merged PRs
// (including squash merges) and, for each, re-parents its children onto the
// nearest non-merged ancestor, then deletes the merged branch locally.
func cleanupMerged(f forge.Forge, trunk string) error {
	g, err := stack.BuildGraph()
	if err != nil {
		return err
	}
	mergedSet := map[string]bool{}
	prOf := map[string]int{}
	var merged []string
	for b, m := range g.Meta {
		if m.PR == 0 {
			continue
		}
		state, err := f.PRState(m.PR)
		if err != nil {
			continue // PR not found / transient: leave the branch alone
		}
		if state == "merged" {
			mergedSet[b] = true
			prOf[b] = m.PR
			merged = append(merged, b)
		} else if state != m.PRState {
			m.PRState = state // refresh the cache for surviving branches
			if err := stack.WriteMeta(b, m); err != nil {
				return err
			}
		}
	}
	if len(merged) == 0 {
		return nil
	}

	// Walk up past any merged parents to the first surviving branch (or trunk).
	resolveParent := func(p string) string {
		for mergedSet[p] {
			pm := g.Meta[p]
			if pm == nil {
				break
			}
			p = pm.Parent
		}
		return p
	}
	for b := range mergedSet {
		for _, c := range g.Children[b] {
			if mergedSet[c] {
				continue
			}
			cm := g.Meta[c]
			cm.Parent = resolveParent(cm.Parent)
			if err := stack.WriteMeta(c, cm); err != nil {
				return err
			}
		}
	}

	// Don't delete the branch we're standing on: move to its first surviving
	// child, so the restack that follows covers the rest of its stack.
	if cur, err := gitx.CurrentBranch(); err == nil && mergedSet[cur] {
		next := trunk
		for _, d := range g.Descendants(cur) {
			if !mergedSet[d] {
				next = d
				break
			}
		}
		if err := gitx.RunIO("checkout", "--quiet", next); err != nil {
			return err
		}
	}
	for _, b := range merged {
		_ = stack.DeleteMeta(b)
		if _, err := gitx.Run("branch", "-D", b); err != nil {
			fmt.Printf("Note: could not delete local branch %s: %v\n", b, err)
			continue
		}
		fmt.Printf("Cleaned up merged branch %s (PR #%d).\n", b, prOf[b])
	}
	return nil
}
