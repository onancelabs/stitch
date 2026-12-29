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
	var fromPRs bool
	cmd := &cobra.Command{
		Use:   "track",
		Short: "Track the current branch, or rebuild a stack from its open PRs",
		Long: `Start tracking the current branch, such as one you made with plain git, so
Stitch can restack, submit and merge it with the rest of its stack.

The parent is -p when you give it. Otherwise it is the base of the branch's
open PR, when a GitHub token lets Stitch look one up, and trunk when not. A
branch with an open PR also gets its PR number, and track refuses a -p that
differs from the PR's base. A parent that only exists on origin is created
locally first.

On a branch that is already tracked, -p re-parents it. The next 'st restack'
moves only the branch's own commits onto the new parent. track never pushes
and never changes a PR. Use 'st untrack' to stop tracking a branch.

--from-prs rebuilds the whole stack that contains the current branch from its
open PRs on GitHub. Use it in a fresh clone or on another machine, where Stitch
has no stack metadata yet. It fetches origin, follows the current branch's PR
base down to the first branch without an open PR (usually trunk), and then adds
every open PR based on a branch in that chain. Each branch gets its PR's base as
its parent and its PR number. It creates local branches for the ones that only
exist on origin, and ignores PRs from forks. A branch that is already tracked on
the same parent keeps its recorded base. --from-prs needs a GitHub token (see
'st auth') and can't be combined with -p.`,
		Example: `  # Track a hand-made branch on top of trunk, or on another branch
  st track
  st track -p feat/model

  # Pick up a stack on another machine: check out any branch in it, then
  git checkout feat/api
  st track --from-prs`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if fromPRs && parent != "" {
				return fmt.Errorf("--from-prs takes each parent from its PR's base, so it can't be combined with -p")
			}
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
			if fromPRs {
				return trackFromPRs(cmd.OutOrStdout(), cur, trunk)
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
	cmd.Flags().StringVarP(&parent, "parent", "p", "", "parent branch (default: the base of the branch's open PR, else trunk)")
	cmd.Flags().BoolVar(&fromPRs, "from-prs", false, "rebuild the current branch's whole stack from its open PRs on GitHub")
	return cmd
}

// trackFromPRs records every branch in cur's stack from the open PRs on the
// code host, then prints the stack.
func trackFromPRs(w io.Writer, cur, trunk string) error {
	f, err := originForge()
	if err != nil {
		return err
	}
	if err := gitx.RunIO("fetch", "--quiet", "origin"); err != nil {
		return err
	}
	prs, err := f.ListOpenPRs()
	if err != nil {
		return err
	}

	stackPRs, err := openPRStackOf(cur, trunk, prs)
	if err != nil {
		return err
	}
	if len(stackPRs) == 0 {
		return fmt.Errorf("%s has no open PR, and no open PR is based on it. Check out a branch that has one, or track this branch with 'st track -p <parent>'", cur)
	}

	for _, pr := range stackPRs {
		if err := recordPRBranch(pr); err != nil {
			return err
		}
	}

	g, err := stack.BuildGraph()
	if err != nil {
		return err
	}
	printStack(w, g, cur, false)
	return nil
}

// originForge connects to the code host behind origin.
func originForge() (forge.Forge, error) {
	originURL, err := gitx.Run("remote", "get-url", "origin")
	if err != nil {
		return nil, fmt.Errorf("no 'origin' remote: %v", err)
	}
	token, err := auth.ResolveToken(auth.DefaultHost)
	if err != nil {
		return nil, err
	}
	return newForge(originURL, token)
}

// openPRStackOf returns the PRs in cur's stack, parents before children: cur's
// chain of PR bases down to the first base without a PR, then every PR stacked
// on a branch in that chain. Trunk is always a base, never a stack member.
func openPRStackOf(cur, trunk string, prs []forge.OpenPR) ([]forge.OpenPR, error) {
	byHead := map[string]forge.OpenPR{}
	byBase := map[string][]forge.OpenPR{}
	for _, pr := range prs {
		if _, dup := byHead[pr.Head]; dup || pr.Head == trunk {
			continue
		}
		byHead[pr.Head] = pr
		byBase[pr.Base] = append(byBase[pr.Base], pr)
	}

	var stackPRs []forge.OpenPR
	inStack := map[string]bool{}
	for b := cur; ; {
		pr, ok := byHead[b]
		if !ok {
			break
		}
		if inStack[b] {
			return nil, fmt.Errorf("the open PRs from %s form a loop of bases at %s. Fix the PR bases on GitHub first", cur, b)
		}
		stackPRs = append([]forge.OpenPR{pr}, stackPRs...)
		inStack[b] = true
		b = pr.Base
	}

	queue := []string{cur}
	for _, pr := range stackPRs {
		queue = append(queue, pr.Head)
	}
	for len(queue) > 0 {
		b := queue[0]
		queue = queue[1:]
		for _, child := range byBase[b] {
			if inStack[child.Head] {
				continue
			}
			inStack[child.Head] = true
			stackPRs = append(stackPRs, child)
			queue = append(queue, child.Head)
		}
	}
	return stackPRs, nil
}

// recordPRBranch tracks the PR's head on its base, with the PR's number and
// state, creating either branch from origin when it is missing locally.
func recordPRBranch(pr forge.OpenPR) error {
	if err := ensureLocalBranch(pr.Base); err != nil {
		return err
	}
	if err := ensureLocalBranch(pr.Head); err != nil {
		return err
	}

	m, err := metaForPRBase(pr.Head, pr.Base)
	if err != nil {
		return err
	}
	m.PR = pr.Num
	m.PRState = "open"
	if pr.Draft {
		m.PRState = "draft"
	}
	return stack.WriteMeta(pr.Head, m)
}

// metaForPRBase keeps a tracked branch's metadata as it is when its parent
// already matches the PR's base, so a pending restack still has its old base.
func metaForPRBase(branch, base string) (*stack.BranchMeta, error) {
	if stack.IsTracked(branch) {
		existing, err := stack.ReadMeta(branch)
		if err != nil {
			return nil, err
		}
		if existing.Parent == base {
			return existing, nil
		}
	}
	return metaForParent(branch, base)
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
		return fmt.Errorf("branch %q does not exist locally or on origin", name)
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
		Short: "Stop tracking branches (the git branches stay)",
		Long: `Stop tracking branches. Only Stitch's metadata goes: your git branches and
commits stay as they are.

With no flag, untrack removes the named branch, or the current branch, and
moves its children onto its parent. --thread untracks the whole current stack
(Stitch calls a stack a thread). --all untracks every tracked branch.

--stale fetches origin and lists the branches whose PR closed or merged, or
whose pushed branch is gone from origin, then asks before it untracks them.
-y skips the question. Checking PR states needs a GitHub token. Without one,
--stale only finds branches that are gone from origin.

untrack saves no undo point and never touches the remote. To track branches
again, run 'st track', 'st track --from-prs' or 'st init --from-graphite'.
Use 'st delete' to remove the git branch as well.`,
		Example: `  st untrack old-spike
  st untrack --thread
  st untrack --stale -y`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := gitx.RequireRepo(); err != nil {
				return err
			}
			if (all || thread || stale) && len(args) > 0 {
				return fmt.Errorf("--all, --thread and --stale take no branch argument")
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
	cmd.Flags().BoolVar(&thread, "thread", false, "untrack the whole current stack")
	cmd.Flags().BoolVar(&stale, "stale", false, "untrack branches whose PR was closed or merged, or whose remote branch is gone")
	cmd.Flags().BoolVarP(&yes, "yes", "y", false, "with --stale, untrack without asking")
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
		fmt.Printf("Re-parented %d child branch(es) to %s. Run 'st restack' to realign them.\n", len(kids), newParent)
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
