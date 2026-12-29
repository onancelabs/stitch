// Package gitx wraps the git CLI. Every invocation goes through exec.Command
// with a separate argv — never a shell — which closes the argument-injection
// vector for user-supplied input.
package gitx

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// Run runs git with the given args and returns trimmed stdout. On failure the
// error includes git's stderr so messages are actionable.
func Run(args ...string) (string, error) {
	cmd := exec.Command("git", args...)
	var out, errb bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &errb
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(errb.String())
		if msg == "" {
			msg = err.Error()
		}
		return strings.TrimSpace(out.String()), fmt.Errorf("git %s: %s", strings.Join(args, " "), msg)
	}
	return strings.TrimSpace(out.String()), nil
}

// RunIO runs git inheriting the parent's stdio. Used for commands that may open
// an editor or show progress/conflicts (commit, rebase, checkout, fetch).
func RunIO(args ...string) error {
	cmd := exec.Command("git", args...)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	cmd.Stdin = os.Stdin
	return cmd.Run()
}

// RunInput runs git feeding the given string on stdin and returns stdout.
func RunInput(stdin string, args ...string) (string, error) {
	cmd := exec.Command("git", args...)
	cmd.Stdin = strings.NewReader(stdin)
	var out, errb bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &errb
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("git %s: %s", strings.Join(args, " "), strings.TrimSpace(errb.String()))
	}
	return strings.TrimSpace(out.String()), nil
}

// OK runs git purely for its exit status (used for predicate queries).
func OK(args ...string) bool {
	return exec.Command("git", args...).Run() == nil
}

// CurrentBranch returns the checked-out branch name, or an error if HEAD is
// detached.
func CurrentBranch() (string, error) {
	b, err := Run("symbolic-ref", "--quiet", "--short", "HEAD")
	if err != nil || b == "" {
		return "", fmt.Errorf("HEAD is detached. Check out a branch first")
	}
	return b, nil
}

// RevParse resolves a ref to its object id.
func RevParse(ref string) (string, error) {
	return Run("rev-parse", "--verify", ref)
}

func BranchExists(name string) bool {
	return OK("show-ref", "--verify", "--quiet", "refs/heads/"+name)
}

func MergeBase(a, b string) (string, error) {
	return Run("merge-base", a, b)
}

// IsClean reports whether the working tree and index have no changes.
func IsClean() (bool, error) {
	out, err := Run("status", "--porcelain")
	if err != nil {
		return false, err
	}
	return out == "", nil
}

// HasStaged reports whether there are staged (indexed) changes ready to commit.
func HasStaged() bool {
	// `git diff --cached --quiet` exits non-zero when there are staged changes.
	return !OK("diff", "--cached", "--quiet")
}

// FirstCommit returns the subject and body of the oldest commit on branch
// that is not on any of the excluded refs — the commit that started the change.
// Both are empty when the branch has no commits of its own.
func FirstCommit(branch string, exclude ...string) (subject, body string) {
	args := []string{"rev-list", "--reverse", branch}
	for _, e := range exclude {
		args = append(args, "^"+e)
	}
	shas, err := Run(append(args, "--")...)
	if err != nil || shas == "" {
		return "", ""
	}
	first := strings.SplitN(shas, "\n", 2)[0]
	full, err := Run("log", "-1", "--format=%B", first)
	if err != nil {
		return "", ""
	}
	parts := strings.SplitN(full, "\n", 2)
	subject = strings.TrimSpace(parts[0])
	if len(parts) > 1 {
		body = strings.TrimSpace(parts[1])
	}
	return subject, body
}

// AheadBehind returns how many commits branch has that upstream lacks (ahead)
// and how many upstream has that branch lacks (behind).
func AheadBehind(upstream, branch string) (ahead, behind int, err error) {
	out, err := Run("rev-list", "--left-right", "--count", upstream+"..."+branch)
	if err != nil {
		return 0, 0, err
	}
	if _, err := fmt.Sscanf(out, "%d %d", &behind, &ahead); err != nil {
		return 0, 0, fmt.Errorf("unexpected rev-list output %q", out)
	}
	return ahead, behind, nil
}

