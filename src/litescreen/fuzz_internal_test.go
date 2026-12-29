package litescreen

import (
	"bytes"
	"runtime/debug"
	"slices"
	"testing"

	"github.com/gdamore/tcell/v2"
	"github.com/lczyk/assert"
)

// isSubsequence reports whether sub can be formed from in by deleting bytes.
func isSubsequence(sub, in []byte) bool {
	j := 0
	for i := 0; i < len(in) && j < len(sub); i++ {
		if in[i] == sub[j] {
			j++
		}
	}
	return j == len(sub)
}

// FuzzSplitCPR pins the shape of the type-ahead split: what comes back is the
// input minus whole cursor-position reports, and nothing is invented. It does
// not ask for idempotence: cutting a report out of "\x1b[5;1\x1b[5;1RR" leaves
// a fresh one spliced from the fragments, which no terminal produces and which
// the key parser drops as an unknown CSI anyway.
func FuzzSplitCPR(f *testing.F) {
	for _, seed := range []string{
		"", "R", "\x1b", "\x1b[", "\x1b[12;", "\x1b[12;1R", "ab\x1b[24;1Rcd",
		"\x1b[A\x1b[3;4R", "\x1b[3;1R\x1b[9;1R", "\x1b[;1R", "\x1b[1;R", "\x1b[0;0R",
	} {
		f.Add([]byte(seed))
	}
	f.Fuzz(func(t *testing.T, in []byte) {
		row, _, rest := splitCPR(in)
		if row < 0 {
			t.Fatalf("negative row %d from %q", row, in)
		}
		if len(rest) > len(in) || !isSubsequence(rest, in) {
			t.Fatalf("rest %q is not a subsequence of %q", rest, in)
		}
		if row > 0 && len(rest) == len(in) {
			t.Fatalf("row %d reported but nothing removed from %q", row, in)
		}
		if row == 0 && !bytes.Equal(rest, in) && !bytes.Contains(in, []byte("R")) {
			t.Fatalf("bytes removed from %q without a report in it: %q", in, rest)
		}
	})
}

// parseAll returns the events for all of in. The channel is closed after it, so an
// unfinished sequence at the end doesn't wait for more.
func parseAll(in []byte) []tcell.Event {
	ch := preloaded(in...)
	close(ch)
	var evs []tcell.Event
	for b := range ch {
		if ev := parseEvent(b, ch); ev != nil {
			evs = append(evs, ev)
		}
	}
	return evs
}

// FuzzParseEvent sends an arrow key after anything at all. If the bytes before
// it swallowed its ESC, "[A" would come out as typed text.
func FuzzParseEvent(f *testing.F) {
	for _, s := range []string{"", "a\u00e9\u65e5", "\x1b", "\x1b[", "\x1b[1;", "\x1bO", "\xc3", "\xf0\x9f", "\x1b[<0;1;1M", "\x1b\xc3", "\x1b\x1b[1;", "\x1b\x1b", "\x1b[200~x\x1b[201~", "\ufffd"} {
		f.Add([]byte(s))
	}
	f.Fuzz(func(t *testing.T, in []byte) {
		evs := parseAll(append(slices.Clone(in), "\x1b[A"...))
		if len(evs) > len(in)+1 {
			t.Fatalf("%d events for %q", len(evs), in)
		}
		if len(evs) == 0 {
			t.Fatalf("nothing for up after %q", in)
		}
		mod := tcell.ModNone
		if bytes.HasSuffix(in, []byte("\x1b")) {
			mod = tcell.ModAlt
		}
		if k, ok := evs[len(evs)-1].(*tcell.EventKey); !ok || k.Key() != tcell.KeyUp || k.Modifiers() != mod {
			t.Fatalf("up after %q came out as %v", in, evs[len(evs)-1])
		}
	})
}

// A long run of broken sequences must not recurse until the stack overflows.
func TestParseEvent_BrokenRunsDontNest(t *testing.T) {
	defer debug.SetMaxStack(debug.SetMaxStack(1 << 20))
	for _, s := range []string{"\xc3", "\x1b", "\x1b[", "\x1bO"} {
		parseAll(bytes.Repeat([]byte(s), 50000))
	}
}

func TestParseEvent_TextComesOutAsTyped(t *testing.T) {
	const text = "a ~\u00e9\u0301\u65e5\U0001F469\u200d\U0001F680\ufffd"
	var got []rune
	for _, ev := range parseAll([]byte(text)) {
		got = append(got, ev.(*tcell.EventKey).Rune())
	}
	assert.Equal(t, string(got), text)
}
