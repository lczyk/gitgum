package commands

import (
	"errors"
	"strings"
	"testing"

	"github.com/lczyk/assert"
	"github.com/lczyk/assert/require"
	"github.com/lczyk/gitgum/internal/git"
	"github.com/lczyk/gitgum/internal/testutil/temp_repo"
	"github.com/lczyk/gitgum/internal/ui"
)

// untrackedPushed leaves local on a branch "feat" that was pushed to origin
// without -u, so origin/feat exists locally but feat tracks nothing. Returns
// the local dir, the bare remote and feat's local tip.
func untrackedPushed(t *testing.T) (local, remote, tip string) {
	t.Helper()
	local, remote = temp_repo.NewRepoWithRemote(t)
	temp_repo.RunGit(t, local, "checkout", "-b", "feat")
	temp_repo.CreateCommit(t, local, "feat.txt", "x", "feat: local work")
	temp_repo.RunGit(t, local, "push", "origin", "feat")
	tip = strings.TrimSpace(temp_repo.RunGit(t, local, "rev-parse", "HEAD"))
	return local, remote, tip
}

// advanceRemoteBranch pushes a new commit onto branch of the bare remote from a
// throwaway clone and returns the new tip.
func advanceRemoteBranch(t *testing.T, remoteBare, branch string) string {
	t.Helper()
	other := t.TempDir()
	temp_repo.RunGit(t, other, "clone", "--branch", branch, remoteBare, ".")
	temp_repo.RunGit(t, other, "config", "user.name", "Other User")
	temp_repo.RunGit(t, other, "config", "user.email", "other@example.com")
	temp_repo.RunGit(t, other, "config", "commit.gpgsign", "false")
	temp_repo.RunGit(t, other, "config", "core.hooksPath", ".git/hooks")
	temp_repo.CreateCommit(t, other, "upstream.txt", "y", "feat: upstream work")
	temp_repo.RunGit(t, other, "push", "origin", branch)
	return strings.TrimSpace(temp_repo.RunGit(t, other, "rev-parse", "HEAD"))
}

// trackingConfig is the raw branch.<name>.remote / .merge pair, "" when unset --
// readable whether or not the remote-tracking ref exists.
func trackingConfig(t *testing.T, dir, branch string) string {
	t.Helper()
	remote, err := git.Repo{Dir: dir}.BranchConfigGet(branch, "remote")
	require.NoError(t, err)
	merge, err := git.Repo{Dir: dir}.BranchConfigGet(branch, "merge")
	require.NoError(t, err)
	if remote == "" && merge == "" {
		return ""
	}
	return remote + " " + merge
}

func headIn(t *testing.T, dir string) string {
	t.Helper()
	return strings.TrimSpace(temp_repo.RunGit(t, dir, "rev-parse", "HEAD"))
}

// One namesake, yes: the branch starts tracking it and pulls through it.
func TestPullCommand_NamesakeTrackAndPull(t *testing.T) {
	t.Parallel()
	local, remote, _ := untrackedPushed(t)
	newTip := advanceRemoteBranch(t, remote, "feat")

	var buf strings.Builder
	stub := &stubSelector{confirmAnswers: []bool{true}}
	cmd := &PullCommand{cmdIO: cmdIO{Out: &buf, UI: stub, Repo: git.Repo{Dir: local}}}
	require.NoError(t, cmd.Execute(nil))

	require.Equal(t, len(stub.confirmCalls), 1)
	assert.ContainsString(t, stub.confirmCalls[0].Prompt, "'origin/feat' exists")
	assert.Equal(t, trackingConfig(t, local, "feat"), "origin refs/heads/feat")
	assert.Equal(t, headIn(t, local), newTip)
	assert.ContainsString(t, buf.String(), "Pulled 'origin/feat'")
}

// One namesake, no: a decline -- exit 0, nothing tracked, nothing pulled.
func TestPullCommand_NamesakeDeclined(t *testing.T) {
	t.Parallel()
	local, remote, tip := untrackedPushed(t)
	advanceRemoteBranch(t, remote, "feat")

	var buf strings.Builder
	stub := &stubSelector{confirmAnswers: []bool{false}}
	cmd := &PullCommand{cmdIO: cmdIO{Out: &buf, UI: stub, Repo: git.Repo{Dir: local}}}
	require.NoError(t, cmd.Execute(nil))

	assert.ContainsString(t, buf.String(), "Left 'local/feat' untracked")
	assert.Equal(t, trackingConfig(t, local, "feat"), "")
	assert.Equal(t, headIn(t, local), tip)
}

