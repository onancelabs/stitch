package cli

import (
	"bufio"
	"fmt"
	"io"
	"sort"
	"strings"

	"github.com/spf13/cobra"

	"github.com/onancelabs/stitch/internal/auth"
	"github.com/onancelabs/stitch/internal/forge"
	"github.com/onancelabs/stitch/internal/gitx"
	"github.com/onancelabs/stitch/internal/stack"
)

func newTrackCmd() *cobra.Command {
	var parent string
	cmd := &cobra.Command{
		Use:   "track",
		Short: "Start tracking the current branch as part of a stack, or change its parent",
		Long: `Track the current branch with the given parent (default: trunk).

On a branch that is already tracked, -p re-parents it: the next restack moves
its own commits onto the new parent. When the branch already has an open PR,
its base becomes the parent, and a different -p is refused. A parent that
only exists on origin is created locally first.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := gitx.RequireRepo(); err != nil {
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
				return fmt.Errorf("cannot track trunk itself")
			}

			prNum, prBase := findOpenPR(cur)
			p, err := chooseTrackParent(cur, parent, trunk, prNum, prBase)
			if err != nil {
				return err
			}
			if err := ensureLocalBranch(p); err != nil {
				return err
			}

			m, err := metaForParent(cur, p)
			if err != nil {
				return err
			}
			if prNum != 0 {
				m.PR = prNum
			}
			if err := stack.WriteMeta(cur, m); err != nil {
				return err
			}
			fmt.Printf("Tracking %s (parent: %s).\n", cur, p)
			return nil
		},
	}
	cmd.Flags().StringVarP(&parent, "parent", "p", "", "parent branch (default: trunk, or the base of the branch's open PR)")
	return cmd
}

// findOpenPR looks up the branch's open PR when the code host is reachable.
// It returns 0 when there is none or it can't tell.
func findOpenPR(branch string) (num int, base string) {
	originURL, err := gitx.Run("remote", "get-url", "origin")
	if err != nil {
		return 0, ""
	}
	token, err := auth.ResolveToken(auth.DefaultHost)
	if err != nil {
		return 0, ""
	}
	f, err := newForge(originURL, token)
	if err != nil {
		return 0, ""
	}
	num, base, err = f.FindOpenPR(branch)
	if err != nil {
		return 0, ""
	}
	return num, base
}

// chooseTrackParent prefers an explicit -p, then the open PR's base, then
// trunk. An explicit parent that disagrees with the PR's base is refused, since
// the next submit would otherwise move the PR onto a different base.
func chooseTrackParent(cur, flag, trunk string, prNum int, prBase string) (string, error) {
	p := flag
	switch {
	case flag != "" && prNum != 0 && prBase != flag:
		return "", fmt.Errorf("%s has open PR #%d based on %s, not %s. Track it with -p %s, or change the PR's base first", cur, prNum, prBase, flag, prBase)
	case flag == "" && prNum != 0:
		p = prBase
		fmt.Printf("Using PR #%d's base %s as the parent.\n", prNum, prBase)
	case flag == "":
		p = trunk
	}

	if err := gitx.ValidBranchName(p); err != nil {
		return "", fmt.Errorf("parent: %v", err)
	}
	if p == cur {
		return "", fmt.Errorf("a branch cannot be its own parent")
	}
	return p, nil
}

// ensureLocalBranch creates the branch from origin when only the
// remote-tracking ref exists.
func ensureLocalBranch(name string) error {
	if gitx.BranchExists(name) {
		return nil
	}
	if !gitx.RemoteBranchExists(name) {
		return fmt.Errorf("parent branch %q does not exist", name)
	}
	if _, err := gitx.Run("branch", name, "origin/"+name); err != nil {
		return err
	}
	fmt.Printf("Created %s from origin/%s.\n", name, name)
	return nil
}

// metaForParent returns the branch's metadata with parent p. A re-parented
// branch keeps its recorded base while that is still in its history and not
// already in p's, so the next restack replays only its own commits onto p.
func metaForParent(cur, p string) (*stack.BranchMeta, error) {
	m := &stack.BranchMeta{}
	if stack.IsTracked(cur) {
		existing, err := stack.ReadMeta(cur)
		if err != nil {
			return nil, err
		}
		m = existing
	}

	base, err := gitx.MergeBase(cur, p)
	if err != nil {
		return nil, err
	}
	keepOldBase := m.ParentRev != "" &&
		gitx.OK("merge-base", "--is-ancestor", m.ParentRev, cur) &&
		!gitx.OK("merge-base", "--is-ancestor", m.ParentRev, base)
	if !keepOldBase {
		m.ParentRev = base
	}

	if m.Parent != "" && m.Parent != p {
		fmt.Printf("Re-parented %s from %s to %s. Run 'st restack' to move it.\n", cur, m.Parent, p)
	}
	m.Parent = p
	return m, nil
}

func newUntrackCmd() *cobra.Command {
	var all, thread, stale, yes bool
	cmd := &cobra.Command{
		Use:   "untrack [branch]",
		Short: "Stop tracking a branch, the current thread (--thread), stale branches (--stale), or all (--all)",
		Long: "Removes Stitch's metadata for one branch (re-parenting its children), " +
			"the whole current thread (--thread), every branch whose PR was closed or merged " +
			"or whose pushed branch is gone from origin (--stale), or every tracked branch (--all). " +
			"Your git branches and commits are never touched; re-run 'st track' or " +
			"'st init --from-graphite' to start tracking again.",
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := gitx.RequireRepo(); err != nil {
				return err
			}
			if (all || thread || stale) && len(args) > 0 {
				return fmt.Errorf("--all/--thread/--stale take no branch argument")
			}
			if stale {
				return untrackStale(cmd.InOrStdin(), yes)
			}
			if all || thread {
				return untrackBulk(all)
			}

			target := ""
			if len(args) == 1 {
				target = args[0]
			} else {
				c, err := gitx.CurrentBranch()
				if err != nil {
					return err
				}
				target = c
			}
			if !stack.IsTracked(target) {
				return fmt.Errorf("branch %q is not tracked", target)
			}
			g, err := stack.BuildGraph()
			if err != nil {
				return err
			}
			return untrackOne(g, target)
		},
	}
	cmd.Flags().BoolVar(&all, "all", false, "untrack every tracked branch")
	cmd.Flags().BoolVar(&thread, "thread", false, "untrack the whole current thread (this stack)")
	cmd.Flags().BoolVar(&stale, "stale", false, "untrack branches whose PR was closed or merged, or whose remote branch is gone")
	cmd.Flags().BoolVarP(&yes, "yes", "y", false, "with --stale, don't ask for confirmation")
	return cmd
}

// untrackOne drops a branch's metadata and hands its children to its parent,
// or to trunk when that parent no longer exists.
func untrackOne(g *stack.Graph, target string) error {
	m := g.Meta[target]
	if m == nil {
		// Its git branch is gone, and building the graph already dropped it.
		fmt.Printf("Untracked %s.\n", target)
		return stack.DeleteMeta(target)
	}

	newParent := m.Parent
	if !gitx.BranchExists(newParent) {
		newParent = g.Trunk
	}
	kids := g.Children[target]
	for _, child := range kids {
		cm := g.Meta[child]
		cm.Parent = newParent
		if err := stack.WriteMeta(child, cm); err != nil {
			return err
		}
	}
	if err := stack.DeleteMeta(target); err != nil {
		return err
	}
	delete(g.Meta, target)

	fmt.Printf("Untracked %s.\n", target)
	if len(kids) > 0 {
		fmt.Printf("Re-parented %d child branch(es) to %s; run 'st restack' to realign.\n", len(kids), newParent)
	}
	return nil
}

// untrackStale untracks branches whose PR is closed or merged, or which were
// pushed and are now gone from origin, after listing them for confirmation.
func untrackStale(in io.Reader, yes bool) error {
	hasOrigin := gitx.OK("remote", "get-url", "origin")
	if hasOrigin {
		if err := gitx.RunIO("fetch", "--prune", "--quiet", "origin"); err != nil {
			return err
		}
	}
	g, err := stack.BuildGraph()
	if err != nil {
		return err
	}

	stale := staleBranches(g, hasOrigin)
	if len(stale) == 0 {
		fmt.Println("No stale branches.")
		return nil
	}
	fmt.Println("Stale tracked branches:")
	for _, s := range stale {
		fmt.Printf("  %s\t%s\n", s.branch, s.reason)
	}
	if !yes && !confirm(in, fmt.Sprintf("Untrack these %d branch(es)? Your git branches stay. [y/N] ", len(stale))) {
		fmt.Println("Nothing untracked.")
		return nil
	}

	for _, s := range stale {
		if err := untrackOne(g, s.branch); err != nil {
			return err
		}
	}
	return nil
}

type staleBranch struct{ branch, reason string }

func staleBranches(g *stack.Graph, hasOrigin bool) []staleBranch {
	var f forge.Forge
	if hasOrigin {
		if token, err := auth.ResolveToken(auth.DefaultHost); err == nil {
			if originURL, err := gitx.Run("remote", "get-url", "origin"); err == nil {
				f, _ = newForge(originURL, token)
			}
		}
	}

	var stale []staleBranch
	for _, b := range g.Order {
		m := g.Meta[b]
		if m.PR == 0 {
			continue
		}
		if f != nil {
			if state, err := f.PRState(m.PR); err == nil && (state == "closed" || state == "merged") {
				stale = append(stale, staleBranch{b, fmt.Sprintf("PR #%d %s", m.PR, state)})
				continue
			}
		}
		if hasOrigin && !gitx.RemoteBranchExists(b) {
			stale = append(stale, staleBranch{b, "deleted from origin"})
		}
	}
	return stale
}

func confirm(in io.Reader, prompt string) bool {
	fmt.Print(prompt)
	answer, _ := bufio.NewReader(in).ReadString('\n')
	answer = strings.ToLower(strings.TrimSpace(answer))
	return answer == "y" || answer == "yes"
}

// untrackBulk removes Stitch metadata for the whole current thread, or for every
// tracked branch (all). Git branches and commits are left intact.
func untrackBulk(all bool) error {
	var names []string
	if all {
		tracked, err := stack.ListTracked()
		if err != nil {
			return err
		}
		names = tracked
	} else {
		g, err := stack.BuildGraph()
		if err != nil {
			return err
		}
		cur, err := gitx.CurrentBranch()
		if err != nil {
			return err
		}
		set := map[string]bool{}
		for _, b := range g.Ancestors(cur) {
			set[b] = true
		}
		for _, b := range g.Descendants(cur) {
			set[b] = true
		}
		for b := range set {
			names = append(names, b)
		}
	}
	if len(names) == 0 {
		fmt.Println("No tracked branches to untrack.")
		return nil
	}
	sort.Strings(names)
	for _, b := range names {
		if err := stack.DeleteMeta(b); err != nil {
			return err
		}
	}
	scope := "the current thread"
	if all {
		scope = "all threads"
	}
	fmt.Printf("Untracked %d branch(es) from %s. Your git branches and commits are untouched.\n", len(names), scope)
	return nil
}
