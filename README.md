# gitgum

<img src="assets/logo_01.png" alt="gitgum logo" align="right" width="300">

![GitHub go.mod Go version](https://img.shields.io/github/go-mod/go-version/lczyk/gitgum)

![GitHub Tag](https://img.shields.io/github/v/tag/lczyk/gitgum?label=release)

[![lint_and_test](https://github.com/lczyk/gitgum/actions/workflows/lint_and_test.yml/badge.svg)](https://github.com/lczyk/gitgum/actions/workflows/lint_and_test.yml)

A bunch of git commands with an interactive fuzzy-finder UI (used to be [gum](https://github.com/charmbracelet/gum), hence the name). The features are very tailored to the kind of workflows I have, but nothing work-specific is encoded in.

## Requirements

- `git` >= 2.35.2 (Mar 2022). gg checks the installed version on first use and fails loudly below the floor. Lower bound is driven by the `safe.directory` config gating gg uses to keep parsing stable across machines.

The picker is the in-tree [`src/fuzzyfinder`](src/fuzzyfinder) library — a slimmed-down fork of [`ktr0731/go-fuzzyfinder`](https://github.com/ktr0731/go-fuzzyfinder). No external `fzf` binary is required.

## Build

```bash
make build       # ./bin/gitgum and ./bin/fuzzyfinder
```

## Install

```bash
make install     # symlinks gitgum, gg, fuzzyfinder, ff into ~/.local/bin
```

Or by hand:

```bash
ln -s "$PWD/bin/gitgum"      ~/.local/bin/gitgum
ln -s "$PWD/bin/gitgum"      ~/.local/bin/gg
ln -s "$PWD/bin/fuzzyfinder" ~/.local/bin/fuzzyfinder
ln -s "$PWD/bin/fuzzyfinder" ~/.local/bin/ff
```

## Shell completions

```bash
# Fish
gitgum completion fish | source

# Bash
eval "$(gitgum completion bash)"

# Zsh
eval "$(gitgum completion zsh)"

# Nushell (append to $nu.env-path, then `use` it)
gitgum completion nu | save -f ~/.gitgum-completions.nu
```

### The `cd` wrapper

[`worktree-switch`](#gitgum-worktree-switch-n-gg-w-gg-w-gg-w-) needs one more line. A child process can't `cd` its parent, so the binary only prints the path and a shell function named after the binary does the `cd`. `gg completion --cd <shell>` prints that function, and nothing else -- it is separate from the completions so sourcing them never redefines the command:

```bash
# Fish
gg completion --cd fish | source

# Bash / Zsh
eval "$(gg completion --cd bash)"
eval "$(gg completion --cd zsh)"

# Nushell (save next to the completions, then `source` it from config.nu)
gg completion --cd nu | save -f ~/.gitgum-cd.nu
```

Every other command passes straight through the function. Without it, `cd (gg w)` does the same by hand, and [`gg doctor`](#gitgum-doctor) reports the function as missing.

Commands can have a one-letter alias: `gg b` is `gg branch`, `gg p` is `gg push`, `gg s` is `gg status`, `gg t` is `gg tree`, `gg w` is `gg worktree-switch` (as is `gg w+`, and `gg w-` is `gg worktree-switch-`). Aliases are listed in `gg --help` next to their command, and the completions treat them like the full name (nushell excepted: `gg s` runs, but only `gg status` completes its sections).

## Commands

### `gitgum clone URL [DIR]`

Clone a repository like `git clone`, but pre-applying the [`gg doctor`](#gitgum-doctor) opinions so a fresh clone is already clean: the remote is named after the forge user/org (e.g. `canonical`) rather than `origin`, and the clone lands in a directory named exactly after the repo.

It accepts the ways a repo can be spelled and normalises them:

- full urls -- `https://...`, `ssh://...`, `git://...`, and scp `git@host:user/repo` (cloned verbatim, so an ssh url is not downgraded to https)
- host shorthand -- `github.com/user/repo`, `www.github.com/user/repo` (scheme and `www.` filled in / stripped)
- bare shorthand -- `user/repo`, resolved by probing github, gitlab and codeberg for the repo's existence. Zero matches errors; one is used directly; several prompt a picker.

Launchpad (`git.launchpad.net`) is a known forge too, with its own path grammar: a project's default repo (`cloud-init`) names the remote after the project, a personal repo (`~user/project`, `~user/+git/repo`) after the user without the tilde, and `+oci` / `+source` namespaces (`cloud-images/+oci/ubuntu-base`) after the project or distro. Launchpad urls carry no routes gg acts on, it is not probed for bare shorthand, and since merge proposals are not git refs, `checkout-pr` refuses a launchpad remote.

`--depth N` makes a shallow clone. A url on a host gitgum doesn't model (self-hosted forge, bitbucket, a local path) falls back to plain `git clone` with git's default `origin`. After cloning it prints a compact diffstat of the whole tree (every file as an addition), the same coloured summary `gg pull` shows.

### `gitgum add-remote REMOTE`

Add a remote to the current repo the way `gg clone` names one: after the forge user/org, not `origin` -- so a repo with several remotes stays [`gg doctor`](#gitgum-doctor)-clean. It takes the same spellings as clone (see [`clone`](#gitgum-clone)) plus a forge-name shorthand:

- full urls (kept verbatim, so an ssh remote isn't downgraded to https)
- host shorthand -- `github.com/user/repo` (canonicalised to https)
- forge-name shorthand -- `github/user/repo`, `gitlab/user/repo`, `codeberg/user/repo`, `launchpad/project`, or the short aliases `gh/`, `gl/`, `cb/`, `lp/` (the leading token is a forge name, not a host)
- bare shorthand -- `user/repo`, resolved by probing github, gitlab and codeberg (a picker on multiple hits; launchpad is not probed)

The remote is named after the user/org (`gg add-remote canonical/bonsai-rock` adds a remote called `canonical`). The add is transactional with the fetch: the remote is created, then fetched; if the fetch fails (bad url, unreachable repo) the remote is removed again, so nothing half-configured is left behind. Re-adding a remote that already points at the same url is a no-op; a name collision with a different url errors with a `git remote set-url` hint. Local-path remotes are not supported.

### `gitgum switch`

Pick a branch to switch to. Local and remote branches stream into the picker live, deduplicated.

Every selection lands the same way: end up on the branch, then bring it up to date via the [`pull`](#gitgum-pull) flow (fetch + integrate, ff-only by default, PR-aware). So:

- a local branch -> checkout, then pull
- a remote-only branch -> create a tracking branch (or switch to the existing local counterpart, re-pointing its tracking at this remote -- asked first when the two have diverged), then pull

a switch that does not reach its goal -- the pull declined, refused by git, or interrupted -- is taken back: tracking restored, and the checkout undone, so you end where you started.
- the branch you're already on (the `HEAD` row, selectable) -> a no-op checkout, then pull -- "update where I am" with no separate command

A branch with no upstream (a purely local branch) just reports there's nothing to pull; a detached HEAD stays unselectable (no branch to update).

### `gitgum branch`

Create a new branch and switch to it. Pick the start point from the same live picker `switch` uses -- including the current branch, and branches checked out in other worktrees -- then type the new name. Existing local branches are listed while you type, so a colliding name shows up before you commit to it; picking a remote branch, or a local branch that tracks one, fetches it first and cuts the new branch from the remote tip (not a possibly-stale local copy), with `--no-track` so a later `gg push` won't target someone else's branch.

On a detached HEAD the picker offers `HEAD (detached at <sha>)` as a start point, which is how commits made there stop being unreachable. `gg switch` shows the same row but refuses it -- a detached HEAD is not a branch to switch to.

### `gitgum status` (`gg s`)

Print one or more status sections, named by a comma-separated argument:

- `branch` (`b`) -- local branches with their upstreams
- `remote` (`r`) -- configured remotes
- `worktree` (`w`) -- linked worktrees
- `changes` (`c`) -- a tree-formatted view of the working-tree changes (modified files get an inline `(+a,-d)` line-change count)
- `head` (`h`) -- the current branch, its short sha and its upstream, as `* (origin/)main 1a2b3c4 [ahead 7]`. A merge, rebase, cherry-pick, revert or bisect in progress is reported under that line
- `all` (`a`) -- every section above, in that order

Sections render in the order given, and a repeated section moves to its last position -- `b,r,b` renders as `r,b`, and `all,b` is every section with `branch` at the end. Surrounding whitespace is ignored, so `gg status "b, r"` works. A single section prints bare; two or more get headers. `gg status` with no argument is `gg status changes,head`, and `gg status -a` / `--all` is `gg status all`.

On a detached HEAD, `head` names the commit and every ref that contains it -- local branches first, then remote-only branches, then tags, closest first. The `~N` suffix is the commit's distance below that ref, and is omitted when the commit sits off the ref's first-parent chain:

```
* HEAD cf10b5f (origin/)feat/x~1     # exactly one containing ref
* HEAD cf10b5f (no branch)           # a commit no ref can reach
* HEAD cf10b5f                       # several
    (origin/)feat/x~1
    feat/y~3
    v1.2.0~4
```

A stopped operation is printed there too, including when the working tree is clean and `changes` has nothing to say. A rebase names the branch, what it is onto, how far along, and whether it stopped to edit, on conflicts, or ready to continue, plus the last instruction and the next few:

```
* HEAD 083cdfe (no branch)
  rebasing topic onto f9ba3c7 (1/2, editing a commit)
    done  edit 083cdfe chore: two
    next  pick 0cfb447 chore: three
```

Pass `--flat` for a porcelain list instead of the change tree. Pass `--follow` / `-f` (optional `=N` interval, default 2s, min 1) to refresh the selected sections in an alt-screen with `j/k g/G PgUp/PgDn` scroll and `q` to exit; no remote ops run in follow mode.

### `gitgum tree` (`gg t`)

Print a colored commit graph across all branches, oldest at the top, so the checked-out commit ends up at the bottom (right above the next prompt) and stays visible after the output scrolls. Roughly:
```bash
git log --graph --oneline --all --decorate   # then reverse + flip diagonals
```
The graph is laid out by the in-tree [`src/graph`](src/graph) library rather than by `git log --graph`, which is what makes the reversed order and the HEAD placement possible.

Defaults to the last two weeks. `--since=<expr>` takes one of four forms:

- shorthand `<N><unit>` -- `2w`, `10d`, `1h`; units `s`/`m`/`h`/`d`/`w`/`y` (note `m` is minutes, not months)
- an ISO date -- `2024-01-01`, optionally with a time (`2024-01-01T09:30`)
- a bare integer -- depth, i.e. the last N commits
- empty -- the full history

Prose dates that `git log --since` would accept (`yesterday`, `3 weeks ago`) are not supported. Relative durations are measured back from the newest commit in the repo, not from now, so a tree stays useful on a repo you haven't touched in a while. `--all` / `-a` is an alias for `--since=`.

By default the checked-out commit (and anything descending from it) sinks to the bottom of the graph even when another branch has newer commits; `--no-head-float` turns that off and orders purely by date. `--reverse` / `-r` flips the whole graph to newest-first, which is mostly useful in follow mode. Pass `--follow` / `-f` (optional `=N` interval) for an auto-refreshing alt-screen view with `j/k g/G` scroll.

### `gitgum diff`

Show the working-tree diff as a coloured diffstat -- one row per file with a bar in proportion, sized to your terminal -- not a full patch. With no `--mode` it auto-cascades work -> index -> untracked -> head and shows the first non-empty level, so `gg diff` surfaces whatever there is to look at. `--mode` / `-m` locks to one level: `work` (unstaged), `index` (staged), `untracked`, or `head` (last commit). Pass `--follow` / `-f` (optional `=N` interval) for an auto-refreshing alt-screen view where number keys and `tab` pick and pin which levels are shown.

### `gitgum push`

Push the current branch. Picks a remote interactively when the branch has no upstream -- or has one git won't push to, such as a differently-named upstream under `push.default=simple` (typically the PR base) -- and otherwise confirms a push to the existing tracking branch. Name a remote -- `gg push <remote>`, or part of one to seed the picker -- to push there instead, even when the branch has an upstream; the upstream then moves to it.

When the branch pushes to its upstream, push first asks the remote where that branch is now -- one round trip, plus a fetch of just that branch when its tip is new here -- so it compares against fresh remote state rather than a stale tracking ref, then acts on where local sits: strictly ahead pushes as usual; the remote holding commits you lack (a plain push would be rejected as non-fast-forward) is handled without dropping you into a surprise rejection. If a `pull --rebase` would apply cleanly it offers to rebase and push the result; if it would conflict it errors and points you at `gg pull` to integrate manually. A branch that is merely behind is offered a fast-forward instead. Declining any of these -- or a rebase that would conflict -- offers the other remotes rather than stopping, and so does declining a remote you then pick. With none left, a decline says nothing was pushed and a conflict stays an error. A remote that can't be reached (no answer within 15 seconds counts) is handled the same way: the others are offered. If the push after a rebase fails, or you press Ctrl-C part-way, push undoes the rebase and puts any stashed changes back -- unless the remote turns out to have the push already, or can't be asked, in which case it keeps the rebase and prints how to undo it.

### `gitgum pull`

Fetch the current branch's upstream and integrate it. Reports "already up to date" when there's nothing new, fast-forwards when the branch is simply behind, and otherwise -- when the two have diverged -- picks the strategy interactively: rebase, merge, reset to the upstream (dropping the local commits, confirmed first), or leave as is. A merge or rebase that stops on a conflict is aborted, so the branch is left as it was. Uncommitted tracked changes are stashed before the pull and popped after, matching the other commands. A shallow clone stays shallow: only new commits are fetched, old history is not backfilled. Errors if the branch has no upstream configured.

On a `checkout-pr` branch (which has no upstream, see [`checkout-pr`](#gitgum-checkout-pr)) pull instead re-fetches the PR head: fast-forwards if the branch is behind, and on a diverged PR (force-push, or local commits) asks before resetting the branch to the PR head.

### `gitgum delete`

Interactively delete a local branch and optionally its remote tracking branch. The command will:
- Let you select a branch from the picker
- Warn before deleting `main` or `master`
- Prompt to switch branches if you're trying to delete the current branch
- Detect remote tracking branches and ask whether to delete them
- Attempt a safe delete first (`git branch -d`), falling back to force delete (`git branch -D`) with confirmation

### `gitgum clean`

Discard working-tree changes and untracked files. Flags: `--changes`, `--untracked`, `--ignored`, `--all`, `--yes`.

### `gitgum empty`

Create an empty commit (`--allow-empty`) and optionally push it. Useful for kicking CI.

### `gitgum checkout-pr`

Pick an open PR from a remote (`refs/pull/N/head` or `/merge`) and check it out locally as `pr/<remote>/<number>` (e.g. `pr/origin/51`), so the branch reads as a PR at a glance. The PR's identity (remote, number, head/merge) is recorded in repo-local config on the branch, which lets a later `gg pull` re-fetch the PR head even though the branch has no upstream. Re-running on an existing PR branch offers to reset it to the latest PR state.

### `gitgum replay-list A B`

List commits on branch A that have diverged from trunk/base branch B, in chronological order. Equivalent to:
```bash
git rev-list $(git merge-base A B)..A --reverse
```
Useful for identifying the feature commits on a branch that need to be replayed or cherry-picked onto another base.

### `gitgum release patch|minor|major`

Bump `VERSION` (or fall back to the latest `vX.Y.Z` tag), commit, and create an annotated tag. Prompts (default no) when not on `main`. If the working tree has tracked uncommitted changes, prompts to auto-stash them (untracked files are left alone, partial-hunk staging is preserved on restore). Push is left manual so the result can be inspected. If HEAD is already a release (a `release: vX.Y.Z` commit with that tag at HEAD) it does nothing but print the push command; `--force` / `-f` bumps again on top of it.

Before committing, scans every tracked text file for lines mentioning the current version (line contains the word "version" + a boundaried token match), and offers them in a multi-select picker. Picked lines get a plain string-replace bump (no language-specific parsing) and ride in the release commit. Esc / no picks skips the auto-edits; the release proceeds either way. Binary files and files larger than 4 MiB are soft-skipped.

### `gitgum worktree-switch [N]` (`gg w`, `gg w+`, `gg w-`)

`cd` between the worktrees of the current repo. Worktrees are numbered by [`gg doctor`](#gitgum-doctor)'s naming rule -- `<repo>` is 1, `<repo>-N` is N -- and only worktrees that follow it, sitting beside the main one, count; anything else (a bare entry, a pruned one, a worktree named after its branch) is ignored. `<repo>` is the forge repo name when the remotes agree on one, else the main worktree's own directory name.

- `gg w 3` -- go to `<repo>-3`; an unknown number errors, listing the ones that exist
- `gg w` / `gg w+` -- cycle to the next number, wrapping from the highest back to 1; from a directory that isn't a numbered worktree it lands on 1
- `gg w-` -- cycle to the previous number, wrapping from 1 back to the highest; from a directory that isn't a numbered worktree it lands on the highest

The long spellings are `worktree-switch+` and `worktree-switch-`. Before the switch, the worktree being left and the one being entered are each printed the way [`gg status head`](#gitgum-status-gg-s) prints them:

```
* (lczyk/)main 87538fa
* (lczyk/)feat/x 1a2b3c4 [ahead 2]
```

The binary itself only prints the chosen path on stdout (a subdirectory of a worktree counts as that worktree) -- those two lines go to stderr; the `cd` happens in the [shell function](#the-cd-wrapper) `gg completion --cd` prints. Nothing is stashed or checked out -- it's a `cd`.

### `gitgum completion [--cd] fish|bash|zsh|nu`

Print the shell completion script for the given shell, or with `--cd` the [wrapper function](#the-cd-wrapper) that lets `worktree-switch` change directory.

### `gitgum doctor`

Diagnose known inconsistencies in the repo's remote / worktree layout and branch naming. Diagnose-only: it prints findings and always exits 0, never changing anything. Each finding is `fixable` (a deterministic issue, with a suggested command printed underneath) or `warning` (something gg can't safely resolve for you). A clean repo prints `no issues found.` The checks:

- `remote-naming` -- a remote on a known forge (github, gitlab, codeberg, launchpad) should be named after its user/org, not `origin` (fixable rename).
- `upstream-consistency` -- local branches should all track a single remote (warning).
- `dir-naming` / `worktree-parent` / `adjacent-worktree` -- worktree dirs should match `<repo>` / `<repo>-N`, sit next to the main worktree, and sibling dirs matching that pattern that aren't worktrees of this repo are flagged as likely stray clones.
- `pr-branch-naming` -- a branch from the old `pr-N` scheme should be renamed to `pr/<remote>/<number>` (see [`checkout-pr`](#gitgum-checkout-pr)); fixable when the remote is unambiguous (a sole remote, or a sole forge remote), a warning otherwise.
- `prunable-worktree` -- a registered worktree whose directory is gone (fixable by pruning).
- `gone-upstream` -- a branch whose upstream was deleted on the remote (warning; suggests either unsetting the upstream or deleting the branch).
- `duplicate-remote` -- two remotes pointing at the same url (warning).
- `cd-wrapper` -- the [shell function](#the-cd-wrapper) behind `gg w` is not installed in the calling shell (fixable; the fix names your `$SHELL`). Detected via a marker the function sets, so this is about the shell you ran doctor from, not the repo.

## `fuzzyfinder` (`ff`) — the standalone CLI

`bin/fuzzyfinder` is a small `fzf`-like CLI built on the same library. Reads items from stdin (one per line), writes the selection to stdout. Stream-friendly — items appear in the picker as they arrive:

```bash
find . -type f | ff
git branch --format='%(refname:short)' | ff -p 'branch> ' | xargs git checkout
```

Flags: `-m`/`--multi`, `-q`/`--query`, `-p`/`--prompt`, `--header`, `-1`/`--select-1`, `--reverse`, `--fast`, `--height=N`, `-v`/`--version`. Exit codes match `fzf` where reasonable: 0 success, 1 no match, 130 cancelled, 2 IO/flag error.

`--height=N` renders the picker inline at the bottom N rows of the terminal (preserves prior output above) instead of taking over the full screen. `0` (default) is fullscreen; positive N is exact rows; negative N is `terminal_rows + N`.

## Layout

- [`cmd/gitgum`](cmd/gitgum) — gitgum binary entry point
- [`cmd/fuzzyfinder`](cmd/fuzzyfinder) — `ff` binary entry point
- [`src/commands`](src/commands) -- one subcommand per `flags.Commander`, split across one or more files (dispatch separate from core logic where it earns its keep)
- [`src/filetree`](src/filetree) -- draws paths as a box-drawing tree; shared by `gg status`, `gg clean`, `gg diff` and the dirty-tree prompts
- [`src/fuzzyfinder`](src/fuzzyfinder) — picker library (originally a fork of `ktr0731/go-fuzzyfinder`, now substring-only matching and a custom renderer)
- [`src/litescreen`](src/litescreen) — standalone tcell-free ANSI renderer; powers inline (`--height`) mode
- [`internal/git`](internal/git) — git operations (the `Repo` type for parallel-safe tests, plus CWD-based free functions)
- [`internal/doctor`](internal/doctor) -- repo-health rules and the `Diagnose` engine behind `gg doctor` (presentation-free)
- [`internal/ui`](internal/ui) — picker helpers (`Select`, `Confirm`, `ErrCancelled`)
- [`internal/strutil`](internal/strutil) — string helpers
- [`internal/testutil/temp_repo`](internal/testutil/temp_repo) — test fixtures

## Known gaps

- **submodules**: not designed or tested with submodules in mind. behaviour is undefined when run inside a repo containing submodules — output may be incomplete or inconsistent. tracked as future work.

## Vendored licences

- [`src/fuzzyfinder/`](src/fuzzyfinder) derives from a vendored copy of `github.com/ktr0731/go-fuzzyfinder` (MIT). Original licence at [LICENSE-go-fuzzyfinder](LICENSE-go-fuzzyfinder).
- [`src/litescreen/`](src/litescreen) was developed based on `junegunn/fzf`'s `LightRenderer` (MIT). Code is freshly written, not copied; credit at [LICENSE-fzf](LICENSE-fzf).

## ToDo's

- [x] finish porting from bash version (what other commands do we want?)
- [x] integration tests with mock git repositories
- [x] ? unify switch
- [ ] make switch work well when offline
- [ ] de-novo shell completions
- [ ] redo `--fast`
- [x] display pages instead of rows