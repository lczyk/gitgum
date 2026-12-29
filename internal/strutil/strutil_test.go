package strutil_test

import (
	"testing"

	"github.com/lczyk/assert"
	"github.com/lczyk/gitgum/internal/strutil"
)

func TestSplitTrimmedLines(t *testing.T) {
	tests := []struct {
		name  string
		input string
		want  []string
	}{
		{"empty", "", nil},
		{"whitespace only", "   \n\n   ", nil},
		{"single line", "hello", []string{"hello"}},
		{"multi-line with blanks", "a\n\n b \n c  ", []string{"a", "b", "c"}},
		{"tab padding", " \t padded \t ", []string{"padded"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := strutil.SplitTrimmedLines(tc.input)
			assert.EqualArrays(t, got, tc.want)
		})
	}
}

func TestPrintable(t *testing.T) {
	for in, want := range map[string]string{
		"feat: plain":                      "feat: plain",
		"\u65e5\u672c \u00e9":              "\u65e5\u672c \u00e9",
		"a\tb":                             "a b",
		"\x1b]52;c;ZXZpbA==\a and \x1b[2J": `\x1b]52;c;ZXZpbA==\x07 and \x1b[2J`,
		"over\rwritten\x7f":                `over\x0dwritten\x7f`,
		"c1 \u009b2J":                      `c1 \x9b2J`,
		"not utf-8 \x9b2J":                 `not utf-8 \x9b2J`,
	} {
		assert.Equal(t, strutil.Printable(in), want)
	}
	assert.Equal(t, strutil.Printable("\ufffd \xef\xbf"), "\ufffd "+`\xef\xbf`)
}