// One namesake, Esc: a cancel, nothing changed.
func TestPullCommand_NamesakeCancelled(t *testing.T) {
	t.Parallel()
	local, _, tip := untrackedPushed(t)

	stub := &stubSelector{confirmErrs: []error{ui.ErrCancelled}}
	cmd := &PullCommand{cmdIO: cmdIO{UI: stub, Repo: git.Repo{Dir: local}}}
	assert.ErrorIs(t, cmd.Execute(nil), ui.ErrCancelled)

	assert.Equal(t, trackingConfig(t, local, "feat"), "")
	assert.Equal(t, headIn(t, local), tip)
}

// Namesakes on several remotes: a picker, and the pick is what gets tracked.
func TestPullCommand_NamesakeSeveralPicked(t *testing.T) {
	t.Parallel()
	local, _, _ := untrackedPushed(t)
	forkBare := t.TempDir()
	temp_repo.RunGit(t, forkBare, "init", "--bare")
	temp_repo.RunGit(t, local, "remote", "add", "fork", forkBare)
	temp_repo.RunGit(t, local, "push", "fork", "feat")

	stub := &stubSelector{selectAnswers: []string{"fork/feat"}}
	cmd := &PullCommand{cmdIO: cmdIO{Out: &strings.Builder{}, UI: stub, Repo: git.Repo{Dir: local}}}
	require.NoError(t, cmd.Execute(nil))

	require.Equal(t, len(stub.selectCalls), 1)
	assert.EqualArrays(t, stub.selectCalls[0].Options, []string{"fork/feat", "origin/feat", pullNamesakeLeaveLabel})
	assert.Equal(t, trackingConfig(t, local, "feat"), "fork refs/heads/feat")
}

// Namesakes on several remotes, "leave untracked": a decline.
func TestPullCommand_NamesakeSeveralLeft(t *testing.T) {
	t.Parallel()
	local, _, _ := untrackedPushed(t)
	forkBare := t.TempDir()
	temp_repo.RunGit(t, forkBare, "init", "--bare")
	temp_repo.RunGit(t, local, "remote", "add", "fork", forkBare)
	temp_repo.RunGit(t, local, "push", "fork", "feat")

	var buf strings.Builder
	stub := &stubSelector{selectAnswers: []string{pullNamesakeLeaveLabel}}
	cmd := &PullCommand{cmdIO: cmdIO{Out: &buf, UI: stub, Repo: git.Repo{Dir: local}}}
	require.NoError(t, cmd.Execute(nil))

	assert.ContainsString(t, buf.String(), "Left 'local/feat' untracked")
	assert.Equal(t, trackingConfig(t, local, "feat"), "")
}

// A namesake only counts on an exact name: origin/feat/sub is not feat's.
func TestPullCommand_NamesakeExactNameOnly(t *testing.T) {
	t.Parallel()
	local, _ := temp_repo.NewRepoWithRemote(t)
	temp_repo.RunGit(t, local, "push", "origin", "HEAD:refs/heads/x/feat")
	temp_repo.RunGit(t, local, "fetch", "origin")
	temp_repo.RunGit(t, local, "checkout", "-b", "feat")

	stub := &stubSelector{}
	cmd := &PullCommand{cmdIO: cmdIO{UI: stub, Repo: git.Repo{Dir: local}}}
	err := cmd.Execute(nil)
	assert.Error(t, err, assert.AnyError)
	assert.ContainsString(t, err.Error(), "no upstream configured")
	assert.Equal(t, len(stub.confirmCalls), 0)
}

// Yes, then the fetch fails: the tracking is taken back, so the branch ends
// untracked as it started.
func TestPullCommand_NamesakeFetchFailRollsBack(t *testing.T) {
	t.Parallel()
	local, _, tip := untrackedPushed(t)
	temp_repo.RunGit(t, local, "remote", "set-url", "origin", t.TempDir()+"/missing")

	var errBuf strings.Builder
	stub := &stubSelector{confirmAnswers: []bool{true}}
	cmd := &PullCommand{cmdIO: cmdIO{Out: &strings.Builder{}, Err: &errBuf, UI: stub, Repo: git.Repo{Dir: local}}}
	assert.Error(t, cmd.Execute(nil), assert.AnyError)

	assert.Equal(t, trackingConfig(t, local, "feat"), "")
	assert.Equal(t, headIn(t, local), tip)
	assert.ContainsString(t, errBuf.String(), "Restored the tracking of 'local/feat' to no upstream")
}

