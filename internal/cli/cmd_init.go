package cli

import (
	"fmt"

	"github.com/spf13/cobra"

	"github.com/onancelabs/stitch/internal/gitx"
	"github.com/onancelabs/stitch/internal/migrate"
)

func newInitCmd() *cobra.Command {
	var trunk string
	var fromGraphite bool
	cmd := &cobra.Command{
		Use:   "init",
		Short: "Configure the trunk branch for this repository",
		Long: `Record the trunk branch in 'git config stitch.trunk'. Run it once per
repository, before your first stack. Without --trunk, init picks main, then
master, then the current branch. Other commands detect main or master on
their own when stitch.trunk is unset, so init matters most when trunk has
another name.

--from-graphite imports the stacks Graphite already tracks: each branch's
parent, base revision and PR number, and the trunk. It leaves Graphite's own
data as it is, so you can switch back. init never touches the remote.`,
		Example: `  st init
  st init --trunk develop
  st init --from-graphite`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if fromGraphite {
				return migrate.FromGraphite()
			}
			if err := gitx.RequireRepo(); err != nil {
				return err
			}
			name := trunk
			if name == "" {
				for _, c := range []string{"main", "master"} {
					if gitx.BranchExists(c) {
						name = c
						break
					}
				}
				if name == "" {
					c, err := gitx.CurrentBranch()
					if err != nil {
						return err
					}
					name = c
				}
			}
			if err := gitx.SetTrunk(name); err != nil {
				return err
			}
			fmt.Printf("Stitch initialized with trunk %s.\n", name)
			return nil
		},
	}
	cmd.Flags().StringVar(&trunk, "trunk", "", "trunk branch name (default: main, then master, then the current branch)")
	cmd.Flags().BoolVar(&fromGraphite, "from-graphite", false, "import stacks from Graphite (parents, base revisions, PR numbers, trunk)")
	return cmd
}
