package forge

// Forge is a code host that can manage pull requests for one repository. It is
// exactly what submit/sync/log need today — implement it to add a new host.
type Forge interface {
	// EnsurePR finds an open PR for branch (preferring knownPR), creating it
	// with the given base, title, and body when none exists. It never changes
	// an existing PR: PRInfo.Base reports the base it has, so the caller can
	// decide whether to retarget it.
	EnsurePR(branch, base, title, body string, draft bool, knownPR int) (PRInfo, error)
	// EditPR applies the non-empty fields of edit to the PR.
	EditPR(num int, edit PREdit) error
	// FindOpenPR returns the open PR whose head is branch, with its base. num
	// is 0 when there is none.
	FindOpenPR(branch string) (num int, base string, err error)
	// ListOpenPRs returns every open PR whose head branch is in this repository.
	// PRs from forks are left out.
	ListOpenPRs() ([]OpenPR, error)
	// UpsertStackComment creates or edits the stitch-managed stack comment on a
	// PR. It prefers knownID, falls back to adopting an existing marked comment,
	// then creates one. Returns the live comment ID.
	UpsertStackComment(num int, knownID int64, body string) (id int64, err error)
	// StripStackBody removes a legacy stitch block from the PR description (a
	// one-time migration); it is a no-op when no block is present.
	StripStackBody(num int) error
	// PRState reports the PR's state: "draft", "open", "closed", or "merged"
	// (squash-aware, unlike `git branch --merged`).
	PRState(num int) (string, error)
	// MergePR merges the PR with method ("squash", "merge" or "rebase"). The
	// host refuses the merge when the PR's head is no longer headSHA.
	MergePR(num int, method, headSHA string) error
}

// PREdit is a partial update to a PR. Empty fields leave the PR unchanged.
type PREdit struct {
	Title, Body, Base string
}

// OpenPR is an open PR as ListOpenPRs reports it.
type OpenPR struct {
	Num        int
	Head, Base string
	Draft      bool
}

// PRInfo describes a PR as EnsurePR found or created it.
type PRInfo struct {
	Num     int
	URL     string
	State   string // "draft", "open", "closed" or "merged"
	Base    string // the base branch the PR has now
	Created bool
}