// Yes, then Esc at the diverged-mode picker: a cancel, so the tracking set a
// moment earlier is taken back too.
func TestPullCommand_NamesakeModeCancelRollsBack(t *testing.T) {
	t.Parallel()
	local, remote, _ := untrackedPushed(t)
	advanceRemoteBranch(t, remote, "feat")
	temp_repo.CreateCommit(t, local, "more.txt", "z", "feat: more local work")
	tip := headIn(t, local)

	stub := &stubSelector{confirmAnswers: []bool{true}, selectErrs: []error{ui.ErrCancelled}}
	cmd := &PullCommand{cmdIO: cmdIO{Out: &strings.Builder{}, Err: &strings.Builder{}, UI: stub, Repo: git.Repo{Dir: local}}}
	assert.ErrorIs(t, cmd.Execute(nil), ui.ErrCancelled)

	assert.Equal(t, trackingConfig(t, local, "feat"), "")
	assert.Equal(t, headIn(t, local), tip)
}

// Yes, then "leave as is" at the diverged-mode picker: the tracking was its
// own answer and stays, only the integration is declined.
func TestPullCommand_NamesakeModeLeaveKeepsTracking(t *testing.T) {
	t.Parallel()
	local, remote, _ := untrackedPushed(t)
	advanceRemoteBranch(t, remote, "feat")
	temp_repo.CreateCommit(t, local, "more.txt", "z", "feat: more local work")
	tip := headIn(t, local)

	stub := &stubSelector{confirmAnswers: []bool{true}, selectAnswers: []string{pullLeaveLabel}}
	cmd := &PullCommand{cmdIO: cmdIO{Out: &strings.Builder{}, UI: stub, Repo: git.Repo{Dir: local}}}
	require.NoError(t, cmd.Execute(nil))

	assert.Equal(t, trackingConfig(t, local, "feat"), "origin refs/heads/feat")
	assert.Equal(t, headIn(t, local), tip)
}

// switch asks about the namesake while planning, before the checkout: the
// answer is in hand with nothing changed yet, and the landing then tracks and
// pulls.
func TestSwitch_NamesakeAskedBeforeCheckout(t *testing.T) {
	t.Parallel()
	local, remote, _ := untrackedPushed(t)
	newTip := advanceRemoteBranch(t, remote, "feat")
	temp_repo.RunGit(t, local, "checkout", "main")

	stub := &stubSelector{confirmAnswers: []bool{true}}
	s := &SwitchCommand{cmdIO: cmdIO{Out: &strings.Builder{}, UI: stub, Repo: git.Repo{Dir: local}}}
	act, err := s.planSelection(localPick("feat"))
	require.NoError(t, err)

	require.Equal(t, len(stub.confirmCalls), 1)
	assert.Equal(t, currentBranchIn(t, local), "main")
	assert.Equal(t, trackingConfig(t, local, "feat"), "")

	require.NoError(t, act())
	assert.Equal(t, currentBranchIn(t, local), "feat")
	assert.Equal(t, trackingConfig(t, local, "feat"), "origin refs/heads/feat")
	assert.Equal(t, headIn(t, local), newTip)
	assert.Equal(t, len(stub.confirmCalls), 1, "the offer is not made twice")
}

// Declined at planning: the switch still lands, untracked, and says so.
func TestSwitch_NamesakeDeclined(t *testing.T) {
	t.Parallel()
	local, _, _ := untrackedPushed(t)
	temp_repo.RunGit(t, local, "checkout", "main")

	var buf strings.Builder
	stub := &stubSelector{confirmAnswers: []bool{false}}
	s := &SwitchCommand{cmdIO: cmdIO{Out: &buf, UI: stub, Repo: git.Repo{Dir: local}}}
	require.NoError(t, s.applySelection(localPick("feat")))

	assert.Equal(t, currentBranchIn(t, local), "feat")
	assert.Equal(t, trackingConfig(t, local, "feat"), "")
	assert.ContainsString(t, buf.String(), "Left 'local/feat' untracked")
	assert.Equal(t, len(stub.confirmCalls), 1)
}

