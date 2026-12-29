package cli

import (
	"fmt"

	"github.com/spf13/cobra"

	"github.com/onancelabs/stitch/internal/gitx"
	"github.com/onancelabs/stitch/internal/stack"
)

func newCreateCmd() *cobra.Command {
	var msg string
	var all bool
	cmd := &cobra.Command{
		Use:     "create <branch>",
		Aliases: []string{"c"},
		Short:   "Create a branch stacked on the current one and commit to it",
		Long: `Create a branch on top of the current branch, record the current branch as
its parent, and commit the staged changes to it. Build a stack by repeating
this: change files, run 'st create', change more files, run 'st create'.

Any uncommitted changes come along to the new branch, as with
'git checkout -b'. -a stages every change first. Without -m, git opens your
editor for the message. If the commit fails or you abort it, create deletes
the new branch and returns you to the parent. With nothing staged, create
makes the branch with no commit, and 'st modify -c' adds the first one later.

The branch name can come before or after the flags. To stack a branch you
already made with git, use 'st track' instead. create never touches the
remote. Run 'st submit' to push the stack.`,
		Example: `  st create add-model -a -m "Add model"
  st create -am "Add API on top of model" add-api
  git add src/ui && st create add-ui -m "Add UI"`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			name := args[0]
			if err := gitx.ValidBranchName(name); err != nil {
				return err
			}
			if err := gitx.RequireRepo(); err != nil {
				return err
			}
			if gitx.BranchExists(name) {
				return fmt.Errorf("branch %q already exists", name)
			}
			parent, err := gitx.CurrentBranch()
			if err != nil {
				return err
			}
			parentRev, err := gitx.RevParse(parent)
			if err != nil {
				return err
			}
			if all {
				if _, err := gitx.Run("add", "-A"); err != nil {
					return err
				}
			}
			if _, err := gitx.Run("checkout", "-b", name); err != nil {
				return err
			}
			if gitx.HasStaged() {
				cargs := []string{"commit"}
				if msg != "" {
					cargs = append(cargs, "-m", msg)
				}
				if err := gitx.RunIO(cargs...); err != nil {
					// Roll back the branch if the commit was aborted.
					_, _ = gitx.Run("checkout", parent)
					_, _ = gitx.Run("branch", "-D", name)
					return fmt.Errorf("commit failed: %v", err)
				}
			} else {
				fmt.Printf("No staged changes, so %q has no commit yet.\n", name)
			}
			if err := stack.WriteMeta(name, &stack.BranchMeta{Parent: parent, ParentRev: parentRev}); err != nil {
				return err
			}
			fmt.Printf("Created %s (stacked on %s).\n", name, parent)
			return nil
		},
	}
	cmd.Flags().StringVarP(&msg, "message", "m", "", "commit message (without it, git opens your editor)")
	cmd.Flags().BoolVarP(&all, "all", "a", false, "stage every change before committing")
	return cmd
}
