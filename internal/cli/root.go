// Package cli is the st command tree: one file per command, built on cobra.
// A "stack" is a chain (or tree) of branches where each branch is one
// reviewable change and remembers its parent branch plus the parent revision
// it was based on. Everything else is git plumbing.
package cli

import (
	"fmt"
	"os"
	"os/exec"
	"strings"

	"github.com/spf13/cobra"

	"github.com/onancelabs/stitch/internal/gitx"
	"github.com/onancelabs/stitch/internal/stack"
)

// NewRootCmd builds the full command tree. It is also used by tests so each run
// starts from a clean set of flag values.
func NewRootCmd(version string) *cobra.Command {
	root := &cobra.Command{
		Use:   "st",
		Short: "Stitch — stacked branches on top of git",
		Long: `Stitch keeps a stack of dependent branches in line on top of plain git. Each
branch records its parent and the parent commit it was built on, so Stitch can
rebase every branch above one that changed. All state lives in the
repository's own .git directory.

The core flow:

  st init                        configure trunk, once per repository
  st create <branch> -am "msg"   stack a new branch on the current one
  st submit                      push the stack and open one PR per branch
  st sync                        after merges, drop merged branches and restack

'st log' shows the stack, 'st up' and 'st down' move along it, and 'st modify'
amends a branch and restacks the branches above it. 'st restack', 'st modify',
'st sync' and 'st delete' save an undo point first, so 'st undo' reverts the
last one. Any command st does not know is passed to git: 'st status' runs
'git status'.

Run 'st <command> --help' for the details and examples of each command. The
README at https://github.com/onancelabs/stitch covers every feature, with a
section for agents and scripts.`,
		Version:       version,
		SilenceUsage:  true, // don't dump usage text on ordinary errors
		SilenceErrors: true, // Run prints errors itself, with a "st:" prefix
		// Cobra runs this only after a command succeeds. The tips it records let
		// 'st undo' spot commits made after the operation it reverts.
		PersistentPostRunE: func(cmd *cobra.Command, args []string) error {
			if gitx.RequireRepo() != nil {
				return nil
			}
			return stack.RecordUndoAfterTips()
		},
	}
	root.AddCommand(
		newInitCmd(),
		newCreateCmd(),
		newModifyCmd(),
		newRestackCmd(),
		newContinueCmd(),
		newAbortCmd(),
		newUndoCmd(),
		newDeleteCmd(),
		newUpCmd(),
		newDownCmd(),
		newTrackCmd(),
		newUntrackCmd(),
		newLogCmd(),
		newSyncCmd(),
		newSubmitCmd(),
		newMergeCmd(),
		newDescribeCmd(),
		newSplitCmd(),
		newAuthCmd(),
	)
	return root
}

// Run dispatches a command line: recognised subcommands go to cobra; anything
// else is forwarded to git, so `st rebase`, `st status`, etc. behave exactly
// like the underlying git command.
func Run(version string, args []string) int {
	root := NewRootCmd(version)
	if len(args) > 0 && !isKnownCommand(root, args[0]) {
		return gitPassthrough(args)
	}
	root.SetArgs(args)
	if err := root.Execute(); err != nil {
		fmt.Fprintln(os.Stderr, "st: "+err.Error())
		return 1
	}
	return 0
}

// isKnownCommand reports whether name is one of st's own subcommands (or a
// flag / cobra built-in that cobra should handle), as opposed to something we
// forward to git.
func isKnownCommand(root *cobra.Command, name string) bool {
	// Flags (--help, --version), and cobra's completion machinery (__complete…).
	if strings.HasPrefix(name, "-") || strings.HasPrefix(name, "__") {
		return true
	}
	if name == "help" || name == "completion" {
		return true
	}
	for _, c := range root.Commands() {
		if c.Name() == name {
			return true
		}
		for _, a := range c.Aliases {
			if a == name {
				return true
			}
		}
	}
	return false
}

// gitPassthrough runs `git <args...>` inheriting stdio and returns git's exit
// code.
func gitPassthrough(args []string) int {
	cmd := exec.Command("git", args...)
	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		if ee, ok := err.(*exec.ExitError); ok {
			return ee.ExitCode()
		}
		fmt.Fprintln(os.Stderr, "st: "+err.Error())
		return 1
	}
	return 0
}