// Esc at the namesake question cancels the switch with nothing done.
func TestSwitch_NamesakeCancelled(t *testing.T) {
	t.Parallel()
	local, _, _ := untrackedPushed(t)
	temp_repo.RunGit(t, local, "checkout", "main")

	stub := &stubSelector{confirmErrs: []error{ui.ErrCancelled}}
	s := &SwitchCommand{cmdIO: cmdIO{Out: &strings.Builder{}, UI: stub, Repo: git.Repo{Dir: local}}}
	_, err := s.planSelection(localPick("feat"))
	assert.ErrorIs(t, err, ui.ErrCancelled)

	assert.Equal(t, currentBranchIn(t, local), "main")
	assert.Equal(t, trackingConfig(t, local, "feat"), "")
}

// Yes, then the pull's fetch fails: the tracking and the checkout are both
// taken back.
func TestSwitch_NamesakeFetchFailRollsBack(t *testing.T) {
	t.Parallel()
	local, _, _ := untrackedPushed(t)
	temp_repo.RunGit(t, local, "checkout", "main")
	temp_repo.RunGit(t, local, "remote", "set-url", "origin", t.TempDir()+"/missing")

	stub := &stubSelector{confirmAnswers: []bool{true}}
	s := &SwitchCommand{cmdIO: cmdIO{Out: &strings.Builder{}, Err: &strings.Builder{}, UI: stub, Repo: git.Repo{Dir: local}}}
	assert.Error(t, s.applySelection(localPick("feat")), assert.AnyError)

	assert.Equal(t, currentBranchIn(t, local), "main")
	assert.Equal(t, trackingConfig(t, local, "feat"), "")
}

// The HEAD row asks while planning too, then tracks and pulls in place.
func TestSwitch_CurrentRowNamesake(t *testing.T) {
	t.Parallel()
	local, remote, _ := untrackedPushed(t)
	newTip := advanceRemoteBranch(t, remote, "feat")

	stub := &stubSelector{confirmAnswers: []bool{true}}
	s := &SwitchCommand{cmdIO: cmdIO{Out: &strings.Builder{}, UI: stub, Repo: git.Repo{Dir: local}}}
	act, err := s.planSelection(branchPick{kind: localBranch, branch: "feat", current: true})
	require.NoError(t, err)
	require.Equal(t, len(stub.confirmCalls), 1)
	assert.Equal(t, trackingConfig(t, local, "feat"), "")

	require.NoError(t, act())
	assert.Equal(t, trackingConfig(t, local, "feat"), "origin refs/heads/feat")
	assert.Equal(t, headIn(t, local), newTip)
}

// The HEAD row, declined: nothing tracked, nothing pulled, said so.
func TestSwitch_CurrentRowNamesakeDeclined(t *testing.T) {
	t.Parallel()
	local, remote, tip := untrackedPushed(t)
	advanceRemoteBranch(t, remote, "feat")

	var buf strings.Builder
	stub := &stubSelector{confirmAnswers: []bool{false}}
	s := &SwitchCommand{cmdIO: cmdIO{Out: &buf, UI: stub, Repo: git.Repo{Dir: local}}}
	require.NoError(t, s.applySelection(branchPick{kind: localBranch, branch: "feat", current: true}))

	assert.ContainsString(t, buf.String(), "Left 'local/feat' untracked")
	assert.Equal(t, trackingConfig(t, local, "feat"), "")
	assert.Equal(t, headIn(t, local), tip)
}

// The tracking undo puts back the raw config pair key by key, so a half-set
// pair (branch.<name>.remote alone) survives a rollback unchanged rather than
// being refused by --unset-upstream or wiped.
func TestRetargetTracking_UndoRestoresHalfSetPair(t *testing.T) {
	t.Parallel()
	local, _, _ := untrackedPushed(t)
	temp_repo.RunGit(t, local, "config", "branch.feat.remote", "origin")

	c := &cmdIO{Out: &strings.Builder{}, Err: &strings.Builder{}, Repo: git.Repo{Dir: local}}
	step := retargetTracking(c, "origin", "feat")
	require.NoError(t, step.do())
	assert.Equal(t, trackingConfig(t, local, "feat"), "origin refs/heads/feat")

	cause := errors.New("boom")
	assert.ErrorIs(t, step.undo(cause), cause)
	assert.Equal(t, trackingConfig(t, local, "feat"), "origin ")
}

