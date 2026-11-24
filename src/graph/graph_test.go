package graph_test

import (
	"strings"
	"testing"

	"github.com/lczyk/assert"
	"github.com/lczyk/assert/require"
	"github.com/lczyk/gitgum/src/graph"
)

// graph_test.go pins the public contract of Layout and Render that the
// goldens in scenarios_test.go and example_test.go don't reach: the shape of
// a LayoutResult, and Render on rows no Layout call produced.

// TestLayout_RowContract: every row is Columns wide, a Gap is absent or just
// as wide, each input node gets exactly one row, and that row points back at
// the caller's Node rather than a copy.
func TestLayout_RowContract(t *testing.T) {
	t.Parallel()
	nodes := []graph.Node{
		{ID: "base", Label: "base", Epoch: 1},
		{ID: "side", Label: "side", Parents: []string{"base"}, Epoch: 2},
		{ID: "main", Label: "main", Parents: []string{"base"}, Epoch: 3},
		{ID: "merge", Label: "merge", Parents: []string{"main", "side"}, Epoch: 4},
	}
	for name, opt := range map[string]graph.Opt{"default": {}, "reverse": {Reverse: true}} {
		t.Run(name, func(t *testing.T) {
			lr := graph.Layout(nodes, opt)
			assert.Equal(t, lr.Columns, 2)

			seen := map[*graph.Node]int{}
			connectors := 0
			for i, row := range lr.Rows {
				assert.Equal(t, len(row.Glyphs), lr.Columns, "row %d glyphs", i)
				if row.Gap != nil {
					assert.Equal(t, len(row.Gap), lr.Columns, "row %d gap", i)
				}
				if row.Node != nil {
					seen[row.Node]++
				} else {
					connectors++
					assert.That(t, row.Gap != nil, "connector row %d carries its diagonal in Gap", i)
				}
			}
			assert.Equal(t, connectors, 2, "the fork and the merge each take one connector row")
			for i := range nodes {
				assert.Equal(t, seen[&nodes[i]], 1, "rows pointing at input node %s", nodes[i].ID)
			}
		})
	}
}

// star, pipe and friends keep the hand-built rows below readable.
const (
	sp = graph.GlyphSpace
	pp = graph.GlyphPipe
	st = graph.GlyphStar
	sl = graph.GlyphSlash
	bs = graph.GlyphBackslash
	gv = graph.GlyphV
	gc = graph.GlyphCaret
)

func TestRender_HandBuiltRows(t *testing.T) {
	t.Parallel()
	node := &graph.Node{Label: "x"}
	style := graph.Style{LinePrefix: "<", LineSuffix: ">", StarPrefix: "[", StarSuffix: "]"}
	cases := map[string]struct {
		row   graph.Row
		style graph.Style
		want  string
	}{
		"a row with nothing drawn is an empty line": {
			row:  graph.Row{Glyphs: []graph.Glyph{sp, sp}},
			want: "",
		},
		"padding right of the last glyph is not drawn": {
			row:  graph.Row{Glyphs: []graph.Glyph{pp, sp}, Gap: []graph.Glyph{sp, sp}},
			want: "|",
		},
		"the label follows the last glyph after one space": {
			row:  graph.Row{Node: node, Glyphs: []graph.Glyph{st, pp}},
			want: "* | x",
		},
		"an empty label leaves no trailing space": {
			row:  graph.Row{Node: &graph.Node{}, Glyphs: []graph.Glyph{st, sp}},
			want: "*",
		},
		"a run of one glyph is wrapped once, through to the last slot": {
			row:   graph.Row{Glyphs: []graph.Glyph{pp, pp}, Gap: []graph.Glyph{pp, pp}},
			style: style,
			want:  "<||||>",
		},
		"a run ends where the glyph changes": {
			row:   graph.Row{Glyphs: []graph.Glyph{pp, pp}, Gap: []graph.Glyph{sl, sp}},
			style: style,
			want:  "<|></><|>",
		},
		"spaces are never wrapped": {
			row:   graph.Row{Glyphs: []graph.Glyph{pp, pp}},
			style: style,
			want:  "<|> <|>",
		},
		"both split markers take the star style": {
			row:   graph.Row{Node: node, Glyphs: []graph.Glyph{gv, gc, st}, Gap: []graph.Glyph{bs, sp, sp}},
			style: style,
			want:  `[v]<\>[^] [*] x`,
		},
		"a style with only a suffix still applies": {
			row:   graph.Row{Node: node, Glyphs: []graph.Glyph{st, pp}},
			style: graph.Style{StarSuffix: "]", LineSuffix: ">"},
			want:  "*] |> x",
		},
		"a style with only a prefix still applies": {
			row:   graph.Row{Node: node, Glyphs: []graph.Glyph{st, pp}},
			style: graph.Style{StarPrefix: "[", LinePrefix: "<"},
			want:  "[* <| x",
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			lr := graph.LayoutResult{Columns: len(tc.row.Glyphs), Rows: []graph.Row{tc.row}}
			lines := graph.Render(lr, tc.style)
			require.Equal(t, len(lines), 1)
			assert.Equal(t, lines[0], tc.want)
		})
	}
}

// TestRender_LinesAreIndependent: the lines share one backing buffer, so a
// blank row in the middle or at the very end must not shift or clip its
// neighbours.
func TestRender_LinesAreIndependent(t *testing.T) {
	t.Parallel()
	blank := graph.Row{Glyphs: []graph.Glyph{sp}}
	lr := graph.LayoutResult{Columns: 1, Rows: []graph.Row{
		{Node: &graph.Node{Label: "first"}, Glyphs: []graph.Glyph{st}},
		blank,
		{Node: &graph.Node{Label: "second"}, Glyphs: []graph.Glyph{st}},
		blank,
	}}
	assert.Equal(t, strings.Join(graph.Render(lr, graph.Style{}), "\n"), "* first\n\n* second\n")
}

// ------ helpers ----------------------------------------------------------

func indexOf(lines []string, substr string) int {
	for i, line := range lines {
		if strings.Contains(line, substr) {
			return i
		}
	}
	return -1
}
