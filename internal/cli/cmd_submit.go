package cli

import (
	"encoding/base64"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/onancelabs/stitch/internal/auth"
	"github.com/onancelabs/stitch/internal/browser"
	"github.com/onancelabs/stitch/internal/forge"
	"github.com/onancelabs/stitch/internal/gitx"
	"github.com/onancelabs/stitch/internal/stack"
)

type submitOptions struct {
	ready, draft, noOpen, retarget bool
	title                          string
}

func newSubmitCmd() *cobra.Command {
	var opts submitOptions
	cmd := &cobra.Command{
		Use:     "submit",
		Aliases: []string{"s"},
		Short:   "Push the current stack and open/update a PR per branch",
		Long: `Push every branch of the current stack and open or update one PR per
branch, based on its parent.

New PRs are drafts unless you pass --ready or set 'git config stitch.submitReady
true'. Titles come from each branch's first commit, formatted by the
stitch.prTitle template when it is set (e.g. "[{type}] {subject}"), unless
'st describe' or --title gave one.

Submit refuses to run when a PR lower in the stack has already merged (run
'st sync' first), and never moves a PR it did not open onto a different base
unless you pass --retarget.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if cmd.Flags().Changed("ready") && cmd.Flags().Changed("draft") {
				return fmt.Errorf("--ready and --draft are mutually exclusive")
			}
			if !cmd.Flags().Changed("ready") && !cmd.Flags().Changed("draft") {
				opts.ready = gitx.ConfigBool("stitch.submitReady")
			}
			return submitStack(opts)
		},
	}
	cmd.Flags().BoolVarP(&opts.ready, "ready", "r", false, "open new PRs for review instead of as drafts")
	cmd.Flags().BoolVar(&opts.draft, "draft", false, "open new PRs as drafts, overriding stitch.submitReady")
	cmd.Flags().BoolVar(&opts.noOpen, "no-open", false, "don't open the top PR in a browser")
	cmd.Flags().BoolVar(&opts.retarget, "retarget", false, "move existing PRs onto the base the stack gives them, even ones stitch didn't open")
	cmd.Flags().StringVarP(&opts.title, "title", "t", "", "title for the current branch's PR (created or retitled)")
	return cmd
}

func submitStack(opts submitOptions) error {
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
		return fmt.Errorf("check out a branch in your stack, not trunk (%s)", trunk)
	}

	g, order, err := currentStackOrder(cur)
	if err != nil {
		return err
	}
	if opts.title != "" && !slices.Contains(order, cur) {
		return fmt.Errorf("--title applies to the current branch (%s), which has no PR in this submit", cur)
	}
	for _, b := range order {
		if g.NeedsRestack(b) {
			return fmt.Errorf("%s needs restacking; run 'st restack' first", b)
		}
	}

	originURL, err := gitx.Run("remote", "get-url", "origin")
	if err != nil {
		return fmt.Errorf("no 'origin' remote: %v", err)
	}
	token, err := auth.ResolveToken(auth.DefaultHost)
	if err != nil {
		return err
	}
	f, err := newForge(originURL, token)
	if err != nil {
		return err
	}

	if err := refuseIfParentsMerged(f, g, order); err != nil {
		return err
	}
	if !opts.retarget {
		if err := refuseToMoveAdoptedPRs(f, g, order); err != nil {
			return err
		}
	}
	for _, b := range order {
		if err := pushBranch(b, originURL, token); err != nil {
			return err
		}
	}
	prs, err := ensurePRs(f, g, order, cur, trunk, opts)
	if err != nil {
		return err
	}
	if err := updateStackComments(f, g, order, prs, trunk); err != nil {
		return err
	}

	printSubmitted(order, prs)
	if !opts.noOpen {
		openTopPR(prs[order[len(order)-1]])
	}
	return nil
}

// currentStackOrder returns the graph and the current stack's branches,
// bottom-up (trunk's child first).
func currentStackOrder(cur string) (*stack.Graph, []string, error) {
	g, err := stack.BuildGraph()
	if err != nil {
		return nil, nil, err
	}
	targets := map[string]bool{}
	for _, b := range g.Ancestors(cur) {
		targets[b] = true
	}
	for _, b := range g.Descendants(cur) {
		targets[b] = true
	}
	var order []string
	for _, b := range g.Order {
		if targets[b] {
			order = append(order, b)
		}
	}
	if len(order) == 0 {
		return nil, nil, fmt.Errorf("no tracked branches in the current stack; use 'st create' or 'st track'")
	}
	return g, order, nil
}

// refuseIfParentsMerged stops a submit that would push a branch whose PR has
// already merged: the push would fail or reopen the change as a new PR.
func refuseIfParentsMerged(f forge.Forge, g *stack.Graph, order []string) error {
	var merged []string
	for _, b := range order {
		m := g.Meta[b]
		if m.PR == 0 {
			continue
		}
		if state, err := f.PRState(m.PR); err == nil && state == "merged" {
			merged = append(merged, fmt.Sprintf("#%d (%s)", m.PR, b))
		}
	}
	if len(merged) > 0 {
		return fmt.Errorf("%s already merged. Run 'st sync' to move the rest of the stack onto its new base, then submit again", strings.Join(merged, ", "))
	}
	return nil
}

// refuseToMoveAdoptedPRs checks, before anything is pushed, that no open PR
// stitch hasn't recorded yet would need a different base.
func refuseToMoveAdoptedPRs(f forge.Forge, g *stack.Graph, order []string) error {
	for _, b := range order {
		m := g.Meta[b]
		if m.PR != 0 {
			continue
		}
		num, base, err := f.FindOpenPR(b)
		if err != nil {
			return fmt.Errorf("looking up the PR for %s failed: %v", b, err)
		}
		if num == 0 {
			continue
		}
		if err := retargetIfDrifted(f, b, m.Parent, forge.PRInfo{Num: num, Base: base}, false); err != nil {
			return err
		}
	}
	return nil
}

// pushBranch force-pushes a branch, refusing to overwrite remote commits this
// clone never had. If the ambient git credentials can't reach the repository,
// it retries over HTTPS with st's own token.
func pushBranch(b, originURL, token string) error {
	if gitx.RemoteBranchExists(b) && !gitx.OK("merge-base", "--is-ancestor", "origin/"+b, b) {
		fmt.Printf("Pushing %s (restacked since its last push, so force-pushing)...\n", b)
	} else {
		fmt.Printf("Pushing %s...\n", b)
	}

	args := []string{"push", "--force-with-lease", "--force-if-includes", "origin", b + ":" + b}
	stderr, err := gitx.RunIOCapture(nil, args...)
	if err == nil {
		return nil
	}
	if !looksLikeAuthFailure(stderr) {
		return fmt.Errorf("push %s failed: %v", b, err)
	}
	if !strings.HasPrefix(originURL, "https://") {
		return fmt.Errorf("push %s failed: your git credentials can't reach this repository over SSH. Check which account your SSH key belongs to", b)
	}

	fmt.Println("Your git credentials were refused, so retrying with st's GitHub token...")
	if _, err := gitx.RunIOCapture(tokenAuthEnv(token), args...); err != nil {
		return fmt.Errorf("push %s failed with both your git credentials and st's token. Check that the token can push here ('st auth')", b)
	}
	return nil
}

func looksLikeAuthFailure(stderr string) bool {
	for _, s := range []string{"Repository not found", "403", "Authentication failed", "could not read Username", "Permission to"} {
		if strings.Contains(stderr, s) {
			return true
		}
	}
	return false
}

// tokenAuthEnv makes git send the token as an HTTP header. It travels in the
// environment so it never shows up in the process list.
func tokenAuthEnv(token string) []string {
	cred := base64.StdEncoding.EncodeToString([]byte("x-access-token:" + token))
	return []string{
		"GIT_CONFIG_COUNT=1",
		"GIT_CONFIG_KEY_0=http.https://github.com/.extraheader",
		"GIT_CONFIG_VALUE_0=AUTHORIZATION: basic " + cred,
	}
}

// ensurePRs opens or updates one PR per branch with base = its parent, and
// records each PR in the branch's metadata.
func ensurePRs(f forge.Forge, g *stack.Graph, order []string, cur, trunk string, opts submitOptions) (map[string]forge.PRInfo, error) {
	prs := map[string]forge.PRInfo{}
	for _, b := range order {
		m := g.Meta[b]
		title, body := describeBranch(m, b, trunk)
		if b == cur && opts.title != "" {
			title = opts.title
		}

		hadPR := m.PR != 0
		pr, err := f.EnsurePR(b, m.Parent, title, body, !opts.ready, m.PR)
		if err != nil {
			return nil, fmt.Errorf("PR for %s failed: %v", b, err)
		}
		if err := retargetIfDrifted(f, b, m.Parent, pr, hadPR || opts.retarget); err != nil {
			return nil, err
		}
		if !pr.Created {
			if err := applyPendingDescription(f, pr.Num, m, b == cur, opts.title); err != nil {
				return nil, err
			}
		}

		m.PR, m.PRState, m.Title, m.Body = pr.Num, pr.State, "", ""
		if err := stack.WriteMeta(b, m); err != nil {
			return nil, err
		}
		prs[b] = pr
	}
	return prs, nil
}

// describeBranch picks a new PR's title and body: a description saved by
// 'st describe', else the branch's first commit, else the branch name.
func describeBranch(m *stack.BranchMeta, b, trunk string) (title, body string) {
	exclude := []string{m.Parent}
	if gitx.RemoteBranchExists(trunk) {
		// A stale local trunk would otherwise lend its merged commits' subjects.
		exclude = append(exclude, "origin/"+trunk)
	}
	subject, commitBody := gitx.FirstCommit(b, exclude...)

	title, body = m.Title, m.Body
	if title == "" {
		title = formatPRTitle(subject)
	}
	if title == "" {
		title = b
	}
	if body == "" {
		body = commitBody
	}
	return title, body
}

// conventionalSubject matches "type(scope)!: subject".
var conventionalSubject = regexp.MustCompile(`^(\w+)(?:\(([^)]*)\))?!?: (.+)$`)

// formatPRTitle applies the stitch.prTitle template, whose {type}, {scope} and
// {subject} come from a Conventional Commits subject. Other subjects pass
// through unchanged.
func formatPRTitle(subject string) string {
	tmpl, _ := gitx.Run("config", "--get", "stitch.prTitle")
	match := conventionalSubject.FindStringSubmatch(subject)
	if tmpl == "" || match == nil {
		return subject
	}
	return strings.NewReplacer("{type}", match[1], "{scope}", match[2], "{subject}", match[3]).Replace(tmpl)
}

// retargetIfDrifted moves an existing PR onto the stack's base for it. A PR
// stitch didn't open is only moved when allowed, since its base may be
// deliberate (a long-lived integration branch, say).
func retargetIfDrifted(f forge.Forge, b, base string, pr forge.PRInfo, allowed bool) error {
	if pr.Base == base {
		return nil
	}
	if !allowed {
		return fmt.Errorf("PR #%d for %s targets %s, but the stack puts it on %s.\n"+
			"If %s is right, run 'st track -p %s' on %s. Otherwise rerun with --retarget", pr.Num, b, pr.Base, base, pr.Base, pr.Base, b)
	}
	if err := f.EditPR(pr.Num, forge.PREdit{Base: base}); err != nil {
		return fmt.Errorf("retargeting PR #%d failed: %v", pr.Num, err)
	}
	fmt.Printf("Retargeted #%d (%s) from %s to %s.\n", pr.Num, b, pr.Base, base)
	return nil
}

// applyPendingDescription pushes a title or body saved by 'st describe', or
// given with --title, to a PR that already existed.
func applyPendingDescription(f forge.Forge, num int, m *stack.BranchMeta, isCurrent bool, titleFlag string) error {
	edit := forge.PREdit{Title: m.Title, Body: m.Body}
	if isCurrent && titleFlag != "" {
		edit.Title = titleFlag
	}
	if edit == (forge.PREdit{}) {
		return nil
	}
	if err := f.EditPR(num, edit); err != nil {
		return fmt.Errorf("updating PR #%d's description failed: %v", num, err)
	}
	return nil
}

// updateStackComments writes the thread map (top of stack first) into each PR.
func updateStackComments(f forge.Forge, g *stack.Graph, order []string, prs map[string]forge.PRInfo, trunk string) error {
	var entries []forge.StackEntry
	for i := len(order) - 1; i >= 0; i-- {
		entries = append(entries, forge.StackEntry{Branch: order[i], PR: prs[order[i]].Num})
	}
	for _, b := range order {
		m, num := g.Meta[b], prs[b].Num
		hadComment := m.StackComment != 0
		id, err := f.UpsertStackComment(num, m.StackComment, forge.RenderStackComment(entries, b, trunk))
		if err != nil {
			return fmt.Errorf("stack comment for PR #%d failed: %v", num, err)
		}
		if m.StackComment != id {
			m.StackComment = id
			if err := stack.WriteMeta(b, m); err != nil {
				return err
			}
		}
		if !hadComment {
			if err := f.StripStackBody(num); err != nil {
				return fmt.Errorf("clearing old stack block in PR #%d failed: %v", num, err)
			}
		}
	}
	return nil
}

func printSubmitted(order []string, prs map[string]forge.PRInfo) {
	fmt.Println("\nSubmitted stack:")
	for i := len(order) - 1; i >= 0; i-- {
		b := order[i]
		fmt.Printf("  #%d  %s  %s\n", prs[b].Num, b, prs[b].URL)
	}
}

func openTopPR(pr forge.PRInfo) {
	if pr.URL == "" {
		return
	}
	fmt.Printf("\nOpening %s\n", pr.URL)
	if err := browser.Open(pr.URL); err != nil {
		fmt.Printf("(could not open browser: %v)\n", err)
	}
}
