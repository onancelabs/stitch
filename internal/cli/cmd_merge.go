package cli

import (
	"fmt"
	"slices"

	"github.com/spf13/cobra"

	"github.com/onancelabs/stitch/internal/auth"
	"github.com/onancelabs/stitch/internal/forge"
	"github.com/onancelabs/stitch/internal/gitx"
	"github.com/onancelabs/stitch/internal/stack"
)

var mergeMethods = []string{"squash", "merge", "rebase"}

type mergeOptions struct {
	method string
	noSync bool
}

func newMergeCmd() *cobra.Command {
	var opts mergeOptions
	cmd := &cobra.Command{
		Use:   "merge [branch]",
		Short: "Merge the bottom PR on GitHub after retargeting its children",
		Long: `Merge a PR on GitHub, then sync.

By default, st merges the bottom PR of the current stack. To merge another
branch, pass its name. That branch must sit directly on the stack's base:
trunk, or an untracked base such as next/foo. st refuses a branch that sits on
another open PR, because GitHub would merge it into that PR's branch.

st merge runs these steps:

  1. Retarget each open PR based on the branch onto the branch's own base.
     This includes PRs st does not track.
  2. Merge the PR. GitHub refuses the merge if the PR's head is no longer
     your local tip.
  3. If the merge fails, move the child PRs back onto the branch and report
     GitHub's error.
  4. Run 'st sync': fetch, fast-forward the bases, delete the merged branch
     locally, and restack the current stack. --no-sync skips this step.

Use st merge instead of the merge button on GitHub. When GitHub deletes the
head branch of a merged PR, it can close the child PRs instead of
retargeting them. Recovering a closed child takes a re-push, a reopen and a
retarget. After st has retargeted the children, it is safe for GitHub to
delete the merged branch.

st merge never deletes a remote branch. Before it changes anything, it checks
that you are signed in ('st auth'), that the branch has an open PR that is
not a draft, that the PR's base on GitHub is the branch's parent in the stack,
and that your local branch matches origin. If the branch has no
PR, or has commits that origin does not have, run 'st submit' first. Mark a
draft PR ready for review on GitHub. Unless you pass --no-sync, the working
tree must also be clean.

The merge method comes from --method, then 'git config stitch.mergeMethod',
then squash.`,
		Example: `  st merge                         # squash-merge the bottom PR, then sync
  st merge --method rebase         # rebase-merge it instead
  st merge feat/model --no-sync    # merge feat/model but skip the sync
  git config stitch.mergeMethod merge   # make merge commits the default`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			branch := ""
			if len(args) == 1 {
				branch = args[0]
			}
			return mergeStackBottom(branch, opts)
		},
	}
	cmd.Flags().StringVar(&opts.method, "method", "", "merge method: squash, merge or rebase (default: stitch.mergeMethod, else squash)")
	cmd.Flags().BoolVar(&opts.noSync, "no-sync", false, "skip the sync after the merge and leave local branches as they are")
	return cmd
}

// mergeStackBottom merges the PR of branch (default: the bottom of the current
// stack) after moving its child PRs onto its base, so they survive the merge.
func mergeStackBottom(branch string, opts mergeOptions) error {
	if err := checkMergeCanStart(opts.noSync); err != nil {
		return err
	}
	method, err := resolveMergeMethod(opts.method)
	if err != nil {
		return err
	}
	g, target, err := pickMergeTarget(branch)
	if err != nil {
		return err
	}
	f, err := connectForge()
	if err != nil {
		return err
	}

	m := g.Meta[target]
	if err := checkPRMergeable(f, target, m.PR); err != nil {
		return err
	}
	openPRs, err := f.ListOpenPRs()
	if err != nil {
		return fmt.Errorf("listing open PRs failed: %v", err)
	}
	if err := checkPRBaseMatchesParent(openPRs, target, m); err != nil {
		return err
	}
	headSHA, err := checkPushedToOrigin(target)
	if err != nil {
		return err
	}

	children, err := retargetChildren(f, openPRs, target, m.Parent)
	if err != nil {
		return err
	}
	fmt.Printf("Merging #%d (%s) into %s with %s...\n", m.PR, target, m.Parent, method)
	if err := f.MergePR(m.PR, method, headSHA); err != nil {
		moveChildrenBack(f, children)
		return fmt.Errorf("merging PR #%d failed: %v", m.PR, err)
	}
	fmt.Printf("Merged #%d (%s).\n", m.PR, target)

	if opts.noSync {
		return nil
	}
	if err := syncRepo(false, false); err != nil {
		return fmt.Errorf("PR #%d merged, but the sync after it failed: %v. Fix that, then run 'st sync'", m.PR, err)
	}
	return nil
}

// checkMergeCanStart applies sync's preconditions up front, so a merge never
// lands only for the sync after it to refuse.
func checkMergeCanStart(noSync bool) error {
	if err := gitx.RequireRepo(); err != nil {
		return err
	}
	if err := ensureNoPausedRestack(); err != nil {
		return err
	}
	if noSync {
		return nil
	}

	clean, err := gitx.IsClean()
	if err != nil {
		return err
	}
	if !clean {
		return fmt.Errorf("working tree is dirty, and st merge syncs afterwards. Commit or stash your changes, or pass --no-sync")
	}
	return nil
}

func resolveMergeMethod(flag string) (string, error) {
	method := flag
	if method == "" {
		method, _ = gitx.Run("config", "--get", "stitch.mergeMethod")
	}
	if method == "" {
		method = "squash"
	}
	if !slices.Contains(mergeMethods, method) {
		return "", fmt.Errorf("unknown merge method %q: use squash, merge or rebase", method)
	}
	return method, nil
}

