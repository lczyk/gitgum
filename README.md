# gitgum

<img src="assets/logo_01.png" alt="gitgum logo" align="right" width="300">

![GitHub go.mod Go version](https://img.shields.io/github/go-mod/go-version/lczyk/gitgum)

![GitHub Tag](https://img.shields.io/github/v/tag/lczyk/gitgum?label=release)

[![lint_and_test](https://github.com/lczyk/gitgum/actions/workflows/lint_and_test.yml/badge.svg)](https://github.com/lczyk/gitgum/actions/workflows/lint_and_test.yml)

A bunch of git commands with an interactive fuzzy-finder UI (used to be [gum](https://github.com/charmbracelet/gum), hence the name). The features are very tailored to the kind of workflows I have, but nothing work-specific is encoded in.

## Requirements

- `git` >= 2.35.2 (Mar 2022). gg checks the installed version on first use and fails loudly below the floor.

The picker is the in-tree [`src/fuzzyfinder`](src/fuzzyfinder) library -- a slimmed-down fork of [`ktr0731/go-fuzzyfinder`](https://github.com/ktr0731/go-fuzzyfinder). No external `fzf` binary is required.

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

Commands can have a short alias: `gg b` is `gg branch`, `gg d` is `gg diff`, `gg p` is `gg push`, `gg s` is `gg status`, `gg sw` is `gg switch`, `gg t` is `gg tree`. Aliases are listed in `gg --help` next to their command, and the completions treat them like the full name. The scripts are generated from the command definitions, so they cannot lag behind a flag.

Nushell checks a call against the completion signatures before running it, and its parser has no notion of a flag whose value is optional or attached. Under nushell write `-n 5` rather than `-n5`, and `-w5` rather than `--watch=5`.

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

### `gitgum switch` (`gg sw`)

Pick a branch to switch to. Local and remote branches stream into the picker live, deduplicated. Ctrl-Y copies the name of the branch under the cursor (see [the clipboard](#mouse-and-clipboard)).

Every selection lands the same way: check out the branch, then bring it up to date via the [`pull`](#gitgum-pull) flow (fetch + integrate, ff-only by default, PR-aware):

- a local branch -> checkout, then pull
- a remote-only branch -> create a tracking branch (or switch to the existing local counterpart, re-pointing its tracking at this remote -- asked first when the two have diverged), then pull
- the branch you're already on (the `HEAD` row, selectable) -> a no-op checkout, then pull ("update where I am" with no separate command)

A switch that does not reach its goal -- because it is cancelled, fails, or is interrupted -- is undone: tracking is restored and the checkout is reverted so you end where you started (declining the pull or a reset keeps you on the branch, and discarded changes stay discarded).

Apart from `checkout-pr` branches, a branch with no upstream of its own (a purely local branch, or one still tracking the branch it was cut off) reports there's nothing to pull, unless a remote has a branch of the same name, in which case switch offers to track it; a detached HEAD stays unselectable.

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

Sections render in the order given, and a repeated section moves to its last position -- `b,r,b` renders as `r,b`. Surrounding whitespace is ignored, so `gg status "b, r"` works. A single section prints bare; two or more get headers. `gg status` with no argument is `gg status changes,head`, and `gg status -a` / `--all` is every section, in the order listed above.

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

Pass `--flat` for a porcelain list instead of the change tree. Pass `--watch` / `-w` to redraw the selected sections every 2s in an alt-screen with `j/k g/G PgUp/PgDn` or mouse wheel scroll and `q` to exit; no remote ops run in watch mode. The interval can be attached, in seconds or as a duration (`-w5`, `-w=500ms`, `--watch=1m`), and is never shorter than 1s.

### `gitgum tree` (`gg t`)

Print a colored commit graph across all branches, oldest at the top, so the checked-out commit ends up at the bottom (right above the next prompt) and stays visible after the output scrolls. Roughly:
```bash
git log --graph --oneline --all --decorate   # then reverse + flip diagonals
```
The graph is laid out by the in-tree [`src/graph`](src/graph) library rather than by `git log --graph`, which is what makes the reversed order and the HEAD placement possible.

Shows the newest 20 commits, counted by date across all branches. `-n N` / `--max-count N` asks for another number and `-n -1` for the full history; the number can be attached (`-n100`, `-n=100`, `-n-1`).

The checked-out commit (and anything descending from it) sinks to the bottom of the graph even when another branch has newer commits. A checked-out commit older than the newest N is drawn anyway, along with the commits linking it to them. `--reverse` / `-r` flips the whole graph to newest-first, which is mostly useful in watch mode. Pass `--watch` / `-w` (optional attached interval, as for [`status`](#gitgum-status-gg-s)) for an auto-refreshing alt-screen view with `j/k g/G` scroll.

### `gitgum diff [LEVEL]` (`gg d`)

Show the working-tree diff as a coloured diffstat -- one row per file with a bar in proportion, sized to your terminal -- not a full patch. With no argument it cascades work -> index -> untracked -> head and shows the first non-empty level, so `gg diff` surfaces whatever there is to look at. Naming a level shows that one alone: `work` (unstaged), `index` (staged), `untracked`, or `head` (last commit). Pass `--watch` / `-w` (optional attached interval) for an auto-refreshing alt-screen view where number keys and `tab` pick and pin which levels are shown.

### `gitgum push`

Push the current branch. Picks a remote interactively when the branch has no upstream -- or has one git won't push to, such as a differently-named upstream under `push.default=simple` (typically the PR base) -- and otherwise confirms a push to the existing tracking branch. Pass `<remote>` (or part of one to seed the picker) to push elsewhere even when the branch has an upstream; the upstream moves to it.

Before pushing to an upstream, push queries the remote for that branch's current tip (one round trip, plus a single-branch fetch if the tip is new) so it compares against live remote state rather than a stale tracking ref:

- strictly ahead -> pushes normally
- behind -> offers a fast-forward
- diverged -> if `pull --rebase` would apply cleanly, offers to rebase and push; if it would conflict, points you to `gg pull` and offers the other remotes (an error if there are none)

Declining any offer, a predicted rebase conflict, or failing to reach a remote (15s timeout) offers the remaining remotes instead of stopping; declining a chosen remote does the same. With no remotes left, a decline reports nothing was pushed, while a conflict or an unreachable remote stays an error. If you press Ctrl-C part-way, or if the push after a rebase fails, push undoes the rebase or fast-forward and restores stashed changes -- unless the remote already has the commit (the rebase stays), or gg can't tell (it stays, and gg prints how to undo it).

### `gitgum pull`

Fetch the current branch's upstream and integrate it. Reports "already up to date" when there's nothing new, fast-forwards when simply behind, and prompts for a strategy when diverged: rebase, merge, reset to upstream (confirmed first, dropping local commits), or leave as is. A merge or rebase that hits a conflict is aborted so the branch stays unchanged. When there's something to integrate and tracked files have uncommitted changes, pull asks to abort, stash (popped after), or discard them along with untracked files (cannot be undone). Shallow clones stay shallow (only new commits are fetched, without backfilling history).

Apart from `checkout-pr` branches (below), pull only integrates a remote branch of the same name. A branch with no upstream, or one tracking a differently-named branch (typically `<remote>/main`, inherited when cut off it), errors rather than integrating the other branch -- unless a remote has a branch of the same name (e.g. after a push without `-u`). When one does, pull offers to track it (yes/no for one remote, a picker for several led by the already-tracked remote) and pulls through it. Declining leaves tracking alone and pulls nothing; declining the integration that follows keeps the new tracking; a failed or cancelled pull reverts tracking to what it was. `gitgum switch` makes the same offer before switching so a cancel leaves you where you were.

On a `checkout-pr` branch (which has no upstream, see [`checkout-pr`](#gitgum-checkout-pr)), pull instead re-fetches the PR head: fast-forwards if behind, and asks before resetting to the PR head if diverged (force-push or local commits).

### `gitgum delete`

Interactively delete a local branch and optionally its remote tracking branch:

- pick a branch from the picker (the current branch is shown but can't be selected)
- warn before deleting `main` or `master`
- ask whether to delete the remote branch too when tracking a same-named branch (an upstream of another name, such as `<remote>/main`, is never offered)
- if the branch isn't merged into `HEAD`, confirm before force deleting (`git branch -D`), otherwise `git branch -d`

### `gitgum clean`

Discard working-tree changes and untracked files, after listing them and asking. `--ignored` takes ignored files too, and `--yes` / `-y` skips the question.

### `gitgum empty`

Create an empty commit (`--allow-empty`) and optionally push it. Useful for kicking CI.

### `gitgum checkout-pr`

Pick an open PR from a remote (`refs/pull/N/head` or `/merge`) and check it out locally as `pr/<remote>/<number>` (e.g. `pr/origin/51`), so the branch reads as a PR at a glance. The PR's identity (remote, number, head/merge) is recorded in repo-local config on the branch, which lets a later `gg pull` re-fetch the PR head even though the branch has no upstream. Re-running on an existing PR branch offers to reset it to the latest PR state.

### `gitgum release patch|minor|major`

Bump `VERSION` (or fall back to the latest `vX.Y.Z` tag), commit, and create an annotated tag. Prompts (default no) when not on `main`. If the working tree has tracked uncommitted changes, prompts to auto-stash them (untracked files are left alone, partial-hunk staging is preserved on restore). Push is left manual so the result can be inspected. If HEAD is already a release (a `release: vX.Y.Z` commit with that tag at HEAD) it does nothing but print the push command; `--force` / `-f` bumps again on top of it.

Before committing, scans every committed text file for lines mentioning the current version (line contains the word "version" + a boundaried token match), and offers them in a multi-select picker. Picked lines get a plain string-replace bump (no language-specific parsing) and ride in the release commit. Esc / no picks skips the auto-edits and the release proceeds. Ctrl-C cancels the release. Uncommitted changes are only stashed or discarded after this last question. Binary files and files larger than 4 MiB are soft-skipped.

### `gitgum completion fish|bash|zsh|nu`

Print the shell completion script for the given shell.

### `gitgum doctor`

Diagnose known inconsistencies in the repo's remote / worktree layout and branch naming. Diagnose-only: it prints findings and always exits 0, never changing anything. Each finding is `fixable` (a deterministic issue, with a suggested command printed underneath) or `warning` (something gg can't safely resolve for you). A clean repo prints `no issues found.` The checks:

- `remote-naming` -- a remote on a known forge (github, gitlab, codeberg, launchpad) should be named after its user/org, not `origin` (fixable rename).
- `upstream-consistency` -- local branches should all track remotes of the same repo, told by the last segment of the remote url. Several remotes of one repo (say `main` on the shared repo, feature branches on a personal copy) are fine (warning).
- `dir-naming` / `worktree-parent` / `adjacent-worktree` -- worktree dirs should match `<repo>` / `<repo>-N`, sit next to the main worktree, and sibling dirs matching that pattern that aren't worktrees of this repo are flagged as likely stray clones.
- `pr-branch-naming` -- a branch from the old `pr-N` scheme should be renamed to `pr/<remote>/<number>` (see [`checkout-pr`](#gitgum-checkout-pr)); fixable when the remote is unambiguous (a sole remote, or a sole forge remote), a warning otherwise.
- `prunable-worktree` -- a registered worktree whose directory is gone (fixable by pruning).
- `gone-upstream` -- a branch whose upstream was deleted on the remote (warning; suggests either unsetting the upstream or deleting the branch).
- `untracked-namesake` -- a branch that tracks nothing while a remote has a branch of the same name, which is what a push without `-u` leaves (fixable with `--set-upstream-to`; a warning listing each candidate when several remotes have one).
- `mismatched-upstream` -- a branch tracking a differently-named remote branch (typically `<remote>/main`, inherited from cutting it off main) while its namesake exists on a remote (warning, since tracking main can be deliberate; suggests retargeting to the namesake, preferring the tracked remote's). `gitgum pull` and `gitgum switch` offer the same retarget.
- `duplicate-remote` -- two remotes pointing at the same url (warning).

## `fuzzyfinder` (`ff`) -- the standalone CLI

`bin/fuzzyfinder` is a small `fzf`-like CLI built on the same library. Reads items from stdin (one per line), writes the selection to stdout. Stream-friendly -- items appear in the picker as they arrive:

```bash
find . -type f | ff
git branch --format='%(refname:short)' | ff -p 'branch> ' | xargs git checkout
```

Flags: `-m`/`--multi`, `-q`/`--query`, `-p`/`--prompt`, `--header`, `-1`/`--select-1`, `--reverse`, `--fast`, `--print-query`, `--ansi`, `--no-negate`, `--height=N`, `--mouse`, `--completion`, `-v`/`--version`. Exit codes match `fzf` where reasonable: 0 success, 1 no match, 130 cancelled, 2 IO/flag error.

`--height=N` renders the picker inline at the bottom of the terminal (preserves prior output above) instead of taking over the full screen. `0` (default) is fullscreen; positive N is N rows of items, plus the prompt and header; negative N is `terminal_rows + N` in all.

### Mouse and clipboard

`--mouse` turns the mouse on: the wheel moves the cursor, a click moves the cursor to an item, and a click on the item under the cursor picks it. With `--multi`, a right click toggles an item. Selecting text in the terminal then needs shift held.

Ctrl-Y copies the item under the cursor. It asks the terminal to do so (OSC 52), so it works over ssh, but the terminal has to allow it. Inside tmux that takes `set -s set-clipboard on`.

## Layout

- [`cmd/gitgum`](cmd/gitgum) -- gitgum binary entry point
- [`cmd/fuzzyfinder`](cmd/fuzzyfinder) -- `ff` binary entry point
- [`src/commands`](src/commands) -- one subcommand per `flags.Commander`, split across one or more files (dispatch separate from core logic where it earns its keep)
- [`src/filetree`](src/filetree) -- draws paths as a box-drawing tree; shared by `gg status`, `gg clean`, `gg diff` and the dirty-tree prompts
- [`src/fuzzyfinder`](src/fuzzyfinder) -- picker library (originally a fork of `ktr0731/go-fuzzyfinder`, now substring-only matching and a custom renderer)
- [`src/litescreen`](src/litescreen) -- ANSI renderer that uses tcell's types without tcell's screen; default backend for `fuzzyfinder` (fullscreen and inline `--height` mode)
- [`internal/git`](internal/git) -- git operations on a `Repo`; the zero value targets the cwd
- [`internal/doctor`](internal/doctor) -- repo-health rules and the `Diagnose` engine behind `gg doctor` (presentation-free)
- [`internal/ui`](internal/ui) -- picker helpers (`Select`, `Confirm`, `ErrCancelled`)
- [`internal/strutil`](internal/strutil) -- string helpers
- [`internal/testutil/temp_repo`](internal/testutil/temp_repo) -- test fixtures

## Known gaps

- **submodules**: not designed or tested with submodules in mind. behaviour is undefined when run inside a repo containing submodules -- output may be incomplete or inconsistent. tracked as future work.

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