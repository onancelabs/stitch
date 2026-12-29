package cli

import (
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/onancelabs/stitch/internal/gitx"
	"github.com/onancelabs/stitch/internal/stack"
)

// splitLayer is one branch of a split: the source's changes under paths.
type splitLayer struct {
	name  string
	paths []string
}

func newSplitCmd() *cobra.Command {
	var layerSpecs []string
	var parent string
	cmd := &cobra.Command{
		Use:   "split <branch> --layer <name>=<paths> [--layer ...]",
		Short: "Split a large branch into a stack of branches by path",
		Long: `Build a stack from one large branch, to split a PR that is too big to review.
Each --layer becomes a tracked branch, stacked in the order given, that holds
the source branch's changes under its paths (space-separated git pathspecs).
A layer takes only the changes no earlier layer took. Use '.' in the last
layer for everything left.

The stack starts from where the source branch forked from its parent: -p, or
the source's tracked parent, or trunk. Each layer gets one commit whose
message is its branch name. Reword it with 'st modify -m'. When split
finishes, you are on the top layer, and split compares it with the source and
lists any difference. Whether each layer builds on its own is up to you.

The source branch is never changed. If a layer fails, for example because it
matches no changes, split removes the branches it made and returns you to
where you started. split refuses to run with uncommitted changes or when a
layer's branch already exists. It never touches the remote. Run 'st submit'
to open the PRs.`,
		Example: `  st split feat/big \
    --layer 'feat/big-model=src/model test/model' \
    --layer 'feat/big-api=src/api' \
    --layer 'feat/big-rest=.'`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			source := args[0]
			layers, err := parseLayers(layerSpecs)
			if err != nil {
				return err
			}
			if err := checkSplitPreconditions(source, layers); err != nil {
				return err
			}
			parent, err := splitParent(source, parent)
			if err != nil {
				return err
			}
			return splitBranch(source, parent, layers)
		},
	}
	cmd.Flags().StringArrayVarP(&layerSpecs, "layer", "l", nil, "a layer as <branch>=<paths>, repeated in stack order")
	cmd.Flags().StringVarP(&parent, "parent", "p", "", "branch the stack is based on (default: the source's tracked parent, or trunk)")
	return cmd
}

func parseLayers(specs []string) ([]splitLayer, error) {
	if len(specs) == 0 {
		return nil, fmt.Errorf("give at least one --layer <branch>=<paths>")
	}
	var layers []splitLayer
	for _, spec := range specs {
		name, paths, ok := strings.Cut(spec, "=")
		name = strings.TrimSpace(name)
		if !ok || name == "" || len(strings.Fields(paths)) == 0 {
			return nil, fmt.Errorf("layer %q should look like <branch>=<paths>", spec)
		}
		layers = append(layers, splitLayer{name: name, paths: strings.Fields(paths)})
	}
	return layers, nil
}

func checkSplitPreconditions(source string, layers []splitLayer) error {
	if err := gitx.RequireRepo(); err != nil {
		return err
	}
	if err := ensureNoPausedRestack(); err != nil {
		return err
	}
	if clean, err := gitx.IsClean(); err != nil || !clean {
		return fmt.Errorf("working tree is dirty. Commit or stash your changes first")
	}
	if err := gitx.ValidBranchName(source); err != nil {
		return err
	}
	if !gitx.BranchExists(source) {
		return fmt.Errorf("branch %q does not exist", source)
	}
	for _, l := range layers {
		if err := gitx.ValidBranchName(l.name); err != nil {
			return err
		}
		if gitx.BranchExists(l.name) {
			return fmt.Errorf("branch %q already exists", l.name)
		}
	}
	return nil
}

func splitParent(source, flag string) (string, error) {
	if flag != "" {
		return flag, ensureLocalBranch(flag)
	}
	if m, err := stack.ReadMeta(source); err == nil {
		return m.Parent, nil
	}
	return gitx.TrunkName()
}

// splitBranch creates one stacked branch per layer, then checks the top of the
// stack against the source. If a layer can't be built, the branches made so
// far are removed and you're returned to where you started.
func splitBranch(source, parent string, layers []splitLayer) (err error) {
	start, _ := gitx.CurrentBranch()
	base, err := gitx.MergeBase(source, parent)
	if err != nil {
		return err
	}

	var created []string
	defer func() {
		if err != nil {
			removeSplitBranches(start, created)
		}
	}()

	prevBranch, prevRev := parent, base
	for _, l := range layers {
		if _, err := gitx.Run("checkout", "--quiet", "-b", l.name, prevRev); err != nil {
			return err
		}
		created = append(created, l.name)
		if err := commitLayer(source, l); err != nil {
			return err
		}
		if err := stack.WriteMeta(l.name, &stack.BranchMeta{Parent: prevBranch, ParentRev: prevRev}); err != nil {
			return err
		}
		if prevRev, err = gitx.RevParse(l.name); err != nil {
			return err
		}
		prevBranch = l.name
		fmt.Printf("Created %s.\n", l.name)
	}

	reportSplitDifference(source, prevBranch)
	return nil
}

// commitLayer commits the source's version of every file under the layer's
// paths that differs from HEAD, deletions included.
func commitLayer(source string, l splitLayer) error {
	files, err := gitx.Run(append([]string{"-c", "core.quotepath=false", "diff", "--name-only", "--no-renames", "HEAD", source, "--"}, l.paths...)...)
	if err != nil {
		return err
	}
	if files == "" {
		return fmt.Errorf("layer %s matches no changes left in %s", l.name, source)
	}
	restore := append([]string{"restore", "--source=" + source, "--staged", "--worktree", "--"}, strings.Split(files, "\n")...)
	if _, err := gitx.Run(restore...); err != nil {
		return err
	}
	_, err = gitx.Run("commit", "--quiet", "-m", l.name)
	return err
}

func reportSplitDifference(source, top string) {
	diff, err := gitx.Run("diff", "--name-status", top, source)
	if err != nil {
		fmt.Printf("Note: could not compare %s with %s: %v\n", top, source, err)
		return
	}
	if diff == "" {
		fmt.Printf("The top of the stack (%s) matches %s exactly.\n", top, source)
		return
	}
	fmt.Printf("Warning: %s differs from %s. These changes are in no layer:\n%s\n", top, source, diff)
	fmt.Println("Add a final layer with '.' to pick them up.")
}

func removeSplitBranches(start string, created []string) {
	if start != "" {
		_, _ = gitx.Run("checkout", "--quiet", "--force", start)
	}
	for _, b := range created {
		_ = stack.DeleteMeta(b)
		_, _ = gitx.Run("branch", "-D", b)
	}
}