// foreignPushed leaves local on a branch "feat" that tracks origin/main -- as
// git sets it when a branch is cut off a remote-tracking ref -- and was pushed
// to origin without -u, so origin/feat exists but is not what feat tracks.
// Returns the local dir, the bare remote and feat's local tip.
func foreignPushed(t *testing.T) (local, remote, tip string) {
	t.Helper()
	local, remote, tip = untrackedPushed(t)
	temp_repo.RunGit(t, local, "branch", "--set-upstream-to=origin/main", "feat")
	return local, remote, tip
}

// foreignUnpushed is foreignPushed without the push: feat tracks origin/main
// and has no namesake anywhere.
func foreignUnpushed(t *testing.T) (local, remote, tip string) {
	t.Helper()
	local, remote = temp_repo.NewRepoWithRemote(t)
	temp_repo.RunGit(t, local, "checkout", "-b", "feat", "--track", "origin/main")
	temp_repo.CreateCommit(t, local, "feat.txt", "x", "feat: local work")
	return local, remote, headIn(t, local)
}

// A foreign upstream with a namesake, yes: the branch is retargeted to the
// namesake and pulls through it, never touching what it tracked before.
func TestPullCommand_ForeignRetargetAndPull(t *testing.T) {
	t.Parallel()
	local, remote, _ := foreignPushed(t)
	advanceRemote(t, remote, "main.txt", "m", "feat: main moves on")
	newTip := advanceRemoteBranch(t, remote, "feat")

	var buf strings.Builder
	stub := &stubSelector{confirmAnswers: []bool{true}}
	cmd := &PullCommand{cmdIO: cmdIO{Out: &buf, UI: stub, Repo: git.Repo{Dir: local}}}
	require.NoError(t, cmd.Execute(nil))

	require.Equal(t, len(stub.confirmCalls), 1)
	assert.Equal(t, stub.confirmCalls[0].Prompt,
		"'local/feat' tracks 'origin/main', but 'origin/feat' exists. Track it instead?")
	assert.That(t, stub.confirmCalls[0].DefaultYes, "retarget to the namesake must default to yes")
	assert.Equal(t, len(stub.selectCalls), 0, "a fast-forward onto the namesake asks nothing more")
	assert.Equal(t, trackingConfig(t, local, "feat"), "origin refs/heads/feat")
	assert.Equal(t, headIn(t, local), newTip)
	assert.ContainsString(t, buf.String(), "Pulled 'origin/feat'")
}

// A foreign upstream with a namesake, no: a decline -- exit 0, tracking kept,
// and the foreign upstream is not pulled either.
func TestPullCommand_ForeignDeclined(t *testing.T) {
	t.Parallel()
	local, remote, tip := foreignPushed(t)
	advanceRemote(t, remote, "main.txt", "m", "feat: main moves on")

	var buf strings.Builder
	stub := &stubSelector{confirmAnswers: []bool{false}}
	cmd := &PullCommand{cmdIO: cmdIO{Out: &buf, UI: stub, Repo: git.Repo{Dir: local}}}
	require.NoError(t, cmd.Execute(nil))

	assert.ContainsString(t, buf.String(), "Left 'local/feat' tracking 'origin/main'; nothing pulled.")
	assert.Equal(t, trackingConfig(t, local, "feat"), "origin refs/heads/main")
	assert.Equal(t, headIn(t, local), tip)
	assert.Equal(t, len(stub.selectCalls), 0)
}

// A foreign upstream with a namesake, Esc: a cancel, nothing changed.
func TestPullCommand_ForeignCancelled(t *testing.T) {
	t.Parallel()
	local, _, tip := foreignPushed(t)

	stub := &stubSelector{confirmErrs: []error{ui.ErrCancelled}}
	cmd := &PullCommand{cmdIO: cmdIO{UI: stub, Repo: git.Repo{Dir: local}}}
	assert.ErrorIs(t, cmd.Execute(nil), ui.ErrCancelled)

	assert.Equal(t, trackingConfig(t, local, "feat"), "origin refs/heads/main")
	assert.Equal(t, headIn(t, local), tip)
}

