package graph_test

import (
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/lczyk/assert"
	"github.com/lczyk/assert/require"
	"github.com/lczyk/gitgum/src/graph"
)

// graph_edge_test.go pins behavior on pathological inputs (cycles,
// self-parents, missing parents, duplicate IDs) and on contract
// properties (determinism, concurrency).

// TestEdge_CyclicGraph: A->B->A cycle. No node is a tip, so the topo walk
// never starts; Layout must still terminate and give each node its one row.
// The order between them is arbitrary but fixed.
func TestEdge_CyclicGraph(t *testing.T) {
	t.Parallel()
	nodes := []graph.Node{
		{ID: "a", Label: "a", Parents: []string{"b"}, Epoch: 1},
		{ID: "b", Label: "b", Parents: []string{"a"}, Epoch: 2},
	}
	assertGraph(t, nodes, `* b
* a`)
}

// TestEdge_CyclicGraphWithFloat: the float closure walks children, and in a
// cycle every node is its own descendant. It still has to terminate.
func TestEdge_CyclicGraphWithFloat(t *testing.T) {
	t.Parallel()
	nodes := []graph.Node{
		{ID: "a", Label: "a", Parents: []string{"b"}, Epoch: 1, Float: true},
		{ID: "b", Label: "b", Parents: []string{"a"}, Epoch: 2},
		{ID: "tip", Label: "tip", Parents: []string{"a"}, Epoch: 3},
	}
	assertGraph(t, nodes, `* b
* a
* tip`)
}

// TestEdge_EmptyID: "" is an id like any other. Once y's lane ends, its
// column is free, and a free column must not pass for a lane heading to "".
func TestEdge_EmptyID(t *testing.T) {
	t.Parallel()
	nodes := []graph.Node{
		{ID: "", Label: "unnamed root", Epoch: 1},
		{ID: "y", Label: "y", Epoch: 2},
		{ID: "m", Label: "m", Parents: []string{"", "y"}, Epoch: 3},
	}
	assertGraph(t, nodes, `* unnamed root
| * y
v/
* m`)
}

// TestEdge_SelfParent: a node listing itself as parent must not loop, and
// must not grow a second row or a column beside itself.
func TestEdge_SelfParent(t *testing.T) {
	t.Parallel()
	nodes := []graph.Node{
		{ID: "a", Label: "a", Parents: []string{"a"}, Epoch: 1},
	}
	assertGraph(t, nodes, `* a`)
	assert.Equal(t, graph.Layout(nodes, graph.Opt{}).Columns, 1)
}

// TestEdge_DuplicateParent: the same parent listed twice is one edge, not an
// edge plus a merge diagonal from the node back into its own lane.
func TestEdge_DuplicateParent(t *testing.T) {
	t.Parallel()
	nodes := []graph.Node{
		{ID: "p", Label: "p", Epoch: 1},
		{ID: "m", Label: "m", Parents: []string{"p", "p"}, Epoch: 2},
	}
	assertGraph(t, nodes, `* p
* m`)
}

// TestEdge_MissingParent: a parent id absent from the input -- history cut
// off by a window -- is not dropped. Its lane stays open to the end of the
// output, as an edge running on out of view, and holds its column: an older,
// unrelated node has to sit beside it rather than under the cut node, where
// it would read as that node's parent.
func TestEdge_MissingParent(t *testing.T) {
	t.Parallel()
	nodes := []graph.Node{
		{ID: "tip", Label: "tip", Parents: []string{"cut"}, Epoch: 3},
		{ID: "cut", Label: "cut", Parents: []string{"phantom"}, Epoch: 2},
		{ID: "old", Label: "old", Epoch: 1},
	}
	assertGraph(t, nodes, `| * old
* cut
* tip`)
}

