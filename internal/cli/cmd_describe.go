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
		Short: "Set the PR title and description for a branch (default: current)",
		Long: `Save a PR title and/or description for a branch. The next 'st submit' uses
them when it opens the PR, or applies them to the PR that already exists, once.
Edits made on the code host after that are left alone.

--body-file - reads the description from stdin.`,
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
	cmd.Flags().StringVarP(&bodyFile, "body-file", "F", "", "file holding the PR description, or - for stdin")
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
