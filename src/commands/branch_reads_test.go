package commands

import (
	"bytes"
	"context"
	"strings"
	"testing"
	"time"

	"github.com/lczyk/assert"
	"github.com/lczyk/assert/require"
	"github.com/lczyk/gitgum/internal/git"
	"github.com/lczyk/gitgum/internal/testutil/temp_repo"
)

// Two ref listings serve the whole picker: one over refs/heads and one over
// refs/remotes. It used to be one listing per remote plus a tracking-remote
// lookup per local branch plus a worktree listing.
func TestStreamBranches_ReadsRefsOnce(t *testing.T) {
	local, remote := temp_repo.NewRepoWithRemote(t)
	temp_repo.RunGit(t, local, "remote", "add", "second", remote)
	temp_repo.RunGit(t, local, "fetch", "--all")
	temp_repo.RunGit(t, local, "branch", "feature")
	temp_repo.RunGit(t, local, "branch", "other")

	r := git.Repo{Dir: local}
	remotes, err := r.GetRemotes()
	require.NoError(t, err, "listing remotes")
	assert.Equal(t, len(remotes), 2)

	calls := gitShim(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var errBuf bytes.Buffer
	src := streamBranches(ctx, r, &errBuf, "main", "", remotes, branchStreamOpts{})

	var sawRemote bool
	for range 50 {
		time.Sleep(10 * time.Millisecond)
		for _, item := range src.Items() {
			if strings.HasPrefix(item, "remote: second/") {
				sawRemote = true
			}
		}
		if sawRemote {
			break
		}
	}
	assert.That(t, sawRemote, "picker should list the second remote's branches, got %v", src.Items())
	assert.Equal(t, errBuf.String(), "")

	assert.Equal(t, countCalls(calls(), "branch"), 0)
	assert.Equal(t, countCalls(calls(), "worktree"), 0)
	assert.Equal(t, countCalls(calls(), "for-each-ref"), 2)
}

// delete reads the local branches up front for its empty-repo guard; the
// picker takes those rather than asking again.
func TestStreamBranches_TakesCallerLocals(t *testing.T) {
	dir := temp_repo.NewRepo(t)
	temp_repo.RunGit(t, dir, "branch", "feature")

	locals, err := git.Repo{Dir: dir}.LocalBranches()
	require.NoError(t, err, "listing local branches")

	calls := gitShim(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var errBuf bytes.Buffer
	streamBranches(ctx, git.Repo{Dir: dir}, &errBuf, "main", "", nil,
		branchStreamOpts{locals: locals})

	assert.Equal(t, countCalls(calls(), "for-each-ref"), 0)
}

// Every doctor check reads from one set of answers, each listing taken once.
func TestDoctorCommand_ReadsEachFactOnce(t *testing.T) {
	local, remote := temp_repo.NewRepoWithRemote(t)
	temp_repo.RunGit(t, local, "remote", "add", "second", remote)
	temp_repo.RunGit(t, local, "branch", "feature")

	calls := gitShim(t)
	var buf strings.Builder
	cmd := &DoctorCommand{cmdIO: cmdIO{Out: &buf, Repo: git.Repo{Dir: local}}}
	require.NoError(t, cmd.Execute(nil), "doctor should succeed")

	assert.Equal(t, countExact(calls(), "remote"), 1)
	assert.Equal(t, countExact(calls(), "remote", "get-url", "origin"), 1)
	assert.Equal(t, countExact(calls(), "remote", "get-url", "second"), 1)
	assert.Equal(t, countCalls(calls(), "for-each-ref"), 2) // refs/heads, refs/remotes
	assert.Equal(t, countCalls(calls(), "worktree"), 1)
}

func TestBranchFeed_CopyText(t *testing.T) {
	src := newBranchFeed()
	src.add("local: main"+currentBranchMarker, branchPick{kind: localBranch, branch: "main"}, 0)
	src.add("remote: origin/dev", branchPick{kind: remoteBranch, branch: "dev", remote: "origin"}, 0)
	assert.Equal(t, src.copyText(0), "main")
	assert.Equal(t, src.copyText(1), "origin/dev")
	assert.Equal(t, src.copyText(7), "")
}
