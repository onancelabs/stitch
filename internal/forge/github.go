// Package forge talks to code-hosting services. Today: GitHub. ALL go-github
// usage is confined to this package.
package forge

import (
	"context"
	"fmt"
	"strings"

	"github.com/google/go-github/v66/github"
)

// ghClient is an alias so the rest of the package can hold a GitHub client
// without spelling out the go-github type everywhere.
type ghClient = *github.Client

// StackEntry is one branch/PR pair used to render the stack map in PR bodies.
type StackEntry struct {
	Branch string
	PR     int
}

func sp(s string) *string { return &s }
func bp(b bool) *bool     { return &b }

// ParseRemote extracts owner and repo from a git remote URL. It accepts the
// common SSH and HTTPS forms (with or without a ".git" suffix):
//
//	git@github.com:owner/repo.git
//	ssh://git@github.com/owner/repo.git
//	https://github.com/owner/repo
func ParseRemote(raw string) (owner, repo string, err error) {
	s := strings.TrimSpace(raw)
	s = strings.TrimSuffix(s, ".git")
	if i := strings.Index(s, "://"); i >= 0 { // strip scheme
		s = s[i+3:]
	}
	if i := strings.Index(s, "@"); i >= 0 { // strip userinfo (git@)
		s = s[i+1:]
	}
	s = strings.Replace(s, ":", "/", 1) // host:owner/repo -> host/owner/repo
	var parts []string
	for _, p := range strings.Split(s, "/") {
		if p != "" {
			parts = append(parts, p)
		}
	}
	if len(parts) < 3 {
		return "", "", fmt.Errorf("could not parse owner/repo from remote %q", raw)
	}
	return parts[len(parts)-2], parts[len(parts)-1], nil
}

// Client bundles a GitHub API client with the repository it talks to.
type Client struct {
	gh    ghClient
	Owner string
	Repo  string
}

// New parses the remote URL and returns a ready GitHub-backed Forge using
// token.
func New(remoteURL, token string) (Forge, error) {
	owner, repo, err := ParseRemote(remoteURL)
	if err != nil {
		return nil, err
	}
	return &Client{gh: github.NewClient(nil).WithAuthToken(token), Owner: owner, Repo: repo}, nil
}

var _ Forge = (*Client)(nil)

// EnsurePR finds an open PR for branch (preferring a known PR number), or
// creates one with base=base. An existing PR is returned unchanged, and body
// applies only when the PR is created.
func (c *Client) EnsurePR(branch, base, title, body string, draft bool, knownPR int) (PRInfo, error) {
	return ensurePR(c.gh, c.Owner, c.Repo, branch, base, title, body, draft, knownPR)
}

// EditPR applies the non-empty fields of edit to the PR.
func (c *Client) EditPR(num int, edit PREdit) error {
	var p github.PullRequest
	if edit.Title != "" {
		p.Title = sp(edit.Title)
	}
	if edit.Body != "" {
		p.Body = sp(edit.Body)
	}
	if edit.Base != "" {
		p.Base = &github.PullRequestBranch{Ref: sp(edit.Base)}
	}
	_, _, err := c.gh.PullRequests.Edit(context.Background(), c.Owner, c.Repo, num, &p)
	return err
}

// FindOpenPR returns the open PR whose head is branch, and its base.
func (c *Client) FindOpenPR(branch string) (int, string, error) {
	pr, err := findOpenPR(c.gh, c.Owner, c.Repo, branch)
	if err != nil || pr == nil {
		return 0, "", err
	}
	return pr.GetNumber(), pr.GetBase().GetRef(), nil
}

// ListOpenPRs returns every open PR whose head is in this repository, across
// all result pages. Matching by repository ID keeps renamed repos working.
func (c *Client) ListOpenPRs() ([]OpenPR, error) {
	opts := &github.PullRequestListOptions{State: "open", ListOptions: github.ListOptions{PerPage: 100}}
	var out []OpenPR
	for {
		page, resp, err := c.gh.PullRequests.List(context.Background(), c.Owner, c.Repo, opts)
		if err != nil {
			return nil, err
		}

		for _, pr := range page {
			if pr.GetHead().GetRepo().GetID() != pr.GetBase().GetRepo().GetID() {
				continue
			}
			out = append(out, OpenPR{Num: pr.GetNumber(), Head: pr.GetHead().GetRef(), Base: pr.GetBase().GetRef(), Draft: pr.GetDraft()})
		}

		if resp.NextPage == 0 {
			return out, nil
		}
		opts.Page = resp.NextPage
	}
}

// UpsertStackComment creates or edits the stitch-managed stack comment.
func (c *Client) UpsertStackComment(num int, knownID int64, body string) (int64, error) {
	ctx := context.Background()
	if knownID != 0 {
		edited, _, err := c.gh.Issues.EditComment(ctx, c.Owner, c.Repo, knownID, &github.IssueComment{Body: sp(body)})
		if err == nil {
			return edited.GetID(), nil
		}
		// Fall through (comment was deleted, or the ID belongs elsewhere).
	}
	comments, _, err := c.gh.Issues.ListComments(ctx, c.Owner, c.Repo, num, &github.IssueListCommentsOptions{})
	if err != nil {
		return 0, err
	}
	for _, cm := range comments {
		if strings.Contains(cm.GetBody(), stackMarkerStart) {
			edited, _, err := c.gh.Issues.EditComment(ctx, c.Owner, c.Repo, cm.GetID(), &github.IssueComment{Body: sp(body)})
			if err != nil {
				return 0, err
			}
			return edited.GetID(), nil
		}
	}
	created, _, err := c.gh.Issues.CreateComment(ctx, c.Owner, c.Repo, num, &github.IssueComment{Body: sp(body)})
	if err != nil {
		return 0, err
	}
	return created.GetID(), nil
}

