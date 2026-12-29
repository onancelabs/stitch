package stack

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"

	"github.com/onancelabs/stitch/internal/gitx"
)

// Op is a single branch rebase in a restack plan.
//
// The rebase performed is:  git rebase --onto <NewBase> <OldBase> <Branch>
// where OldBase is the parent revision the branch was previously based on
// (captured up front from metadata) and NewBase is the parent's tip at the
// moment we rebase (computed live, so chained restacks see the updated parent).
type Op struct {
	Branch  string `json:"branch"`
	Parent  string `json:"parent"`
	OldBase string `json:"oldBase"`
	NewBase string `json:"newBase,omitempty"`
}

// State is persisted to .git/stitch/restack.json so a restack
// interrupted by a conflict can be resumed with `st continue`.
type State struct {
	Ops    []Op   `json:"ops"`    // ops[0] is current; remaining follow
	Return string `json:"return"` // branch to check out when finished
}

func statePath() (string, error) {
	return gitx.Path("stitch/restack.json")
}

func saveState(s *State) error {
	p, err := statePath()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return err
	}
	b, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(p, b, 0o644)
}

func LoadState() (*State, error) {
	p, err := statePath()
	if err != nil {
		return nil, err
	}
	return loadStateFrom(p)
}

func loadStateFrom(p string) (*State, error) {
	b, err := os.ReadFile(p)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var s State
	if err := json.Unmarshal(b, &s); err != nil {
		return nil, err
	}
	return &s, nil
}

