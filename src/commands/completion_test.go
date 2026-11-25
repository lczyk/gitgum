package commands

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/lczyk/assert"
	"github.com/lczyk/assert/require"
	"github.com/lczyk/gitgum/src/completions"
)

func TestCompletionCommand_Execute(t *testing.T) {
	cases := map[string]struct {
		cmdName string
		shell   string
		wantErr string // non-empty: expected error pattern; empty: expect success
	}{
		"bash with gitgum":      {cmdName: "gitgum", shell: "bash"},
		"fish with custom-name": {cmdName: "custom-name", shell: "fish"},
		"zsh with gg":           {cmdName: "gg", shell: "zsh"},
		"invalid shell":         {shell: "invalid", wantErr: "invalid shell type 'invalid'"},
		"default cmd name":      {shell: "bash"},
	}

	for name, tt := range cases {
		t.Run(name, func(t *testing.T) {
			var buf strings.Builder
			cmd := &CompletionCommand{cmdIO: cmdIO{Out: &buf}, cmdName: tt.cmdName, spec: CompletionSpec()}
			cmd.Args.Shell = tt.shell

			err := cmd.Execute(nil)
			output := buf.String()

			if tt.wantErr != "" {
				assert.Error(t, err, tt.wantErr)
			} else {
				require.NoError(t, err)
				assert.That(t, !strings.Contains(output, completions.Placeholder), "placeholder should be replaced")
				if tt.cmdName != "" {
					assert.ContainsString(t, output, tt.cmdName)
				} else {
					assert.ContainsString(t, output, filepath.Base(os.Args[0]))
				}
				// The script is for the real command line, not an empty one.
				assert.ContainsString(t, output, "max-count")
			}
		})
	}
}