// StripStackBody removes a legacy stitch block from the PR description.
func (c *Client) StripStackBody(num int) error {
	ctx := context.Background()
	p, _, err := c.gh.PullRequests.Get(ctx, c.Owner, c.Repo, num)
	if err != nil {
		return err
	}
	cleaned, changed := stripStackBlock(p.GetBody())
	if !changed {
		return nil
	}
	_, _, err = c.gh.PullRequests.Edit(ctx, c.Owner, c.Repo, num, &github.PullRequest{Body: sp(cleaned)})
	return err
}

// PRState reports the PR's state ("draft", "open", "closed", "merged" — the
// latter true for squash merges too, which `git branch --merged` cannot detect).
func (c *Client) PRState(num int) (string, error) {
	p, _, err := c.gh.PullRequests.Get(context.Background(), c.Owner, c.Repo, num)
	if err != nil {
		return "", err
	}
	return prStateOf(p), nil
}

// MergePR merges the PR, leaving the commit message to GitHub's default.
func (c *Client) MergePR(num int, method, headSHA string) error {
	opts := &github.PullRequestOptions{MergeMethod: method, SHA: headSHA}
	_, _, err := c.gh.PullRequests.Merge(context.Background(), c.Owner, c.Repo, num, "", opts)
	return err
}

// prStateOf collapses GitHub's merged/state/draft fields into one word.
func prStateOf(p *github.PullRequest) string {
	switch {
	case p.GetMerged():
		return "merged"
	case p.GetState() == "closed":
		return "closed"
	case p.GetDraft():
		return "draft"
	default:
		return "open"
	}
}

func ensurePR(client ghClient, owner, repo, branch, base, title, body string, draft bool, knownPR int) (PRInfo, error) {
	ctx := context.Background()
	var pr *github.PullRequest
	if knownPR != 0 {
		if p, _, err := client.PullRequests.Get(ctx, owner, repo, knownPR); err == nil && p.GetState() == "open" {
			pr = p
		}
	}
	if pr == nil {
		found, err := findOpenPR(client, owner, repo, branch)
		if err != nil {
			return PRInfo{}, err
		}
		pr = found
	}
	if pr == nil {
		created, _, err := client.PullRequests.Create(ctx, owner, repo, &github.NewPullRequest{
			Title: sp(title),
			Head:  sp(branch),
			Base:  sp(base),
			Body:  sp(body),
			Draft: bp(draft),
		})
		if err != nil {
			return PRInfo{}, err
		}
		return PRInfo{Num: created.GetNumber(), URL: created.GetHTMLURL(), State: prStateOf(created), Base: base, Created: true}, nil
	}
	return PRInfo{Num: pr.GetNumber(), URL: pr.GetHTMLURL(), State: prStateOf(pr), Base: pr.GetBase().GetRef()}, nil
}

func findOpenPR(client ghClient, owner, repo, branch string) (*github.PullRequest, error) {
	prs, _, err := client.PullRequests.List(context.Background(), owner, repo, &github.PullRequestListOptions{
		Head:  owner + ":" + branch,
		State: "open",
	})
	if err != nil || len(prs) == 0 {
		return nil, err
	}
	return prs[0], nil
}

const (
	stackMarkerStart = "<!-- stitch:start -->"
	stackMarkerEnd   = "<!-- stitch:end -->"
)

// RenderStackComment returns the full body of the stitch-managed stack comment
// for one PR: a thread-branded GitHub note callout, the PR list (top of stack
// first) with the current PR marked, a trunk row, and a footer — wrapped in the
// managed markers. Pure and unit tested.
func RenderStackComment(entries []StackEntry, current, trunk string) string {
	var b strings.Builder
	b.WriteString(stackMarkerStart + "\n")
	b.WriteString("> [!NOTE]\n")
	b.WriteString("> 🧵 **Stitch thread** — stacked PRs, top to bottom\n\n")
	for _, e := range entries {
		line := fmt.Sprintf("- #%d `%s`", e.PR, e.Branch)
		if e.Branch == current {
			line += "  👈 this PR"
		}
		b.WriteString(line + "\n")
	}
	if trunk != "" {
		b.WriteString(fmt.Sprintf("- `%s`\n", trunk))
	}
	b.WriteString("\n---\n")
	b.WriteString("Managed by [stitch](https://github.com/onancelabs/stitch) · [Learn about threads](https://github.com/onancelabs/stitch#readme)\n")
	b.WriteString(stackMarkerEnd)
	return b.String()
}

// stripStackBlock returns existing with the stitch-managed marker block removed
// and surrounding blank lines tidied. changed is false when no block is present.
func stripStackBlock(existing string) (string, bool) {
	i := strings.Index(existing, stackMarkerStart)
	if i < 0 {
		return existing, false
	}
	j := strings.Index(existing, stackMarkerEnd)
	if j < i {
		return existing, false
	}
	cleaned := existing[:i] + existing[j+len(stackMarkerEnd):]
	return strings.TrimSpace(cleaned), true
}
