package stack

import (
	"fmt"
	"sort"

	"github.com/onancelabs/stitch/internal/gitx"
)

// Graph is the in-memory stack model built from branch metadata.
type Graph struct {
	Trunk    string
	Meta     map[string]*BranchMeta // tracked branch -> metadata
	Children map[string][]string    // branch -> sorted child branches
	Order    []string               // tracked branches, parents before children
}

func BuildGraph() (*Graph, error) {
	trunk, err := gitx.TrunkName()
	if err != nil {
		return nil, err
	}
	tracked, err := ListTracked()
	if err != nil {
		return nil, err
	}
	g := &Graph{Trunk: trunk, Meta: map[string]*BranchMeta{}, Children: map[string][]string{}}
	for _, b := range tracked {
		m, err := ReadMeta(b)
		if err != nil {
			return nil, err
		}
		g.Meta[b] = m
	}
	if err := g.dropDeletedBranches(); err != nil {
		return nil, err
	}
	for b, m := range g.Meta {
		g.Children[m.Parent] = append(g.Children[m.Parent], b)
	}
	for k := range g.Children {
		sort.Strings(g.Children[k])
	}
	order, err := g.topo()
	if err != nil {
		return nil, err
	}
	g.Order = order
	return g, nil
}

// dropDeletedBranches forgets tracked branches deleted with plain git and hands
// their children to the nearest surviving ancestor. A child keeps its recorded
// parentRev, which is still the right old base for its next restack.
func (g *Graph) dropDeletedBranches() error {
	gone := map[string]bool{}
	for b := range g.Meta {
		if !gitx.BranchExists(b) {
			gone[b] = true
		}
	}
	if len(gone) == 0 {
		return nil
	}

	for b, m := range g.Meta {
		if gone[b] {
			continue
		}
		p := m.Parent
		for seen := map[string]bool{}; gone[p] && !seen[p]; p = g.Meta[p].Parent {
			seen[p] = true
		}
		if p != m.Parent {
			m.Parent = p
			if err := WriteMeta(b, m); err != nil {
				return err
			}
		}
	}

	for b := range gone {
		delete(g.Meta, b)
		if err := DeleteMeta(b); err != nil {
			return err
		}
	}
	return nil
}

// topo returns tracked branches in an order where every parent precedes its
// children, and reports cycles. Roots are trunk plus any parent that is not
// itself a tracked branch (so stacks rooted off a non-trunk branch still work).
func (g *Graph) topo() ([]string, error) {
	roots := g.Roots()

	visited := map[string]bool{}
	var order []string
	queue := append([]string{}, roots...)
	for len(queue) > 0 {
		n := queue[0]
		queue = queue[1:]
		for _, c := range g.Children[n] {
			if visited[c] {
				return nil, fmt.Errorf("cycle detected in stack metadata at %q", c)
			}
			visited[c] = true
			order = append(order, c)
			queue = append(queue, c)
		}
	}
	for b := range g.Meta {
		if !visited[b] {
			return nil, fmt.Errorf("cycle detected in stack metadata involving %q", b)
		}
	}
	return order, nil
}

// Roots returns the branches stacks are based on: trunk first, then any
// untracked branch that a tracked branch names as its parent.
func (g *Graph) Roots() []string {
	var others []string
	seen := map[string]bool{g.Trunk: true}
	for _, m := range g.Meta {
		if _, tracked := g.Meta[m.Parent]; !tracked && !seen[m.Parent] {
			seen[m.Parent] = true
			others = append(others, m.Parent)
		}
	}
	sort.Strings(others)
	return append([]string{g.Trunk}, others...)
}

// Ancestors returns branch plus its tracked ancestors, nearest first, stopping
// at the first non-tracked parent (trunk or an external root).
func (g *Graph) Ancestors(branch string) []string {
	var out []string
	cur := branch
	for {
		m, ok := g.Meta[cur]
		if !ok {
			break
		}
		out = append(out, cur)
		cur = m.Parent
	}
	return out
}

// Descendants returns all branches stacked above branch (pre-order).
func (g *Graph) Descendants(branch string) []string {
	var out []string
	var walk func(n string)
	walk = func(n string) {
		for _, c := range g.Children[n] {
			out = append(out, c)
			walk(c)
		}
	}
	walk(branch)
	return out
}

// NeedsRestack reports whether a tracked branch is no longer sitting on its
// parent's current tip.
func (g *Graph) NeedsRestack(branch string) bool {
	m, ok := g.Meta[branch]
	if !ok {
		return false
	}
	tip, err := gitx.RevParse(m.Parent)
	if err != nil {
		return false
	}
	return tip != m.ParentRev
}

// Stack is one stack's restack work: its base branch (topmost tracked ancestor)
// and the ops to replay, in topological order (parents before children).
type Stack struct {
	Base string
	Ops  []Op
}

// StackBase returns the topmost tracked ancestor of branch — the branch whose
// parent is trunk or an untracked root. It is the identity of the stack that
// branch belongs to. Returns "" when branch is not tracked.
func (g *Graph) StackBase(branch string) string {
	anc := g.Ancestors(branch)
	if len(anc) == 0 {
		return ""
	}
	return anc[len(anc)-1]
}

// PartitionForSync splits the tracked branches into the stack containing cur and
// all other stacks. currentOps holds the cur stack's ops in topological order;
// others holds each remaining stack (in first-seen, i.e. topological, order).
// When cur is trunk or untracked there is no current stack: currentOps is nil
// and every stack appears in others.
func (g *Graph) PartitionForSync(cur string) (others []Stack, currentOps []Op) {
	currentBase := g.StackBase(cur)
	byBase := map[string][]Op{}
	var order []string
	for _, b := range g.Order {
		m := g.Meta[b]
		op := Op{Branch: b, Parent: m.Parent, OldBase: m.ParentRev}
		base := g.StackBase(b)
		if currentBase != "" && base == currentBase {
			currentOps = append(currentOps, op)
			continue
		}
		if _, seen := byBase[base]; !seen {
			order = append(order, base)
		}
		byBase[base] = append(byBase[base], op)
	}
	for _, base := range order {
		others = append(others, Stack{Base: base, Ops: byBase[base]})
	}
	return others, currentOps
}