// RunIn runs git inside dir (git -C dir ...) and returns trimmed stdout.
func RunIn(dir string, args ...string) (string, error) {
	return Run(append([]string{"-C", dir}, args...)...)
}

// RunIOCapture runs git inheriting stdout while teeing stderr, so callers can
// both show git's progress and inspect why it failed. env adds variables.
func RunIOCapture(env []string, args ...string) (stderr string, err error) {
	cmd := exec.Command("git", args...)
	var errb bytes.Buffer
	cmd.Stdout = os.Stdout
	cmd.Stderr = io.MultiWriter(os.Stderr, &errb)
	cmd.Env = append(os.Environ(), env...)
	err = cmd.Run()
	return errb.String(), err
}

// WorktreeOf returns the path of another worktree that has branch checked out.
// ok is false when the branch is checked out nowhere, or only here.
func WorktreeOf(branch string) (path string, ok bool) {
	out, err := Run("worktree", "list", "--porcelain")
	if err != nil {
		return "", false
	}
	here, _ := Run("rev-parse", "--show-toplevel")
	for _, block := range strings.Split(out, "\n\n") {
		var wt, head string
		for _, line := range strings.Split(block, "\n") {
			if p, found := strings.CutPrefix(line, "worktree "); found {
				wt = p
			}
			if b, found := strings.CutPrefix(line, "branch "); found {
				head = b
			}
		}
		if head == "refs/heads/"+branch && !samePath(wt, here) {
			return wt, true
		}
	}
	return "", false
}

func samePath(a, b string) bool {
	ra, errA := filepath.EvalSymlinks(a)
	rb, errB := filepath.EvalSymlinks(b)
	if errA != nil || errB != nil {
		return a == b
	}
	return ra == rb
}

// IsCleanIn reports whether the worktree at dir has no uncommitted changes and
// no rebase, merge, cherry-pick or revert paused in it.
func IsCleanIn(dir string) bool {
	out, err := RunIn(dir, "status", "--porcelain")
	if err != nil || out != "" {
		return false
	}
	markers, err := GitPathsIn(dir, "rebase-merge", "rebase-apply", "MERGE_HEAD", "CHERRY_PICK_HEAD", "REVERT_HEAD")
	if err != nil {
		return false
	}
	for _, p := range markers {
		if _, err := os.Stat(p); err == nil {
			return false
		}
	}
	return true
}

// Worktrees returns the path of every worktree of the repository, this one
// included.
func Worktrees() ([]string, error) {
	out, err := Run("worktree", "list", "--porcelain")
	if err != nil {
		return nil, err
	}

	var paths []string
	for _, line := range strings.Split(out, "\n") {
		if p, found := strings.CutPrefix(line, "worktree "); found {
			paths = append(paths, p)
		}
	}
	return paths, nil
}

// GitPathsIn resolves each rel inside the git dir of the worktree at dir, as
// absolute paths in the same order. Per-worktree files such as rebase state
// resolve to that worktree's own git dir.
func GitPathsIn(dir string, rels ...string) ([]string, error) {
	args := []string{"rev-parse"}
	for _, rel := range rels {
		args = append(args, "--git-path", rel)
	}
	out, err := RunIn(dir, args...)
	if err != nil {
		return nil, err
	}

	paths := strings.Split(out, "\n")
	for i, p := range paths {
		if !filepath.IsAbs(p) {
			paths[i] = filepath.Join(dir, p)
		}
	}
	return paths, nil
}

// RemoteBranchExists reports whether origin/<branch> is known locally.
func RemoteBranchExists(branch string) bool {
	return OK("show-ref", "--verify", "--quiet", "refs/remotes/origin/"+branch)
}