// pickMergeTarget returns the branch to merge: the bottom of the current stack,
// or an explicit branch that sits directly on the stack's base.
func pickMergeTarget(branch string) (*stack.Graph, string, error) {
	explicit := branch != ""
	if !explicit {
		cur, err := gitx.CurrentBranch()
		if err != nil {
			return nil, "", err
		}
		branch = cur
	} else if err := gitx.ValidBranchName(branch); err != nil {
		return nil, "", err
	}

	g, err := stack.BuildGraph()
	if err != nil {
		return nil, "", err
	}
	if branch == g.Trunk {
		return nil, "", fmt.Errorf("check out a branch in your stack, not trunk (%s), or name the branch to merge", g.Trunk)
	}
	m, tracked := g.Meta[branch]
	if !tracked {
		return nil, "", fmt.Errorf("%s isn't tracked by st. Run 'st track' on it first", branch)
	}

	target := g.StackBase(branch)
	if explicit && target != branch {
		return nil, "", fmt.Errorf("%s sits on %s, so GitHub would merge it into %s. %s has to merge first",
			branch, m.Parent, m.Parent, describePR(g, target))
	}
	if g.Meta[target].PR == 0 {
		return nil, "", fmt.Errorf("%s has no PR. Run 'st submit' first", target)
	}
	return g, target, nil
}

func describePR(g *stack.Graph, b string) string {
	if pr := g.Meta[b].PR; pr != 0 {
		return fmt.Sprintf("PR #%d (%s)", pr, b)
	}
	return b
}

func connectForge() (forge.Forge, error) {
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

// checkPRMergeable refuses PRs GitHub can't merge, before any child is moved.
func checkPRMergeable(f forge.Forge, b string, pr int) error {
	state, err := f.PRState(pr)
	if err != nil {
		return fmt.Errorf("looking up PR #%d failed: %v", pr, err)
	}
	switch state {
	case "merged":
		return fmt.Errorf("PR #%d (%s) already merged. Run 'st sync' to clean it up", pr, b)
	case "closed":
		return fmt.Errorf("PR #%d (%s) is closed. Reopen it on GitHub first", pr, b)
	case "draft":
		return fmt.Errorf("PR #%d (%s) is a draft. Mark it ready for review first", pr, b)
	}
	return nil
}

// checkPRBaseMatchesParent refuses when the PR targets another branch on the
// host than the stack says, since GitHub merges into the PR's own base.
func checkPRBaseMatchesParent(openPRs []forge.OpenPR, target string, m *stack.BranchMeta) error {
	for _, pr := range openPRs {
		if pr.Num != m.PR || pr.Base == m.Parent {
			continue
		}
		return fmt.Errorf("PR #%d (%s) targets %s on GitHub, but its parent in the stack is %s. Run 'st submit --retarget' to move the PR onto %s, then merge again",
			pr.Num, target, pr.Base, m.Parent, m.Parent)
	}
	return nil
}

// checkPushedToOrigin returns the branch's tip once it matches origin, so the
// merge lands exactly the commits that were reviewed.
func checkPushedToOrigin(b string) (string, error) {
	refspec := "+refs/heads/" + b + ":refs/remotes/origin/" + b
	if _, err := gitx.Run("fetch", "--quiet", "origin", refspec); err != nil {
		return "", fmt.Errorf("could not fetch %s from origin: %v. Run 'st submit' to push it", b, err)
	}

	local, err := gitx.RevParse("refs/heads/" + b)
	if err != nil {
		return "", err
	}
	remote, err := gitx.RevParse("refs/remotes/origin/" + b)
	if err != nil {
		return "", err
	}
	if local != remote {
		return "", fmt.Errorf("%s differs from origin/%s. Run 'st submit' to push it, then merge again", b, b)
	}
	return local, nil
}

// childPR is an open PR that targets the merging branch, with the base it had
// before the merge moved it.
type childPR struct {
	branch   string
	num      int
	prevBase string
}

// retargetChildren moves every open PR whose base is target onto base,
// including PRs Stitch does not track. If a move fails, the PRs already moved
// go back onto their previous base.
func retargetChildren(f forge.Forge, openPRs []forge.OpenPR, target, base string) ([]childPR, error) {
	var moved []childPR
	for _, pr := range openPRs {
		if pr.Base != target {
			continue
		}

		if err := f.EditPR(pr.Num, forge.PREdit{Base: base}); err != nil {
			moveChildrenBack(f, moved)
			return nil, fmt.Errorf("retargeting PR #%d (%s) onto %s failed: %v", pr.Num, pr.Head, base, err)
		}
		fmt.Printf("Retargeted #%d (%s) from %s to %s.\n", pr.Num, pr.Head, target, base)
		moved = append(moved, childPR{branch: pr.Head, num: pr.Num, prevBase: pr.Base})
	}
	return moved, nil
}

func moveChildrenBack(f forge.Forge, children []childPR) {
	for _, c := range children {
		if err := f.EditPR(c.num, forge.PREdit{Base: c.prevBase}); err != nil {
			fmt.Printf("Could not move #%d (%s) back onto %s: %v. Set its base on GitHub.\n", c.num, c.branch, c.prevBase, err)
			continue
		}
		fmt.Printf("Moved #%d (%s) back onto %s.\n", c.num, c.branch, c.prevBase)
	}
}