func clearState() error {
	p, err := statePath()
	if err != nil {
		return err
	}
	if err := os.Remove(p); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

// RebaseInProgress reports whether git has a paused rebase (e.g. a conflict).
func RebaseInProgress() bool {
	for _, d := range []string{"rebase-merge", "rebase-apply"} {
		if p, err := gitx.Path(d); err == nil {
			if fi, err := os.Stat(p); err == nil && fi.IsDir() {
				return true
			}
		}
	}
	return false
}

// PausedRestackWorktree returns a worktree, the current one included, with a
// rebase or a Stitch restack paused in it. Each worktree keeps both in its own git dir.
func PausedRestackWorktree() (string, bool) {
	worktrees, err := gitx.Worktrees()
	if err != nil {
		return "", false
	}
	for _, wt := range worktrees {
		if restackPausedIn(wt) {
			return wt, true
		}
	}
	return "", false
}

func restackPausedIn(wt string) bool {
	paths, err := gitx.GitPathsIn(wt, "stitch/restack.json", "rebase-merge", "rebase-apply")
	if err != nil {
		return false
	}

	if s, err := loadStateFrom(paths[0]); err == nil && s != nil && len(s.Ops) > 0 {
		return true
	}
	for _, rebaseDir := range paths[1:] {
		if fi, err := os.Stat(rebaseDir); err == nil && fi.IsDir() {
			return true
		}
	}
	return false
}

// BuildPlan creates an ordered restack plan for the given target branches,
// using the global topological order so parents are always restacked first.
func BuildPlan(g *Graph, targets map[string]bool, returnBranch string) *State {
	var ops []Op
	for _, b := range g.Order {
		if !targets[b] {
			continue
		}
		m := g.Meta[b]
		ops = append(ops, Op{Branch: b, Parent: m.Parent, OldBase: m.ParentRev})
	}
	return &State{Ops: ops, Return: returnBranch}
}

// runOp replays one op: rebase its branch onto the parent's current tip and
// record the new base. persistBeforeRebase, if non-nil, is invoked after
// NewBase is set but before the rebase runs, so a resumable caller can
// checkpoint. Returns conflicted=true with the rebase left in progress if the
// replay stopped on a conflict; the caller decides whether to pause or abort.
func runOp(o *Op, persistBeforeRebase func() error) (conflicted bool, err error) {
	newBase, err := gitx.RevParse(o.Parent)
	if err != nil {
		return false, fmt.Errorf("parent %s of %s no longer exists", o.Parent, o.Branch)
	}
	if newBase == o.OldBase {
		// Parent hasn't moved relative to the stored base: nothing to replay.
		return false, finalize(o.Branch, o.OldBase)
	}
	fmt.Printf("Restacking %s onto %s...\n", o.Branch, o.Parent)
	o.NewBase = newBase
	if persistBeforeRebase != nil {
		if err := persistBeforeRebase(); err != nil {
			return false, err
		}
	}
	if wt, ok := gitx.WorktreeOf(o.Branch); ok {
		return false, rebaseInWorktree(wt, o)
	}
	if rerr := gitx.RunIO("rebase", "--onto", newBase, o.OldBase, o.Branch); rerr != nil {
		if RebaseInProgress() {
			return true, nil
		}
		return false, fmt.Errorf("failed to restack %s: %v", o.Branch, rerr)
	}
	return false, finalize(o.Branch, newBase)
}

// rebaseInWorktree replays a branch inside the worktree that has it checked
// out, since git refuses to check a branch out twice. A conflict there is
// aborted, so a restack never leaves another worktree mid-rebase.
func rebaseInWorktree(wt string, o *Op) error {
	if !gitx.IsCleanIn(wt) {
		return fmt.Errorf("%s is checked out at %s with uncommitted changes", o.Branch, wt)
	}
	if _, err := gitx.RunIn(wt, "rebase", "--onto", o.NewBase, o.OldBase); err != nil {
		_, _ = gitx.RunIn(wt, "rebase", "--abort")
		return fmt.Errorf("%s conflicted in its worktree %s. Run 'st restack' there", o.Branch, wt)
	}
	return finalize(o.Branch, o.NewBase)
}

// ExecuteRestack runs the plan, persisting progress before each risky step so a
// conflict can be resumed. On conflict it returns a helpful error.
func ExecuteRestack(s *State) error {
	if err := saveState(s); err != nil {
		return err
	}
	for len(s.Ops) > 0 {
		o := &s.Ops[0]
		conflicted, err := runOp(o, func() error { return saveState(s) })
		if err != nil {
			// Only a conflict is resumable, so drop the plan rather than leave
			// a paused restack that 'st continue' cannot finish.
			_ = clearState()
			if s.Return != "" {
				_, _ = gitx.Run("checkout", s.Return)
			}
			return err
		}
		if conflicted {
			return conflictError(o.Branch)
		}
		s.Ops = s.Ops[1:]
		if err := saveState(s); err != nil {
			return err
		}
	}
	ret := s.Return
	if err := clearState(); err != nil {
		return err
	}
	if ret != "" {
		_, _ = gitx.Run("checkout", ret) // best effort: return to where we started
	}
	fmt.Println("Restack complete.")
	return nil
}

// finalize records that a branch is now based on newBase.
func finalize(branch, newBase string) error {
	m, err := ReadMeta(branch)
	if err != nil {
		return err
	}
	m.ParentRev = newBase
	return WriteMeta(branch, m)
}

func conflictError(branch string) error {
	return fmt.Errorf(`restack hit a conflict while replaying %s.
Resolve the conflicted files, run 'git add' on them, then:
    st continue
To cancel the entire restack and return to where you started:
    st abort`, branch)
}

// ContinueRestack resumes after the user resolves a conflict.
func ContinueRestack() error {
	s, err := LoadState()
	if err != nil {
		return err
	}
	if s == nil || len(s.Ops) == 0 {
		return fmt.Errorf("no restack in progress")
	}
	if RebaseInProgress() {
		if err := gitx.RunIO("rebase", "--continue"); err != nil {
			if RebaseInProgress() {
				return fmt.Errorf("still conflicted. Resolve the files, 'git add' them, then run 'st continue'")
			}
			return err
		}
	}
	// The current op's rebase has finished; record its new base.
	o := s.Ops[0]
	nb := o.NewBase
	if nb == "" {
		if nb, err = gitx.RevParse(o.Parent); err != nil {
			return err
		}
	}
	if err := finalize(o.Branch, nb); err != nil {
		return err
	}
	s.Ops = s.Ops[1:]
	return ExecuteRestack(s)
}

// StackFailure records a stack that sync skipped because restacking one of its
// branches failed. Any rebase was aborted, and the stack keeps the progress it
// made before Branch for the user to resolve later.
type StackFailure struct {
	Base   string // the stack's base branch (its topmost tracked ancestor)
	Branch string // the branch whose restack failed
	Reason string
}

// RestackStacksIsolated restacks each stack independently for `st sync`. Stacks
// are processed in order; within a stack, ops run in topological order. If a
// branch fails for any reason, its rebase is aborted, the stack is recorded as
// failed, and processing continues with the next stack. Branches that
// restacked cleanly before the failure keep their progress. It never leaves a
// paused rebase or persisted restack state.
func RestackStacksIsolated(stacks []Stack) []StackFailure {
	var failures []StackFailure
	for _, st := range stacks {
		for i := range st.Ops {
			conflicted, err := runOp(&st.Ops[i], nil)
			if err == nil && !conflicted {
				continue
			}
			reason := "conflict"
			if err != nil {
				reason = err.Error()
			}
			if RebaseInProgress() {
				if aerr := gitx.RunIO("rebase", "--abort"); aerr != nil {
					fmt.Printf("Note: could not abort rebase for %s: %v\n", st.Ops[i].Branch, aerr)
				}
			}
			failures = append(failures, StackFailure{Base: st.Base, Branch: st.Ops[i].Branch, Reason: reason})
			break
		}
	}
	return failures
}

// AbortRestack cancels an in-progress restack and returns to the start branch.
func AbortRestack() error {
	if RebaseInProgress() {
		_ = gitx.RunIO("rebase", "--abort")
	}
	s, _ := LoadState()
	ret := ""
	if s != nil {
		ret = s.Return
	}
	if err := clearState(); err != nil {
		return err
	}
	if ret != "" {
		_, _ = gitx.Run("checkout", ret)
	}
	fmt.Println("Restack aborted.")
	return nil
}
