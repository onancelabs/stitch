package stack

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/onancelabs/stitch/internal/gitx"
)

// UndoPoint is every tracked branch's tip and metadata just before an
// operation rewrote them, so 'st undo' can put them back.
type UndoPoint struct {
	Op       string           `json:"op"`
	Time     time.Time        `json:"time"`
	Branches []BranchSnapshot `json:"branches"`
	// After maps each snapshot branch to the tip the operation left it at, ""
	// for a deleted branch. It is nil until the operation completes.
	After map[string]string `json:"after,omitempty"`
}

// BranchSnapshot is one tracked branch inside an UndoPoint. An empty Tip marks
// a branch that did not exist, so restoring the point deletes it.
type BranchSnapshot struct {
	Name string      `json:"name"`
	Tip  string      `json:"tip"`
	Meta *BranchMeta `json:"meta"`
}

// Absent reports whether the branch did not exist when the point was saved.
func (b BranchSnapshot) Absent() bool { return b.Tip == "" }

// Backup refs keep snapshot tips reachable, so gc never prunes a commit that
// only the undo point still names.
const backupRefPrefix = "refs/stitch-backup/"

// SaveUndoPoint records every tracked branch as the single undo point,
// replacing the previous one. Each name in absent is recorded as a branch that
// does not exist, so restoring the point deletes it again.
func SaveUndoPoint(op string, absent ...string) error {
	branches, err := snapshotTrackedBranches()
	if err != nil {
		return err
	}
	for _, name := range absent {
		branches = append(branches, BranchSnapshot{Name: name})
	}

	if err := pointBackupRefsAt(branches); err != nil {
		return err
	}

	return writeUndoPoint(&UndoPoint{Op: op, Time: time.Now(), Branches: branches})
}

// RecordUndoAfterTips stores the tips the last operation left behind, once.
// It waits while a restack is paused anywhere, since that operation has not finished.
func RecordUndoAfterTips() error {
	point, err := LoadUndoPoint()
	if err != nil || point == nil || point.After != nil {
		return err
	}
	if _, paused := PausedRestackWorktree(); paused {
		return nil
	}

	point.After = map[string]string{}
	for _, b := range point.Branches {
		point.After[b.Name] = BranchTip(b.Name)
	}
	return writeUndoPoint(point)
}

// BranchTip returns the commit branch points at, or "" when it does not exist.
func BranchTip(name string) string {
	if !gitx.BranchExists(name) {
		return ""
	}
	tip, _ := gitx.RevParse("refs/heads/" + name)
	return tip
}

// LoadUndoPoint returns the saved undo point, or nil when there is none.
func LoadUndoPoint() (*UndoPoint, error) {
	p, err := undoPath()
	if err != nil {
		return nil, err
	}

	b, err := os.ReadFile(p)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}

	var point UndoPoint
	if err := json.Unmarshal(b, &point); err != nil {
		return nil, err
	}
	return &point, nil
}

func snapshotTrackedBranches() ([]BranchSnapshot, error) {
	names, err := ListTracked()
	if err != nil {
		return nil, err
	}

	var branches []BranchSnapshot
	for _, name := range names {
		if !gitx.BranchExists(name) {
			continue
		}
		tip, err := gitx.RevParse("refs/heads/" + name)
		if err != nil {
			return nil, err
		}
		m, err := ReadMeta(name)
		if err != nil {
			return nil, err
		}
		branches = append(branches, BranchSnapshot{Name: name, Tip: tip, Meta: m})
	}
	return branches, nil
}

// pointBackupRefsAt deletes stale backup refs before writing new ones, since
// a leftover refs/stitch-backup/feat would block refs/stitch-backup/feat/a.
func pointBackupRefsAt(branches []BranchSnapshot) error {
	keep := map[string]bool{}
	for _, b := range branches {
		keep[backupRefPrefix+b.Name] = !b.Absent()
	}

	existing, err := gitx.Run("for-each-ref", "--format=%(refname)", backupRefPrefix)
	if err != nil {
		return err
	}
	for _, ref := range strings.Fields(existing) {
		if keep[ref] {
			continue
		}
		if _, err := gitx.Run("update-ref", "-d", ref); err != nil {
			return err
		}
	}

	for _, b := range branches {
		if b.Absent() {
			continue
		}
		if _, err := gitx.Run("update-ref", backupRefPrefix+b.Name, b.Tip); err != nil {
			return err
		}
	}
	return nil
}

func writeUndoPoint(point *UndoPoint) error {
	p, err := undoPath()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return err
	}
	b, err := json.MarshalIndent(point, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(p, b, 0o644)
}

// undoPath lives in the common git dir because branches and the backup refs
// are shared by every worktree, so a per-worktree undo point would go stale.
func undoPath() (string, error) {
	common, err := gitx.Run("rev-parse", "--git-common-dir")
	if err != nil {
		return "", err
	}
	abs, err := filepath.Abs(common)
	if err != nil {
		return "", err
	}
	return filepath.Join(abs, "stitch", "undo.json"), nil
}
