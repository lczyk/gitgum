package graph

import (
	"testing"

	"github.com/lczyk/assert"
)

// graph_internal_test.go holds white-box tests with access to the package's
// internal symbols. Black-box behavior tests live in graph_test.go.

func TestRender_Empty(t *testing.T) {
	t.Parallel()
	lr := Layout(nil, Opt{})
	assert.Equal(t, len(lr.Rows), 0)
	assert.Equal(t, lr.Columns, 0)
	lines := Render(lr, Style{})
	assert.Equal(t, len(lines), 0)
}

func TestRender_TopologicalCorrection(t *testing.T) {
	t.Parallel()
	// Child dated before its parent (clock skew). Topology wins over dates:
	// the parent still comes first.
	nodes := []Node{
		{ID: "parent", Label: "p parent", Parents: nil, Epoch: 100},
		{ID: "child", Label: "c child", Parents: []string{"parent"}, Epoch: 0},
	}
	lines := Render(Layout(nodes, Opt{}), Style{})
	assert.EqualArrays(t, lines, []string{"* p parent", "* c child"})
}

func TestRender_GapDiagonalPastLastPipe(t *testing.T) {
	t.Parallel()
	// A crossing diagonal can land in a trailing gap slot (right of column c)
	// with no pipe at column c and nothing active further right -- an edge
	// routed across an empty column, or a birth diagonal over a not-yet-settled
	// lane. The right edge must extend to cover that gap glyph; counting only
	// primary column glyphs truncates it, dropping the diagonal and leaving a
	// bare pipe row.
	lr := LayoutResult{
		Columns: 3,
		Rows: []Row{{
			Glyphs: []Glyph{GlyphPipe, GlyphSpace, GlyphSpace},
			Gap:    []Glyph{GlyphSpace, GlyphBackslash, GlyphSpace},
		}},
	}
	lines := Render(lr, Style{})
	assert.Equal(t, len(lines), 1)
	assert.Equal(t, lines[0], "|  \\")
}
