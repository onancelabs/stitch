# Stitch

Stacked branches on top of plain git, in a single self-contained Go binary. You **stitch** your branches into one clean, reviewable chain.

Big changes review better as a series of small, dependent branches, each one a reviewable step. Keeping such a chain healthy by hand, rebasing everything above every edit, is the painful part. Stitch automates that, and nothing else. It's plain git underneath, with no server and no account, and all its state lives inside your repository's own `.git`.

- **Stack-aware branching.** `st create` stacks a branch on the current one. `st modify` amends a branch and rebases everything above it.
- **Safe restacks.** Each rebase is a precise `git rebase --onto` from a recorded base revision, so commits are never duplicated or dropped. Conflicts pause cleanly and resume with `st continue`.
- **Undo.** `st undo` reverts the last restack, modify, sync or delete, and `st delete` removes a branch from the middle of a stack.
- **Stacked pull requests.** `st submit` pushes the stack in one atomic push and opens one PR per branch, each showing only its own diff, with a stack map on every PR.
- **Merging without breaking the stack.** `st merge` retargets the child PRs before it merges the bottom one, so GitHub never closes them.
- **Squash-merge-aware sync.** `st sync` deletes branches whose PRs merged, squash merges included, and moves the rest onto the new base.
- **Drop-in for git.** Any command `st` doesn't know passes through to git, so `st status`, `st diff` and `st rebase -i` all work.
- **Built for agents too.** `st log --json` prints the stack for scripts, and every command runs without prompts given the right flags. See [For agents](#for-agents).

## For agents

If you are an automated agent driving Stitch, this is the short version. Every command also has a full `st <command> --help` with examples.

Use these commands:

- `st log --json` to read the stack before you act. It prints one JSON array on stdout, described in [Scripting](#scripting).
- `st create <branch> -a -m "<message>"` to start each new branch on top of the current one.
- `st modify -a -m "<message>"` to change a branch in the middle of a stack. It amends the branch and restacks every branch above it.
- `st submit --no-open` to push the stack and open or update its PRs.
- `st sync` after PRs merge, and before you reason about a stack you have not touched for a while.
- `st merge` to merge the bottom PR of a stack.
- `st track` to adopt a branch you made with plain git, and `st track --from-prs` to rebuild a stack from its open PRs in a fresh clone.
- `st delete <branch>` to remove a tracked branch, and `st undo` to revert the last restack, modify, sync or delete.
- `st continue` after you resolve a restack conflict and `git add` the files, or `st abort` to stop.

Pass these flags so nothing waits for input:

- `-m` on `st create` and `st modify`. Without it, git opens an editor.
- `--no-open` on `st submit`, so it doesn't open a browser.
- `-y` on `st untrack --stale`, so it doesn't ask for confirmation.
- A branch name on `st up` when the current branch has several children. Without it, `st up` asks you to pick one.
- `-F -` on `st describe` to read a PR description from stdin.
- `--json` on `st log`, so you parse JSON instead of the tree.

Authenticate with `GITHUB_TOKEN` or `GH_TOKEN` in the environment, or with `st auth --token <token>`. The default `st auth` device flow needs a person at a browser.

Never do these:

- Don't run `git branch -D` on a tracked branch. Use `st delete`, which moves the branch's children onto its parent and saves an undo point.
- Don't run a bare `git commit --amend` on a branch with children. Use `st modify`, or the branches above stay on the old commit.
- Don't finish a paused restack with `git rebase --continue` alone. Run `st continue`, which restacks the branches that are left.
- Don't leave a restack paused. Finish it with `st continue` or stop it with `st abort`. A restack paused in one worktree blocks `st undo` and `st delete` in every worktree.
- Don't pass `--force` to `st undo` by reflex. Without it, `st undo` leaves alone each branch that has commits made since the operation and names it.
- Don't merge a stacked PR with the merge button on GitHub. Use `st merge`, or GitHub can close the PRs above it.
- Don't set PR bases by hand. Use `st track -p <parent>` to change a branch's parent, then `st restack` and `st submit`.
- Don't pass `--all` to `st sync` or `st restack` in a repository that other agents share. Without it, both touch only the current stack.

## Install

Homebrew (macOS):

```sh
brew install onancelabs/tap/stitch
```

Or with Go 1.21+:

```sh
go install github.com/onancelabs/stitch/cmd/st@latest
# or, from a checkout:
go build -o st ./cmd/st          # produces ./st
sudo mv st /usr/local/bin/       # put it on your PATH
# or, with the Makefile:
make build && sudo mv st /usr/local/bin/
```

git is required at runtime either way. Pre-built binaries for macOS, Linux, and Windows are also attached to each [GitHub release](https://github.com/onancelabs/stitch/releases).

Shell completions come from cobra, for example `st completion zsh`.

## Quick start

```sh
cd your-repo
st init                          # detects trunk (main or master)

# build a 3-branch stack, one commit each
echo "..." > a.txt
st create add-model -a -m "Add model"
echo "..." > b.txt
st create add-api   -a -m "Add API on top of model"
echo "..." > c.txt
st create add-ui    -a -m "Add UI on top of API"

st log                           # see the stack (PR status and ahead/behind once submitted)

# fix something lower in the stack, and everything above is rebased
st down                          # move toward trunk
# ...edit files...
st modify -am "fix"              # amends this branch, restacks its children

st submit                        # push the stack, open a PR per branch ('st s' for short)
st merge                         # later: merge the bottom PR and sync
st sync                          # or, after merges on GitHub: drop merged branches, restack
```

The branch name in `create` can come before or after the flags, so both `st create my-branch -a -m "msg"` and `st create -a -m "msg" my-branch` work. Short flags bundle git-style, as in `st modify -am "msg"`.

## Commands

| Command | Alias | What it does |
| --- | --- | --- |
| `init [--trunk <name>] [--from-graphite]` | | Record the trunk branch (detects `main`, then `master`), or import stacks from Graphite. |
| `create <branch> [-a] [-m <msg>]` | `c` | Create a branch stacked on the current one and commit the staged changes to it. `-a` stages everything first. |
| `modify [-a] [-m <msg>] [-c]` | `m` | Amend the current branch's last commit, or make a new one with `-c`, then restack every branch above it. |
| `restack [--all]` | `r` | Rebase the current stack so each branch sits on its parent. `--all` restacks every tracked branch. |
| `continue` | | Resume a restack after you resolve a conflict. |
| `abort` | | Stop a paused restack and return to the branch you started on. |
| `undo [--force]` | | Revert the last `restack`, `modify`, `sync` or `delete`. Run it again to redo. `--force` also moves branches you committed to since. |
| `delete <branch>` | | Delete a tracked branch, move its children onto its parent and restack them. Never touches the remote. |
| `up [<child>]` | `u` | Check out a child branch. Asks which one when there are several and you name none. |
| `down` | `d` | Check out the parent branch, toward trunk. |
| `log [--all] [--remote] [--json]` | `ls` | Show the current stack as a tree, with PR numbers and states, ahead/behind counts and restack flags. |
| `submit [-r \| --draft] [-t <title>] [--retarget] [--no-open]` | `s` | Push the current stack atomically and open or update one PR per branch, based on its parent. |
| `sync [--all] [--no-fetch]` | | Fetch, fast-forward trunk and each stack's base, delete merged branches and restack the current stack. |
| `merge [<branch>] [--method <m>] [--no-sync]` | | Merge the bottom PR of the current stack on GitHub after retargeting every open PR based on it, then sync. |
| `describe [<branch>] [-t <title>] [-F <file>]` | | Save a PR title and description that the next `submit` applies once. |
| `track [-p <parent>] [--from-prs]` | | Track the current branch, re-parent it with `-p`, or rebuild its whole stack from open PRs with `--from-prs`. |
| `untrack [<branch>] [--thread \| --stale [-y] \| --all]` | | Stop tracking a branch, the current stack, stale branches or every branch. Git branches stay. |
| `split <branch> --layer <name>=<paths>... [-p <parent>]` | | Split a large branch into a stack, one branch per group of paths. |
| `auth [--token <t> \| --status \| --logout]` | | Sign in to GitHub with the device flow, or store a personal access token, in the OS keychain. |

`st help <command>` and `st <command> --help` print each command's full help with examples. `st completion <shell>` prints a completion script. Any other command is forwarded to git with the same arguments and exit code.

## How it works

A stack is a chain, or tree, of branches where each branch is one reviewable change. Each branch remembers two things: its **parent branch** and the **parent revision it was based on**. Everything else follows from those two facts and ordinary git plumbing: restacking after an edit, moving up and down, and syncing onto a moved trunk. Stitch's own word for a single stack is a _thread_, which you'll see in `st untrack --thread`.

When you amend a commit, its SHA changes, so every branch above it is based on a commit that no longer exists. `restack` walks the stack from the bottom up, parents before children, and for each branch runs:

```
git rebase --onto <parent's new tip> <parent's OLD tip> <branch>
```

The old tip is the `parentRev` Stitch recorded for that branch. Passing it as the rebase base means exactly the branch's own commits are replayed: no parent commits get duplicated and none get dropped. After a branch is replayed, Stitch sets its `parentRev` to the parent's new tip, so the next branch up the stack lines up.

`st restack` covers the current stack: the current branch with its ancestors and descendants. `st restack --all` covers every tracked branch. `st log` marks a branch "needs restack" when it no longer sits on its parent's tip.

### Where state lives

Per-branch metadata is stored as a git blob that the ref `refs/stitch/<branch>` points to. It survives `git gc`, stays out of your working tree, is never treated as a branch, and is not pushed. The trunk name lives in `git config stitch.trunk`. Removing Stitch leaves your branches untouched. To wipe its state:

```sh
git for-each-ref --format='%(refname)' refs/stitch/ | xargs -n1 git update-ref -d
git config --unset stitch.trunk
```

## Submitting stacks (GitHub)

`st submit` turns your local stack into a set of stacked pull requests.

Sign in once. The token is kept in your OS keychain:

```sh
st auth                 # OAuth device flow: copy the one-time code, confirm in your browser
st auth --token <tok>   # or store a personal access token directly
st auth --status        # check that a token is set
st auth --logout        # remove the stored token
```

The device flow needs an OAuth App client id, which release binaries have built in. Otherwise set `STITCH_GITHUB_CLIENT_ID`. A personal access token needs pull request and contents write access: a fine-grained token with _Pull requests: read/write_ and _Contents: read/write_, or a classic token with the `repo` scope. Stitch also reads `GITHUB_TOKEN` and `GH_TOKEN` from the environment, which suits CI and agents. It uses the keychain token first, then `GITHUB_TOKEN`, then `GH_TOKEN`.

Then, from any branch in your stack:

```sh
st submit               # draft PRs
st submit -r            # PRs open for review
st s --no-open          # short form, without opening the browser
```

`submit` does three things:

1. It pushes every branch in the current stack in one `git push --atomic --force-with-lease --force-if-includes` command. Restacks rewrite history, so a plain push would be rejected. The lease flags refuse to overwrite commits on the remote that your clone never had, such as a commit someone pushed to the PR branch. `--atomic` means either every branch moves on origin or none does, so a rejected branch never leaves the stack half-updated on GitHub. If your git credentials are refused over HTTPS, `submit` retries the whole push with Stitch's own token, added after any `GIT_CONFIG_KEY_<n>` entries you already set in the environment.
2. For each branch, bottom-up, it opens or updates a PR whose **base is the branch's parent**, so each PR shows only its own diff, and records the PR number in the branch's metadata.
3. It posts a **stitch-managed comment** on each PR with the thread map: the stack of PRs, with the current one marked. It edits that comment in place on every submit, so comments never pile up. The comment is authored by your own GitHub account. It notifies reviewers once when it is first created, and later updates are silent.

Your PR description is entirely yours, and Stitch never writes into it. On the first submit after upgrading from an older version, Stitch removes any stack block it had added there before. The thread map lives in the managed comment, which Stitch only rewrites between its `<!-- stitch:start -->` and `<!-- stitch:end -->` markers.

Before it pushes anything, `submit` checks three things:

- Every branch sits on its parent's tip. If one needs a restack, run `st restack` first.
- No PR in the stack has merged. If one has, run `st sync` first.
- No existing PR that Stitch didn't open would move to a different base. If a PR's base and the stack disagree, run `st track -p <base>` on that branch, or pass `--retarget` to move the PR.

When it finishes, `st submit` opens the top PR in your browser. Pass `--no-open` to skip that. PR numbers and states show up in `st log`.

### Titles and descriptions

A new PR's title and description come from the branch's **first commit**, the one that started the change. You can change that:

- `git config stitch.prTitle "[{type}] {subject}"` formats titles from Conventional Commits subjects, so `feat(api): add search` becomes `[feat] add search`. `{scope}` is also available. Other subjects are used as they are.
- `st describe [<branch>] --title <t> --body-file <f>` saves a title, a description or both for a branch. The next `submit` uses them for a new PR, or applies them once to the existing PR. Later edits on GitHub are left alone. `--body-file -` reads the description from stdin.
- `st submit --title <t>` sets the title of the current branch's PR, retitling it if it already exists.

New PRs are drafts unless you pass `-r` (`--ready`) or set `git config stitch.submitReady true`. `--draft` overrides that setting for one run. Both flags apply only to new PRs. To mark an existing draft ready, do it on GitHub.

## Syncing after merges

```sh
st sync                 # fetch, fast-forward trunk, clean up merged branches, restack
st sync --all           # also restack every other stack
st sync --no-fetch      # use the remote-tracking branches you already have
```

`st sync` fetches origin, fast-forwards trunk and each stack's base branch, and then asks GitHub the state of each PR. Merged PRs, **including squash merges, which `git branch --merged` cannot detect**, have their local branch deleted, and their children move onto the nearest surviving ancestor. Then the current stack restacks. If you were on a merged branch, `sync` moves you to its first surviving child, or to trunk when none survives. If another worktree has that branch checked out, for example trunk in your main worktree while you run `st merge` in a linked one, `sync` detaches HEAD at it instead and prints `HEAD is detached at <branch>`. Check out a branch to keep working. If a merged branch can't be deleted, for example because another worktree has it checked out, `sync` prints a note and keeps the branch tracked, so the next `sync` tries again. With no token available, `sync` still does the local half: fetch, fast-forward and restack.

`sync` restacks only the current stack, so it doesn't touch stacks that other worktrees or agents own. It tells you how many other stacks need a restack. `st sync --all` restacks them too, and a stack that fails is skipped and reported instead of pausing the sync.

`sync` refuses to run with uncommitted changes. It never pushes and never changes a PR. Run `st submit` afterwards to push the restacked branches.

## Resolving conflicts, undoing and deleting

### Conflicts

If a rebase hits a conflict, Stitch saves the rest of the plan to `.git/stitch/restack.json` and stops. This happens the same way whichever command started the restack: `restack`, `modify`, `sync`, `merge` or `delete`. Resolve the files, `git add` them, then:

```sh
st continue     # finish this branch and restack the rest
st abort        # or stop, and return to the branch you started on
```

Use `st continue` rather than `git rebase --continue`. If you already ran `git rebase --continue`, run `st continue` anyway to restack the remaining branches. `st abort` leaves the branches that finished restacking before the conflict where they are. Run `st undo` after it to put those back too. While a restack is paused, every command that rewrites branches refuses to run.

### Undo

`st restack`, `st modify`, `st sync` and `st delete` each save an undo point before they change anything. `st merge` saves one through the sync it runs. The undo point holds the tip commit and the Stitch metadata of every tracked branch, and `st undo` restores both:

```sh
st restack      # the restack went wrong
st undo         # every tracked branch is back where it was
st undo         # run it again to redo the restack
```

Before it restores anything, `st undo` prints each branch it moves or recreates, with the current and restored short SHAs. It then saves the current state as the new undo point, which is why a second `st undo` redoes the operation, a delete included. There is one undo point per repository, shared by all its worktrees, so `st undo` reverts the most recent of those commands in any worktree. `st continue` does not save an undo point, so after a restack that paused on a conflict, `st undo` returns to the state from before that restack.

When the operation finishes, Stitch records the tips it left in the undo point. A branch that has moved since then, for example because you committed to it, has work that `st undo` would drop. `st undo` leaves that branch alone and prints `<branch> has commits since '<op>', left alone`. Run `st undo --force` to move it anyway. Its newer commits stay in the new undo point, so a second `st undo` brings them back. If the operation failed or paused, nothing is recorded and `st undo` moves every branch.

How `st undo` restores each branch:

- The current branch: `git reset --keep`. Your working tree must be clean.
- A branch checked out in another worktree: `git reset --keep` inside that worktree. That worktree must be clean too.
- Any other branch: `git branch -f`. A branch that no longer exists is recreated, such as a merged branch that `st sync` cleaned up.

`st undo` never moves trunk and never touches the remote or a pull request. After `st merge` it restores your local branches, but the merge on GitHub stays. If you already pushed the rewritten branches, run `st submit` to push the restored ones. Tracked branches that are not in the undo point stay as they are, and `st undo` lists them. It refuses to run, and changes nothing, while a restack is paused in any worktree, or when a branch it would move is checked out in a worktree with uncommitted changes. The message names the worktree. Run `st abort` there, or commit or stash the changes there, then rerun `st undo`. The undo point lives in `.git/stitch/undo.json`, and `refs/stitch-backup/<branch>` refs keep its commits safe from `git gc`.

### Delete

`st delete <branch>` is the safe alternative to `git branch -D` for a tracked branch. It saves an undo point, checks out the branch's parent if you are on the branch, moves the branch's children onto its parent and restacks them. Each child keeps only its own commits. A conflict pauses the restack as usual, and `st continue` resumes it.

```sh
st delete add-api      # remove add-api, its children move onto its parent
st undo                # changed your mind: add-api and its children are back
```

`st delete` refuses to delete trunk, an untracked branch, or a branch checked out in another worktree. It also refuses when the working tree has uncommitted changes and you are on the branch or the branch has children, when you are on the branch and its parent is checked out in another worktree, and while a restack is paused in any worktree. A refused delete changes nothing and keeps the previous undo point. It never touches the remote. The branch on origin and its pull request stay as they are, and `st delete` prints the PR number so you can close it on GitHub.

If you delete a tracked branch with plain git anyway, its children move to its parent and keep their recorded base, so their next restack still replays only their own commits.

### Untrack

`st untrack` removes Stitch's metadata and leaves the git branches alone. It saves no undo point.

```sh
st untrack old-spike    # one branch, its children move onto its parent
st untrack --thread     # the whole current stack
st untrack --stale      # branches whose PR closed or merged, or whose remote branch is gone
st untrack --all        # every tracked branch
```

`--stale` fetches origin, lists what it found and asks before it untracks anything. Pass `-y` to skip the question. It needs a GitHub token to check PR states. Without one, it finds only branches that are gone from origin.

## Merging a stack

When GitHub merges the bottom PR of a stack and deletes its head branch, it can close the child PRs instead of retargeting them. Recovering a closed child takes a re-push, a reopen and a retarget. `st merge` avoids this, so use it instead of the merge button on GitHub:

```sh
st merge                    # squash-merge the bottom PR of the current stack, then sync
st merge --method rebase    # or --method merge
st merge --no-sync          # merge, but leave local branches as they are
```

`st merge` runs these steps:

1. Retargets each open PR based on the branch onto the branch's own base, including PRs that Stitch does not track.
2. Merges the PR. It passes your local tip to GitHub as the expected head, so GitHub refuses the merge if the PR moved.
3. If the merge fails, moves the child PRs back onto the branch and reports GitHub's error.
4. Runs the same steps as `st sync`: fetch, fast-forward the bases, delete the merged branch locally, and restack the current stack. `--no-sync` skips this step.

`st merge` never deletes a remote branch. After it has retargeted the children, it is safe for GitHub to delete the merged branch.

By default, `st merge` picks the bottom branch of the current stack. You can name a branch instead, but it must sit directly on the stack's base: trunk, or an untracked base such as `next/foo`. A branch that sits on another open PR is refused, because GitHub would merge it into that PR's branch. The message names the PR that has to merge first.

Before it changes anything, `st merge` checks that you are signed in, that the branch has an open PR that is not a draft, that the PR's base on GitHub is the branch's parent in the stack, and that your local branch matches origin. If the bases differ, run `st submit --retarget` to move the PR onto the parent. If the branch has no PR, or has commits that origin does not have, run `st submit` first. Unless you pass `--no-sync`, the working tree must also be clean.

The merge method comes from `--method`, then `git config stitch.mergeMethod`, then `squash`.

## Worktrees and stacks on other bases

- A branch checked out in another worktree is restacked inside that worktree when it is clean, and skipped with a note when it has uncommitted changes. If its rebase conflicts, Stitch aborts it there and tells you to run `st restack` in that worktree. Trunk and stack bases checked out elsewhere are fast-forwarded the same way, so their files never fall behind the branch.
- A stack can sit on a branch other than trunk, such as a long-lived `next` branch: run `st track -p next` on its bottom branch. `sync` fast-forwards that base from origin before restacking, and `restack` warns when the base is behind origin. A parent that only exists on origin is created locally.
- Several agents can each own a stack in their own worktree. `st sync` and `st restack` without `--all` touch only the current stack, so they leave the other agents' stacks alone.

## Splitting a large branch

`st split` builds a stack from one large branch. Each `--layer` becomes a tracked branch holding the source's changes under its paths (space-separated git pathspecs), stacked in the order you give. A layer takes only the changes no earlier layer took. Use `.` in the last layer for everything left:

```sh
st split feat/big \
  --layer 'feat/big-model=src/model test/model' \
  --layer 'feat/big-api=src/api' \
  --layer 'feat/big-rest=.'
```

The stack starts where the source branch forked from its parent: `-p <parent>` when you give it, otherwise the source's tracked parent, otherwise trunk. The source branch is never changed. When `split` finishes, you are on the top layer, and `split` compares it with the source and lists any difference. Each layer's commit message is its branch name, which you can reword with `st modify -m`. If a layer fails, for example because it matches no changes, `split` removes the branches it made and returns you to where you started.

## Picking up a stack on another machine

Stitch keeps its stack metadata in your local `.git`, so a fresh clone or a second machine starts with no stacks. If the stack has open PRs, `st track --from-prs` rebuilds it from them:

```sh
git clone git@github.com:acme/app.git && cd app
git checkout feat/api        # any branch in the stack
st track --from-prs
```

It fetches origin, follows the current branch's PR base down to the first branch without an open PR (usually trunk), and then adds every open PR based on a branch in that chain. Each branch gets its PR's base as its parent and its PR number. It creates local branches for the ones that only exist on origin, and ignores PRs from forks. A branch that is already tracked on the same parent keeps its recorded base, so a pending restack still replays only its own commits. Afterwards it prints the stack, the same way `st log` does.

`--from-prs` needs a GitHub token (see `st auth`). It fails when the current branch has no open PR and no open PR is based on it.

To adopt a single branch you made with plain git, run `st track` on it. The parent is `-p <parent>` when you give it, otherwise the base of the branch's open PR, otherwise trunk. On a tracked branch, `st track -p <parent>` re-parents it, and the next `st restack` moves only its own commits onto the new parent.

## Scripting

Scripts and agents can read the stack as JSON instead of parsing the tree:

```sh
st log --json                  # the current stack
st log --json --all            # every stack
st log --json --remote         # refresh PR states from GitHub first
st log --json | jq -r '.[] | select(.needsRestack) | .branch'
```

`--json` prints one JSON array to stdout and nothing else. Notes, such as a PR state that `--remote` could not refresh, go to stderr. The array lists the same branches as the tree, in the same top-down order, with one object per tracked branch:

| Field | Type | Meaning |
| --- | --- | --- |
| `branch` | string | The branch name. |
| `parent` | string | Its parent branch. |
| `stackBase` | string | The bottom tracked branch of its stack. That branch's parent is trunk or another untracked base. |
| `pr` | number | Its PR number. Left out when the branch has no PR. |
| `prState` | string | The last PR state Stitch saw: `draft`, `open`, `closed` or `merged`. Add `--remote` to refresh it first. Left out when unknown. |
| `current` | bool | `true` for the checked-out branch. |
| `needsRestack` | bool | `true` when the branch no longer sits on its parent's tip. |
| `onRemote` | bool | `true` when `origin/<branch>` exists, as of the last fetch. |
| `pushed` | bool | `true` when the local branch and `origin/<branch>` point at the same commit. |
| `worktree` | string | The path of another worktree that has the branch checked out. Left out otherwise. |

Every command exits with status 0 on success and 1 on failure, and prints errors to stderr with an `st:` prefix. Commands forwarded to git keep git's exit code. See [For agents](#for-agents) for the flags that keep each command from waiting on input.

## Configuration

Stitch reads these settings from git config. Set them per repository, or with `--global` for every repository:

| Key | Default | What it does |
| --- | --- | --- |
| `stitch.trunk` | `main`, then `master` | The trunk branch. `st init` sets it, and other commands detect `main` or `master` and save it when it is unset. |
| `stitch.prTitle` | unset | A template for new PR titles, built from a Conventional Commits subject with `{type}`, `{scope}` and `{subject}`. For example `[{type}] {subject}`. Other subjects are used as they are. |
| `stitch.submitReady` | `false` | When `true`, `st submit` opens new PRs for review instead of as drafts. `--draft` overrides it for one run. |
| `stitch.mergeMethod` | `squash` | The method `st merge` uses: `squash`, `merge` or `rebase`. `--method` overrides it. |

```sh
git config stitch.prTitle "[{type}] {subject}"
git config stitch.submitReady true
git config --global stitch.mergeMethod rebase
```

And these environment variables:

| Variable | What it does |
| --- | --- |
| `GITHUB_TOKEN`, `GH_TOKEN` | A GitHub token to use when none is stored in the keychain. |
| `STITCH_GITHUB_CLIENT_ID` | The OAuth App client id for the `st auth` device flow, for builds that don't have one built in. |

## Migrating from Graphite

If you have existing stacks in Graphite, import them in place:

```sh
st init --from-graphite
```

This reads each branch's parent, base revision and PR number, and writes Stitch's equivalent (`refs/stitch/…` and `stitch.trunk`). It **leaves the original data untouched**, so you can switch back at any time. Branches that no longer exist locally are skipped, and a missing base revision falls back to a live `git merge-base`.

It reads whichever store is present, in this order:

1. The SQLite database (`.git/.graphite_metadata.db`) through the `sqlite3` CLI. This is the authoritative, always-current source.
2. If `sqlite3` isn't installed, the JSON snapshot (`.git/.gt/snapshots/`), which needs no external tool.
3. The legacy `refs/branch-metadata` blobs that older versions used.

`sqlite3` ships with macOS, and the JSON-snapshot fallback covers its absence elsewhere. Only if none of the three is readable does Stitch print an OS-specific hint to install `sqlite3`.

## Safety and security

- **No shell, ever.** git is always invoked through `exec.Command("git", args...)` with a separate argument vector, never `sh -c` and never string interpolation, so branch names, commit messages and SHAs cannot inject shell commands.
- **Argument injection guarded.** User-supplied branch names are rejected if empty or starting with `-`, so git can't misread them as options. SHAs handed to `rebase --onto` come from `git rev-parse`, not user input.
- **Tokens stay in the OS keychain.** `st auth` stores your GitHub token in the system keychain, or Stitch reads `GITHUB_TOKEN` or `GH_TOKEN`. The token is never written to the repository or printed. All GitHub calls are confined to `internal/forge`.
- **History-rewriting commands are gated.** `restack`, `sync`, `split` and `merge` (unless `--no-sync`) refuse to run with a dirty working tree, and `delete` refuses a dirty tree when you are on the branch or the branch has children. Every command that rewrites branches refuses while another rebase is in progress or a restack is paused. `modify` refuses to touch trunk or to amend a branch that has no commit of its own. `create` rolls back the new branch if its commit is aborted. `restack`, `modify`, `sync` and `delete` save an undo point first, so `st undo` reverts them, and the previous tips also stay in `git reflog`.
- **State is confined to `.git`.** The only files Stitch writes are inside the repository's own git directory (`.git/stitch/`), resolved through `git rev-parse --git-path`. No user-controlled paths are ever written.

## Development

```sh
go test ./...        # the suite drives real throwaway git repositories
go vet ./...
make dist            # cross-compile dist/st-<os>-<arch> for macOS, Linux, Windows
go build -ldflags "-X main.version=1.2.3" -o st ./cmd/st   # version injection
```

Releases are automated. Pushing a `vX.Y.Z` tag runs GoReleaser through GitHub Actions, which builds the binaries, attaches them to a GitHub release, and updates the Homebrew tap ([`onancelabs/homebrew-tap`](https://github.com/onancelabs/homebrew-tap)).

The restack engine is exercised end to end against real git: tree-shaped stacks, conflict then continue, and moved trunks. The `submit`, `sync` and `merge` orchestration is tested offline against a fake forge plus a local bare origin, the GitHub client against a stub HTTP server, and the OAuth device flow against a fake GitHub server.

Dependencies are three small, well-known libraries: [`cobra`](https://github.com/spf13/cobra) and [`pflag`](https://github.com/spf13/pflag) for the CLI, [`go-github`](https://github.com/google/go-github) for the PR API, and [`go-keyring`](https://github.com/zalando/go-keyring) for token storage. Everything else is the standard library.

## Roadmap

More forges behind the `Forge` interface (GitLab, Bitbucket), reviewer, label and title management on `submit`, and GitHub Enterprise base URLs.

## Acknowledgements

Stacked-branch workflows have a healthy ecosystem of tools, each with its own take: [Graphite](https://graphite.dev), [ghstack](https://github.com/ezyang/ghstack), [git-spr](https://github.com/ejoffe/spr), [av](https://github.com/aviator-co/av), [git-branchless](https://github.com/arxanas/git-branchless) and others. Stitch is an independent, from-scratch implementation of the workflow, built to stay small: plain git underneath, local-only state, one binary.

## License

[Business Source License 1.1](LICENSE). In short, you can use Stitch freely, personally and inside your organization, commercial or not, and read and modify the source. What you can't do is offer Stitch itself to third parties as a commercial product or service. Each version converts to the Apache 2.0 license four years after its release. For other arrangements, see the contact in the LICENSE file.