// A foreign upstream with no namesake anywhere is no upstream to gg: a
// reported failure naming what is tracked, with nothing asked and the foreign
// branch not integrated.
func TestPullCommand_ForeignNoNamesake(t *testing.T) {
	t.Parallel()
	local, remote, tip := foreignUnpushed(t)
	advanceRemote(t, remote, "main.txt", "m", "feat: main moves on")

	stub := &stubSelector{}
	cmd := &PullCommand{cmdIO: cmdIO{Out: &strings.Builder{}, UI: stub, Repo: git.Repo{Dir: local}}}
	err := cmd.Execute(nil)
	assert.Error(t, err, assert.AnyError)
	assert.ContainsString(t, err.Error(), "nothing to pull: 'local/feat' tracks 'origin/main', not a branch of its own name")

	assert.Equal(t, len(stub.confirmCalls)+len(stub.selectCalls), 0)
	assert.Equal(t, trackingConfig(t, local, "feat"), "origin refs/heads/main")
	assert.Equal(t, headIn(t, local), tip)
}

// A branch tracking another local branch has a foreign upstream too.
func TestPullCommand_ForeignLocalUpstream(t *testing.T) {
	t.Parallel()
	local, _ := temp_repo.NewRepoWithRemote(t)
	temp_repo.RunGit(t, local, "checkout", "-b", "feat", "--track", "main")

	cmd := &PullCommand{cmdIO: cmdIO{Out: &strings.Builder{}, UI: &stubSelector{}, Repo: git.Repo{Dir: local}}}
	err := cmd.Execute(nil)
	assert.Error(t, err, assert.AnyError)
	assert.ContainsString(t, err.Error(), "'local/feat' tracks 'local/main', not a branch of its own name")
}

// forkNamesake pushes local's feat to a second remote "fork", so feat has a
// namesake on two remotes.
func forkNamesake(t *testing.T, local string) {
	t.Helper()
	forkBare := t.TempDir()
	temp_repo.RunGit(t, forkBare, "init", "--bare")
	temp_repo.RunGit(t, local, "remote", "add", "fork", forkBare)
	temp_repo.RunGit(t, local, "push", "fork", "feat")
}

// A foreign upstream with namesakes on several remotes: a picker led by the
// namesake on the remote already tracked, with a row that keeps things as they
// are.
func TestPullCommand_ForeignSeveralPicked(t *testing.T) {
	t.Parallel()
	local, _, _ := foreignPushed(t)
	forkNamesake(t, local)

	stub := &stubSelector{selectAnswers: []string{"fork/feat"}}
	cmd := &PullCommand{cmdIO: cmdIO{Out: &strings.Builder{}, UI: stub, Repo: git.Repo{Dir: local}}}
	require.NoError(t, cmd.Execute(nil))

	require.Equal(t, len(stub.selectCalls), 1)
	assert.Equal(t, stub.selectCalls[0].Prompt, "'local/feat' tracks 'origin/main'. Track instead")
	assert.EqualArrays(t, stub.selectCalls[0].Options, []string{"origin/feat", "fork/feat", "keep 'origin/main'"})
	assert.Equal(t, trackingConfig(t, local, "feat"), "fork refs/heads/feat")
}

// Several namesakes, the keep row: a decline.
func TestPullCommand_ForeignSeveralKept(t *testing.T) {
	t.Parallel()
	local, _, tip := foreignPushed(t)
	forkNamesake(t, local)

	var buf strings.Builder
	stub := &stubSelector{selectAnswers: []string{"keep 'origin/main'"}}
	cmd := &PullCommand{cmdIO: cmdIO{Out: &buf, UI: stub, Repo: git.Repo{Dir: local}}}
	require.NoError(t, cmd.Execute(nil))

	assert.ContainsString(t, buf.String(), "Left 'local/feat' tracking 'origin/main'; nothing pulled.")
	assert.Equal(t, trackingConfig(t, local, "feat"), "origin refs/heads/main")
	assert.Equal(t, headIn(t, local), tip)
}

// Yes, then the fetch fails: the retarget is taken back, so the branch ends
// tracking what it started on.
func TestPullCommand_ForeignFetchFailRollsBack(t *testing.T) {
	t.Parallel()
	local, _, tip := foreignPushed(t)
	temp_repo.RunGit(t, local, "remote", "set-url", "origin", t.TempDir()+"/missing")

	var errBuf strings.Builder
	stub := &stubSelector{confirmAnswers: []bool{true}}
	cmd := &PullCommand{cmdIO: cmdIO{Out: &strings.Builder{}, Err: &errBuf, UI: stub, Repo: git.Repo{Dir: local}}}
	assert.Error(t, cmd.Execute(nil), assert.AnyError)

	assert.Equal(t, trackingConfig(t, local, "feat"), "origin refs/heads/main")
	assert.Equal(t, headIn(t, local), tip)
	assert.ContainsString(t, errBuf.String(), "Restored the tracking of 'local/feat' to 'origin/main'")
}

