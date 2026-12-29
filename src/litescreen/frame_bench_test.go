package litescreen_test

import (
	"bytes"
	"fmt"
	"io"
	"strings"
	"testing"

	"github.com/gdamore/tcell/v2"
	"github.com/lczyk/gitgum/src/litescreen"
	"github.com/lczyk/gitgum/src/litescreen/grapheme"
)

type counter struct{ n int }

func (c *counter) Write(p []byte) (int, error) {
	c.n += len(p)
	return len(p), nil
}

// page is text a consumer draws, split into what SetContent takes.
type page [][]pageCell

type pageCell struct {
	x     int
	mainc rune
	combc []rune
	style tcell.Style
}

// newPage lays out lines the way an editor or a pager shows them: words in a
// few styles, wide characters and clusters when rich is set.
func newPage(lines, width int, rich bool) page {
	styles := []tcell.Style{
		tcell.StyleDefault,
		tcell.StyleDefault.Foreground(tcell.ColorPurple).Bold(true),
		tcell.StyleDefault,
		tcell.StyleDefault.Foreground(tcell.NewRGBColor(120, 200, 80)),
	}
	words := strings.Fields("func (s *Screen) Show() { return s.fb == nil || s.done } // the usual text of a line")
	if rich {
		words = append(words, "\u4e16\u754c", "\U0001F469\u200d\U0001F680", "caf\u0065\u0301", "\u2500\u2500")
	}
	p := make(page, lines)
	for y := range p {
		x := 0
		for i := y; x < width; i++ {
			for cluster, w := range grapheme.All(words[i%len(words)] + " ") {
				if x+w > width-y%30 {
					x = width
					break
				}
				mainc, combc := grapheme.Split(cluster)
				p[y] = append(p[y], pageCell{x, mainc, combc, styles[i%len(styles)]})
				x += w
			}
		}
	}
	return p
}

func (p page) draw(s *litescreen.Screen, top, h int) {
	s.Clear()
	for y := range h {
		for _, c := range p[(top+y)%len(p)] {
			s.SetContent(c.x, y, c.mainc, c.combc, c.style)
		}
	}
}

// BenchmarkFrame measures what a consumer that redraws everything pays for a
// frame, and how much the terminal is sent for it.
func BenchmarkFrame(b *testing.B) {
	for _, sz := range benchSizes {
		for _, rich := range []bool{false, true} {
			p := newPage(997, sz.w, rich)
			kind := map[bool]string{false: "code", true: "emoji"}[rich]
			for name, frame := range map[string]func(s *litescreen.Screen, i int){
				"same": func(s *litescreen.Screen, _ int) { p.draw(s, 0, sz.h) },
				"typing": func(s *litescreen.Screen, i int) {
					p.draw(s, 0, sz.h)
					s.SetContent(i%sz.w, 3, 'x', nil, tcell.StyleDefault)
				},
				"scroll": func(s *litescreen.Screen, i int) { p.draw(s, i, sz.h) },
				"sync":   func(s *litescreen.Screen, _ int) { p.draw(s, 0, sz.h); s.Sync() },
			} {
				b.Run(fmt.Sprintf("%s/%s/%s", sz.name, kind, name), func(b *testing.B) {
					out := &counter{}
					s, err := litescreen.NewWithOptions(litescreen.Options{Out: out, Size: fixedSize(sz.w, sz.h)})
					if err != nil {
						b.Fatal(err)
					}
					if err := s.Init(); err != nil {
						b.Fatal(err)
					}
					defer s.Fini()
					frame(s, 0)
					s.Show()
					out.n = 0
					b.ReportAllocs()
					i := 1
					for b.Loop() {
						frame(s, i)
						s.Show()
						i++
					}
					b.ReportMetric(float64(out.n)/float64(b.N), "sent/op")
				})
			}
		}
	}
}

// BenchmarkOpen measures a whole life of a screen. Its B/op is about what one
// takes in memory.
func BenchmarkOpen(b *testing.B) {
	for _, sz := range benchSizes {
		b.Run(sz.name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				s, _ := litescreen.NewWithOptions(litescreen.Options{Out: io.Discard, Size: fixedSize(sz.w, sz.h)})
				if err := s.Init(); err != nil {
					b.Fatal(err)
				}
				s.Show()
				s.Fini()
			}
		})
	}
}

// BenchmarkInput measures reading and parsing, from the bytes a terminal sends
// to the events a consumer gets.
func BenchmarkInput(b *testing.B) {
	for name, in := range map[string]string{
		"text":   strings.Repeat("some pasted text, ", 4000),
		"emoji":  strings.Repeat("\U0001F469\u200d\U0001F680 \u4e16", 4000),
		"arrows": strings.Repeat("\x1b[A\x1b[1;5C", 6000),
		"mouse":  strings.Repeat("\x1b[<35;101;42M", 6000),
	} {
		b.Run(name, func(b *testing.B) {
			b.SetBytes(int64(len(in)))
			b.ReportAllocs()
			for b.Loop() {
				s, _ := litescreen.NewWithOptions(litescreen.Options{
					In: bytes.NewReader([]byte(in)), Out: io.Discard, Size: fixedSize(200, 60),
				})
				s.EnableMouse()
				if err := s.Init(); err != nil {
					b.Fatal(err)
				}
				events := make(chan tcell.Event, 256)
				done := make(chan struct{})
				go func() {
					s.ChannelEvents(events, nil)
					close(events)
				}()
				go func() {
					for range events {
					}
					close(done)
				}()
				<-done
				s.Fini()
			}
		})
	}
}
