package cli

import (
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/spf13/cobra"

	"github.com/onancelabs/stitch/internal/gitx"
	"github.com/onancelabs/stitch/internal/stack"
)

func newDescribeCmd() *cobra.Command {
	var title, bodyFile string
	cmd := &cobra.Command{
		Use:   "describe [branch]",
		Short: "Save a PR title and description for the next submit to apply",
		Long: `Save a PR title, a description, or both for a branch, the current branch by
default. The next 'st submit' uses them when it opens the branch's PR, or
applies them once to the PR that already exists. After that, Stitch leaves
the PR's title and description alone, so edits on GitHub stay.

--body-file reads the description from a file, or from stdin when you pass -.
describe only saves the text locally. It never touches the remote.`,
		Example: `  st describe --title "Add search API"
  st describe add-api -t "Add search API" -F pr-body.md
  printf 'Adds the search endpoint.\n' | st describe -F -`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := gitx.RequireRepo(); err != nil {
				return err
			}
			if title == "" && bodyFile == "" {
				return fmt.Errorf("pass --title, --body-file, or both")
			}
			branch, err := branchArgOrCurrent(args)
			if err != nil {
				return err
			}
			m, err := stack.ReadMeta(branch)
			if err != nil {
				return err
			}

			if title != "" {
				m.Title = title
			}
			if bodyFile != "" {
				body, err := readBodyFile(bodyFile, cmd.InOrStdin())
				if err != nil {
					return err
				}
				m.Body = body
			}
			if err := stack.WriteMeta(branch, m); err != nil {
				return err
			}
			fmt.Printf("Saved the description for %s. The next 'st submit' applies it.\n", branch)
			return nil
		},
	}
	cmd.Flags().StringVarP(&title, "title", "t", "", "PR title")
	cmd.Flags().StringVarP(&bodyFile, "body-file", "F", "", "file that holds the PR description, or - to read stdin")
	return cmd
}

func branchArgOrCurrent(args []string) (string, error) {
	if len(args) == 1 {
		return args[0], gitx.ValidBranchName(args[0])
	}
	return gitx.CurrentBranch()
}

func readBodyFile(path string, stdin io.Reader) (string, error) {
	var b []byte
	var err error
	if path == "-" {
		b, err = io.ReadAll(stdin)
	} else {
		b, err = os.ReadFile(path)
	}
	if err != nil {
		return "", err
	}
	body := strings.TrimSpace(string(b))
	if body == "" {
		return "", fmt.Errorf("the description in %s is empty", path)
	}
	return body, nil
}