// Yes, then Esc at the diverged-mode picker: a cancel, so the retarget made a
// moment earlier is taken back too.
func TestPullCommand_ForeignModeCancelRollsBack(t *testing.T) {
	t.Parallel()
	local, remote, _ := foreignPushed(t)
	advanceRemoteBranch(t, remote, "feat")
	temp_repo.CreateCommit(t, local, "more.txt", "z", "feat: more local work")
	tip := headIn(t, local)

	stub := &stubSelector{confirmAnswers: []bool{true}, selectErrs: []error{ui.ErrCancelled}}
	cmd := &PullCommand{cmdIO: cmdIO{Out: &strings.Builder{}, Err: &strings.Builder{}, UI: stub, Repo: git.Repo{Dir: local}}}
	assert.ErrorIs(t, cmd.Execute(nil), ui.ErrCancelled)

	require.Equal(t, len(stub.selectCalls), 1)
	assert.ContainsString(t, stub.selectCalls[0].Prompt, "Integrate 'origin/feat' into 'local/feat'")
	assert.Equal(t, trackingConfig(t, local, "feat"), "origin refs/heads/main")
	assert.Equal(t, headIn(t, local), tip)
}

// switch asks about a foreign upstream's namesake while planning, before the
// checkout, and the landing then retargets and pulls through the namesake.
func TestSwitch_ForeignAskedBeforeCheckout(t *testing.T) {
	t.Parallel()
	local, remote, _ := foreignPushed(t)
	advanceRemote(t, remote, "main.txt", "m", "feat: main moves on")
	newTip := advanceRemoteBranch(t, remote, "feat")
	temp_repo.RunGit(t, local, "checkout", "main")

	stub := &stubSelector{confirmAnswers: []bool{true}}
	s := &SwitchCommand{cmdIO: cmdIO{Out: &strings.Builder{}, UI: stub, Repo: git.Repo{Dir: local}}}
	act, err := s.planSelection(trackedPick("origin", "feat"))
	require.NoError(t, err)

	require.Equal(t, len(stub.confirmCalls), 1)
	assert.ContainsString(t, stub.confirmCalls[0].Prompt, "tracks 'origin/main', but 'origin/feat' exists")
	assert.Equal(t, currentBranchIn(t, local), "main")
	assert.Equal(t, trackingConfig(t, local, "feat"), "origin refs/heads/main")

	require.NoError(t, act())
	assert.Equal(t, currentBranchIn(t, local), "feat")
	assert.Equal(t, trackingConfig(t, local, "feat"), "origin refs/heads/feat")
	assert.Equal(t, headIn(t, local), newTip)
	assert.Equal(t, len(stub.confirmCalls)+len(stub.selectCalls), 1, "nothing more is asked")
}

// Declined at planning: the switch still lands, tracking kept, and the foreign
// upstream is not pulled.
func TestSwitch_ForeignDeclined(t *testing.T) {
	t.Parallel()
	local, remote, tip := foreignPushed(t)
	advanceRemote(t, remote, "main.txt", "m", "feat: main moves on")
	temp_repo.RunGit(t, local, "checkout", "main")

	var buf strings.Builder
	stub := &stubSelector{confirmAnswers: []bool{false}}
	s := &SwitchCommand{cmdIO: cmdIO{Out: &buf, UI: stub, Repo: git.Repo{Dir: local}}}
	require.NoError(t, s.applySelection(trackedPick("origin", "feat")))

	assert.Equal(t, currentBranchIn(t, local), "feat")
	assert.Equal(t, trackingConfig(t, local, "feat"), "origin refs/heads/main")
	assert.Equal(t, headIn(t, local), tip)
	assert.ContainsString(t, buf.String(), "Left 'local/feat' tracking 'origin/main'; nothing pulled.")
	assert.Equal(t, len(stub.selectCalls), 0)
}

