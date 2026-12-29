package cli

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"

	"github.com/spf13/cobra"

	"github.com/onancelabs/stitch/internal/auth"
	"github.com/onancelabs/stitch/internal/gitx"
	"github.com/onancelabs/stitch/internal/stack"
)

func newLogCmd() *cobra.Command {
	var remote, all, asJSON bool
	cmd := &cobra.Command{
		Use:     "log",
		Aliases: []string{"ls"},
		Short:   "Show the current stack as a tree, or every stack with --all",
		Long: `Show the current stack as a tree, top of stack first, with each branch's PR
number and state, how far it is ahead (↑) or behind (↓) origin, and whether it
needs a restack. The current branch is marked ●. On trunk or an untracked
branch, log shows every stack. --all always shows every stack.

PR states and ahead/behind counts come from the last fetch and the last
command that talked to GitHub. --remote fetches origin and refreshes the PR
states first, which needs a GitHub token. log never changes a branch.

--json prints the same branches as one JSON array on stdout, in the tree's
top-down order, for scripts and agents. Notes go to stderr, so stdout always
parses as JSON. Each element describes one tracked branch:

  branch        the branch name
  parent        its parent branch
  stackBase     the bottom tracked branch of its stack, whose parent is trunk
                or another untracked base
  pr            its PR number, left out when it has no PR
  prState       the last PR state seen: draft, open, closed or merged
                (refresh with --remote), left out when unknown
  current       true for the checked-out branch
  needsRestack  true when the branch no longer sits on its parent's tip
  onRemote      true when origin/<branch> exists, as of the last fetch
  pushed        true when the local branch and origin/<branch> point at the
                same commit
  worktree      the path of another worktree that has the branch checked out,
                left out otherwise`,
		Example: `  st log
  st log --all --remote
  st log --json | jq -r '.[] | select(.needsRestack) | .branch'`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := gitx.RequireRepo(); err != nil {
				return err
			}
			notes := cmd.OutOrStdout()
			if asJSON {
				notes = cmd.ErrOrStderr()
			}
			if remote {
				if err := refreshPRStates(notes); err != nil {
					return err
				}
			}
			g, err := stack.BuildGraph()
			if err != nil {
				return err
			}
			cur, _ := gitx.CurrentBranch()
			if asJSON {
				return printStackJSON(cmd.OutOrStdout(), g, cur, all)
			}
			printStack(cmd.OutOrStdout(), g, cur, all)
			return nil
		},
	}
	cmd.Flags().BoolVar(&remote, "remote", false, "fetch origin and refresh PR states from GitHub first (needs a token)")
	cmd.Flags().BoolVar(&all, "all", false, "show every tracked stack, not just the current one")
	cmd.Flags().BoolVar(&asJSON, "json", false, "print the branches as a JSON array (fields listed in the help)")
	return cmd
}

// refreshPRStates fetches origin (so ahead/behind is current) and re-reads the
// state of every PR in the stack, updating the per-branch cache.
func refreshPRStates(w io.Writer) error {
	originURL, err := gitx.Run("remote", "get-url", "origin")
	if err != nil {
		return fmt.Errorf("no 'origin' remote: %v", err)
	}
	token, err := auth.ResolveToken(auth.DefaultHost)
	if err != nil {
		return err // already hints at 'st auth'
	}
	f, err := newForge(originURL, token)
	if err != nil {
		return err
	}
	if err := gitx.RunIO("fetch", "--prune", "origin"); err != nil {
		return err
	}
	g, err := stack.BuildGraph()
	if err != nil {
		return err
	}
	for _, b := range g.Order {
		m := g.Meta[b]
		if m.PR == 0 {
			continue
		}
		state, err := f.PRState(m.PR)
		if err != nil {
			fmt.Fprintf(w, "Note: could not refresh #%d (%s): %v\n", m.PR, b, err)
			continue
		}
		if state != m.PRState {
			m.PRState = state
			if err := stack.WriteMeta(b, m); err != nil {
				return err
			}
		}
	}
	return nil
}