// TestEdge_DuplicateID: two nodes share an ID. Engine panics with a
// clear message rather than silently producing garbage.
func TestEdge_DuplicateID(t *testing.T) {
	t.Parallel()
	nodes := []graph.Node{
		{ID: "a", Label: "a-first", Epoch: 1},
		{ID: "a", Label: "a-second", Epoch: 2},
	}
	assert.Panic(t, func() { graph.Layout(nodes, graph.Opt{}) }, func(t testing.TB, rec any) {
		assert.ContainsString(t, rec.(string), "duplicate", "panic should mention duplicate, got %q", rec)
	})
}

// TestEdge_InputOrderIrrelevant: the layout is a function of the graph, not of
// the order the caller lists it in. The three tips tie on Epoch and on Label,
// so only the last tiebreak, ID, separates them -- and it has to come out the
// same for every permutation of the input.
func TestEdge_InputOrderIrrelevant(t *testing.T) {
	t.Parallel()
	nodes := []graph.Node{
		{ID: "r", Label: "root"},
		{ID: "a", Label: "tip", Parents: []string{"r"}},
		{ID: "b", Label: "tip", Parents: []string{"r"}},
		{ID: "c", Label: "tip", Parents: []string{"r"}},
	}
	const wantOrder = "r c b a"
	const wantRender = `* root
v\
| \
| v\
| | * tip
| * tip
* tip`

	perms := 0
	var permute func(k int)
	permute = func(k int) {
		if k == len(nodes) {
			perms++
			in := slices.Clone(nodes)
			lr := graph.Layout(in, graph.Opt{})
			var order []string
			for _, row := range lr.Rows {
				if row.Node != nil {
					order = append(order, row.Node.ID)
				}
			}
			require.Equal(t, strings.Join(order, " "), wantOrder, "input order", in)
			require.EqualLineByLine(t, strings.Join(graph.Render(lr, graph.Style{}), "\n"), wantRender)
			return
		}
		for i := k; i < len(nodes); i++ {
			nodes[k], nodes[i] = nodes[i], nodes[k]
			permute(k + 1)
			nodes[k], nodes[i] = nodes[i], nodes[k]
		}
	}
	permute(0)
	assert.Equal(t, perms, 24)
}

// TestEdge_NoEpoch: Layout works without per-node sort keys. With every
// Epoch at zero the order falls to the Label tiebreak.
func TestEdge_NoEpoch(t *testing.T) {
	t.Parallel()
	nodes := []graph.Node{
		{ID: "base", Label: "base"},
		{ID: "a", Label: "a", Parents: []string{"base"}},
		{ID: "b", Label: "b", Parents: []string{"base"}},
		{ID: "merge", Label: "merge", Parents: []string{"a", "b"}},
	}
	assertGraph(t, nodes, `* base
v\
* | a
| * b
v/
* merge`)
}

// TestEdge_ConcurrentLayout: Layout has no shared state across calls and
// must be safe to run from many goroutines on the same input.
func TestEdge_ConcurrentLayout(t *testing.T) {
	t.Parallel()
	nodes := []graph.Node{
		{ID: "base", Label: "base", Epoch: 1},
		{ID: "main1", Label: "main1", Epoch: 2, Parents: []string{"base"}},
		{ID: "side1", Label: "side1", Epoch: 3, Parents: []string{"base"}},
		{ID: "merge", Label: "merge", Epoch: 4, Parents: []string{"main1", "side1"}},
	}
	want := strings.Join(graph.Render(graph.Layout(nodes, graph.Opt{}), graph.Style{}), "\n")
	var wg sync.WaitGroup
	for range 64 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			got := strings.Join(graph.Render(graph.Layout(nodes, graph.Opt{}), graph.Style{}), "\n")
			// assert, not require: require's Fatalf calls runtime.Goexit, which
			// only unwinds this goroutine -- the failure would go unreported and
			// the test would pass. assert reports via Errorf, which is safe here.
			assert.EqualLineByLine(t, got, want, "concurrent layout produced different output")
		}()
	}
	wg.Wait()
}