// Esc at the question cancels the switch with nothing done.
func TestSwitch_ForeignCancelled(t *testing.T) {
	t.Parallel()
	local, _, _ := foreignPushed(t)
	temp_repo.RunGit(t, local, "checkout", "main")

	stub := &stubSelector{confirmErrs: []error{ui.ErrCancelled}}
	s := &SwitchCommand{cmdIO: cmdIO{Out: &strings.Builder{}, UI: stub, Repo: git.Repo{Dir: local}}}
	_, err := s.planSelection(trackedPick("origin", "feat"))
	assert.ErrorIs(t, err, ui.ErrCancelled)

	assert.Equal(t, currentBranchIn(t, local), "main")
	assert.Equal(t, trackingConfig(t, local, "feat"), "origin refs/heads/main")
}

// A foreign upstream with no namesake: the switch lands, asks nothing and
// leaves the foreign branch alone, saying why.
func TestSwitch_ForeignNoNamesakeBenign(t *testing.T) {
	t.Parallel()
	local, remote, tip := foreignUnpushed(t)
	advanceRemote(t, remote, "main.txt", "m", "feat: main moves on")
	temp_repo.RunGit(t, local, "checkout", "main")

	var buf strings.Builder
	stub := &stubSelector{}
	s := &SwitchCommand{cmdIO: cmdIO{Out: &buf, UI: stub, Repo: git.Repo{Dir: local}}}
	require.NoError(t, s.applySelection(trackedPick("origin", "feat")))

	assert.Equal(t, currentBranchIn(t, local), "feat")
	assert.Equal(t, headIn(t, local), tip)
	assert.Equal(t, len(stub.confirmCalls)+len(stub.selectCalls), 0)
	assert.ContainsString(t, buf.String(), "'local/feat' tracks 'origin/main', not a branch of its own name; nothing to pull.")
}

// Yes, then the pull's fetch fails: the retarget and the checkout are both
// taken back.
func TestSwitch_ForeignFetchFailRollsBack(t *testing.T) {
	t.Parallel()
	local, _, _ := foreignPushed(t)
	temp_repo.RunGit(t, local, "checkout", "main")
	temp_repo.RunGit(t, local, "remote", "set-url", "origin", t.TempDir()+"/missing")

	stub := &stubSelector{confirmAnswers: []bool{true}}
	s := &SwitchCommand{cmdIO: cmdIO{Out: &strings.Builder{}, Err: &strings.Builder{}, UI: stub, Repo: git.Repo{Dir: local}}}
	assert.Error(t, s.applySelection(trackedPick("origin", "feat")), assert.AnyError)

	assert.Equal(t, currentBranchIn(t, local), "main")
	assert.Equal(t, trackingConfig(t, local, "feat"), "origin refs/heads/main")
}

// The HEAD row asks about a foreign upstream while planning too, then
// retargets and pulls in place.
func TestSwitch_CurrentRowForeign(t *testing.T) {
	t.Parallel()
	local, remote, _ := foreignPushed(t)
	newTip := advanceRemoteBranch(t, remote, "feat")

	stub := &stubSelector{confirmAnswers: []bool{true}}
	s := &SwitchCommand{cmdIO: cmdIO{Out: &strings.Builder{}, UI: stub, Repo: git.Repo{Dir: local}}}
	act, err := s.planSelection(branchPick{kind: trackedBranch, remote: "origin", branch: "feat", current: true})
	require.NoError(t, err)
	require.Equal(t, len(stub.confirmCalls), 1)
	assert.Equal(t, trackingConfig(t, local, "feat"), "origin refs/heads/main")

	require.NoError(t, act())
	assert.Equal(t, trackingConfig(t, local, "feat"), "origin refs/heads/feat")
	assert.Equal(t, headIn(t, local), newTip)
}

// Picking the remote namesake's own row names the upstream outright: a branch
// tracking something else on that same remote is retargeted, not left to pull
// nothing.
func TestSwitch_RemoteRowRetargetsForeign(t *testing.T) {
	t.Parallel()
	local, remote, _ := foreignPushed(t)
	newTip := advanceRemoteBranch(t, remote, "feat")
	temp_repo.RunGit(t, local, "checkout", "main")

	stub := &stubSelector{}
	s, out, _ := newSwitch(local, stub)
	require.NoError(t, s.applySelection(remotePick("origin", "feat")))

	assert.Equal(t, len(stub.confirmCalls)+len(stub.selectCalls), 0)
	assert.Equal(t, trackingConfig(t, local, "feat"), "origin refs/heads/feat")
	assert.Equal(t, headIn(t, local), newTip)
	assert.ContainsString(t, out.String(), "Set tracking of 'local/feat' to 'origin/feat'.")
}
