package graph

import "sort"

// newLayoutState builds the shared graph state from nodes, with each node's
// parents resolved to their states. It does not assign rows -- layoutWalker
// runs the row-walker on top.
func newLayoutState(nodes []Node) *layoutState {
	st := &layoutState{nodes: make([]*nodeState, len(nodes))}

	// Slab-allocate nodeState in one shot, then hand out pointers into it.
	// Replaces N small heap allocs with one. Same trick for the parent
	// slices below: one shared backing array, each node a capped window of it.
	idx := make(map[string]*nodeState, len(nodes))
	slab := make([]nodeState, len(nodes))
	edges := 0
	for i := range nodes {
		n := &nodes[i]
		ns := &slab[i]
		ns.Node = n
		ns.ord = i
		ns.row = -1
		if _, dup := idx[n.ID]; dup {
			panic("graph: duplicate Node.ID " + n.ID)
		}
		idx[n.ID] = ns
		st.nodes[i] = ns
		edges += len(n.Parents)
	}

	// Resolve every parent id once, here, so the sort below follows pointers
	// instead of hashing ids on each visit.
	parentSlab := make([]*nodeState, edges)
	for _, ns := range st.nodes {
		k := len(ns.Parents)
		ns.parents, parentSlab = parentSlab[:k:k], parentSlab[k:]
		for i, pid := range ns.Parents {
			if p := idx[pid]; p != nil {
				ns.parents[i] = p
				p.pending++
			}
		}
	}
	return st
}

// Layout takes a slice of Nodes and returns a layout result describing how
// each node maps to a (row, col) pair in the rendered output, plus any
// stagger rows for fork / merge / catch-up edges. It runs the active-lanes
// row-walker (walker.go): a single newest-first sweep that keeps one column
// per live edge, so lanes never disconnect.
//
// Pass the zero Opt for the defaults.
func Layout(nodes []Node, opt Opt) LayoutResult {
	if len(nodes) == 0 {
		return LayoutResult{}
	}
	return layoutWalker(nodes, opt)
}

// ------ internal state ------------------------------------------------------------------------------------------------

type nodeState struct {
	*Node
	ord int // index in layoutState.nodes
	row int
	// parents mirrors Parents, entry for entry, with nil where the id names
	// no node of the input.
	parents []*nodeState
	// pending counts the children not yet placed. Before the sort starts that
	// is all of them, which makes a node with none a tip.
	pending int
	placed  bool
	// float is set on the Float-flagged nodes and all their descendants.
	float bool
}

type layoutState struct {
	nodes []*nodeState
}

// ------ topological sort --------------------------------------------------------------------------

// markFloat sets float on every Float-flagged node and all its descendants
// (the nodes that must render below it). A no-op when no node sets Float.
func (st *layoutState) markFloat() {
	var stack []*nodeState
	for _, ns := range st.nodes {
		if ns.Float {
			stack = append(stack, ns)
		}
	}
	if len(stack) == 0 {
		return
	}

	// Child lists exist only for this walk -- nothing else goes downward --
	// so they are built here, and only when something floats. pending is
	// still the child count at this point: node i's children fill
	// children[start[i]:start[i+1]].
	start := make([]int, len(st.nodes)+1)
	for i, ns := range st.nodes {
		start[i+1] = start[i] + ns.pending
	}
	children := make([]*nodeState, start[len(st.nodes)])
	filled := make([]int, len(st.nodes))
	for _, ns := range st.nodes {
		for _, p := range ns.parents {
			if p != nil {
				children[start[p.ord]+filled[p.ord]] = ns
				filled[p.ord]++
			}
		}
	}

	for len(stack) > 0 {
		ns := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if ns.float {
			continue
		}
		ns.float = true
		stack = append(stack, children[start[ns.ord]:start[ns.ord+1]]...)
	}
}

func (st *layoutState) sort() {
	n := len(st.nodes)
	if n == 0 {
		return
	}

	// Draining the float set ahead of everything else in the ready queue
	// sinks each flagged node to the lowest row the DAG allows -- the bottom
	// row when it's a tip. With no Float nodes the ordering is untouched.
	st.markFloat()

	// Ready set: nodes whose children are all placed (tips first).
	ready := make([]*nodeState, 0)
	for _, ns := range st.nodes {
		if ns.pending == 0 {
			ready = append(ready, ns)
		}
	}

	// Sorted once, not once per pop: walk never adds to ready and every key
	// below is fixed for the duration, so re-sorting each iteration only
	// reproduced this order. ID is unique and last, so the order is total.
	sort.Slice(ready, func(i, j int) bool {
		a, b := ready[i], ready[j]
		if a.float != b.float {
			return a.float // float-side tips drain first -> sink to the bottom
		}
		if a.Epoch != b.Epoch {
			return a.Epoch > b.Epoch
		}
		if a.Label != b.Label {
			return a.Label < b.Label
		}
		return a.ID < b.ID
	})

	row := n - 1 // assign rows newest-first

	// walk places ns and recurses into non-primary ancestors immediately, so
	// secondary-parent chains appear right after the merge node. primary-edge
	// continuations go through the ready queue keyed by date.
	var walk func(ns *nodeState)
	walk = func(ns *nodeState) {
		if ns.placed {
			return
		}
		ns.placed = true
		ns.row = row
		row--

		// Pre-decrement the primary parent's count before descending into
		// non-primary parents. When a non-primary parent chain reaches a node
		// that's also shared with our primary parent (e.g. m7 = outer's primary
		// AND inner's secondary parent), the descendant's decrement will see the
		// already-reduced count and hit 0, walking the shared chain depth-first
		// from the descendant. Without this pre-decrement, the shared chain
		// gets stranded until our trailing primary-parent block runs, by which
		// time the descendant has already walked its own primary chain --
		// flipping their relative ordering.
		var fp *nodeState
		if len(ns.parents) > 0 {
			if fp = ns.parents[0]; fp != nil {
				fp.pending--
			}
		}

		// Non-primary parents: process depth-first, immediately. This places
		// side-chain nodes in rows above the merge node in newest-first
		// order (= just below the merge in oldest-first output).
		for i := 1; i < len(ns.parents); i++ {
			p := ns.parents[i]
			if p == nil {
				continue
			}
			p.pending--
			if p.pending == 0 {
				walk(p)
			}
		}

		// Primary parent: walk if ready. A shared-chain descent above may have
		// placed it already, which walk shrugs off. Falls through to the ready
		// queue when other children are still pending.
		if fp != nil && fp.pending == 0 {
			walk(fp)
		}
	}

	for _, ns := range ready {
		// Newest first; walk no-ops on any node a prior walk reached.
		walk(ns)
	}

	// Assign rows to any remaining unplaced nodes (valid DAG should never hit this).
	for _, ns := range st.nodes {
		if !ns.placed {
			ns.row = row
			row--
		}
	}
}
