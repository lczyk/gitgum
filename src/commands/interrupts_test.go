package commands

import (
	"strings"
	"testing"

	"github.com/lczyk/assert"
	"github.com/lczyk/assert/require"
	"github.com/lczyk/gitgum/internal/git"
	"github.com/lczyk/gitgum/internal/testutil/temp_repo"
)

// REGRESSION: a commit subject could send escape sequences to the terminal.
func TestSubjectsReachTheTerminalAsText(t *testing.T) {
	t.Parallel()
	dir := temp_repo.NewRepo(t)
	temp_repo.CreateCommit(t, dir, "f", "f\n", "feat: \x1b]52;c;ZXZpbA==\a \x1b[2J")
	var out strings.Builder
	io := cmdIO{Out: &out, Err: &out, UI: &stubSelector{}, Repo: git.Repo{Dir: dir}}
	require.NoError(t, (&StatusCommand{cmdIO: io}).Execute([]string{"branch"}))
	require.NoError(t, (&TreeCommand{cmdIO: io}).Execute(nil))
	assert.Equal(t, strings.Count(out.String(), `\x1b]52;c;`), 2, "%q", out.String())
	assert.That(t, !strings.Contains(out.String(), "\x1b]") && !strings.Contains(out.String(), "\x1b[2J"), "%q", out.String())
}