// printStack prints the current stack, or every stack when all is set or the
// current branch isn't tracked (on trunk, say).
func printStack(w io.Writer, g *stack.Graph, cur string, all bool) {
	for _, row := range stackRows(g, cur, all) {
		node := row.branch
		marker := "○"
		if node == cur {
			marker = "●"
		}
		label := node
		if node == g.Trunk {
			label += " (trunk)"
		}
		extra := ""
		m, tracked := g.Meta[node]
		if tracked && m.PR != 0 {
			extra += fmt.Sprintf("  #%d", m.PR)
			if m.PRState != "" {
				extra += " " + m.PRState
			}
		}
		if tracked || node == g.Trunk {
			if s := remoteSync(node); s != "" {
				extra += " " + s
			}
		}
		if tracked && g.NeedsRestack(node) {
			extra += "  (needs restack)"
		}
		fmt.Fprintf(w, "%s%s %s%s\n", strings.Repeat("  ", row.depth), marker, label, extra)
	}
}

type stackRow struct {
	branch string
	depth  int
}

// stackRows returns the branches log shows, top of stack first, including the
// untracked bases the stacks sit on.
func stackRows(g *stack.Graph, cur string, all bool) []stackRow {
	shown := currentStackSet(g, cur)
	if all {
		shown = nil
	}

	var rows []stackRow
	var rec func(node string, depth int)
	rec = func(node string, depth int) {
		kids := g.Children[node]
		// Print children (higher in the stack) above their parent.
		for i := len(kids) - 1; i >= 0; i-- {
			if shown == nil || shown[kids[i]] {
				rec(kids[i], depth+1)
			}
		}
		rows = append(rows, stackRow{node, depth})
	}

	roots := g.Roots()
	if shown != nil {
		roots = []string{g.Meta[g.StackBase(cur)].Parent}
	}
	for _, r := range roots {
		rec(r, 0)
	}
	return rows
}

type logEntry struct {
	Branch       string `json:"branch"`
	Parent       string `json:"parent"`
	StackBase    string `json:"stackBase"`
	PR           int    `json:"pr,omitempty"`
	PRState      string `json:"prState,omitempty"`
	Current      bool   `json:"current"`
	NeedsRestack bool   `json:"needsRestack"`
	OnRemote     bool   `json:"onRemote"`
	Pushed       bool   `json:"pushed"`
	Worktree     string `json:"worktree,omitempty"`
}

// printStackJSON prints the tracked branches printStack would show as a JSON
// array, in the same order.
func printStackJSON(w io.Writer, g *stack.Graph, cur string, all bool) error {
	entries := []logEntry{}
	for _, row := range stackRows(g, cur, all) {
		m, tracked := g.Meta[row.branch]
		if !tracked {
			continue
		}
		entries = append(entries, logEntryFor(g, row.branch, m, cur))
	}

	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(entries)
}

func logEntryFor(g *stack.Graph, branch string, m *stack.BranchMeta, cur string) logEntry {
	e := logEntry{
		Branch:       branch,
		Parent:       m.Parent,
		StackBase:    g.StackBase(branch),
		PR:           m.PR,
		PRState:      m.PRState,
		Current:      branch == cur,
		NeedsRestack: g.NeedsRestack(branch),
	}

	remoteTip, err := gitx.RevParse("refs/remotes/origin/" + branch)
	if err == nil {
		localTip, _ := gitx.RevParse("refs/heads/" + branch)
		e.OnRemote = true
		e.Pushed = localTip == remoteTip
	}

	if path, ok := gitx.WorktreeOf(branch); ok {
		e.Worktree = path
	}
	return e
}

// currentStackSet returns cur's ancestors and descendants, or nil when cur is
// not tracked.
func currentStackSet(g *stack.Graph, cur string) map[string]bool {
	if _, tracked := g.Meta[cur]; !tracked {
		return nil
	}
	set := map[string]bool{}
	for _, b := range g.Ancestors(cur) {
		set[b] = true
	}
	for _, b := range g.Descendants(cur) {
		set[b] = true
	}
	return set
}

// remoteSync renders "↑n ↓m" vs origin/<branch> (empty when in sync or the
// branch was never pushed). Local-only: reflects the last fetch.
func remoteSync(branch string) string {
	if !gitx.OK("rev-parse", "--verify", "--quiet", "refs/remotes/origin/"+branch) {
		return ""
	}
	ahead, behind, err := gitx.AheadBehind("origin/"+branch, branch)
	if err != nil {
		return ""
	}
	s := ""
	if ahead > 0 {
		s += fmt.Sprintf(" ↑%d", ahead)
	}
	if behind > 0 {
		s += fmt.Sprintf(" ↓%d", behind)
	}
	return strings.TrimPrefix(s, " ")
}
