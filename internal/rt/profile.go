package rt

import (
	"cmp"
	"fmt"
	"io"
	"slices"
	"sync/atomic"
	"time"

	"github.com/goslogan/go-icon/internal/ucode"
)

// profile counts how often each source line is reached, and samples which one
// is being executed. Unlike the C version, it samples by elapsed time and not
// by processor time.
type profile struct {
	lines  []ucode.SourceLine
	visits []int64
	ticks  []int64
	latest atomic.Int32
	stop   chan struct{}
	done   chan struct{}
}

func newProfile(lines []ucode.SourceLine) *profile {
	p := &profile{
		lines:  lines,
		visits: make([]int64, len(lines)),
		ticks:  make([]int64, len(lines)),
		stop:   make(chan struct{}),
		done:   make(chan struct{}),
	}
	p.latest.Store(-1)
	go p.sample()
	return p
}

func (p *profile) sample() {
	defer close(p.done)
	t := time.NewTicker(time.Millisecond)
	defer t.Stop()
	for {
		select {
		case <-t.C:
			if i := p.latest.Load(); i >= 0 {
				p.ticks[i]++
			}
		case <-p.stop:
			return
		}
	}
}

func (p *profile) visit(line int32) {
	p.visits[line]++
	p.latest.Store(line)
}

// report writes the ticks and visits for each line that was reached. A line can
// have several entries, one for each place where its code starts or resumes; the
// largest number of visits is what counts. Files are in the order in which they
// were linked.
func (p *profile) report(w io.Writer) {
	close(p.stop)
	<-p.done
	merged := map[ucode.SourceLine]int{} // to the first entry
	fileOrder := map[string]int{}
	var order []int
	for i, l := range p.lines {
		if p.visits[i] == 0 {
			continue
		}
		if _, ok := fileOrder[l.File]; !ok {
			fileOrder[l.File] = i
		}
		if j, ok := merged[l]; ok {
			p.visits[j] = max(p.visits[j], p.visits[i])
			p.ticks[j] += p.ticks[i]
		} else {
			merged[l] = i
			order = append(order, i)
		}
	}
	slices.SortFunc(order, func(i, j int) int {
		a, b := p.lines[i], p.lines[j]
		return cmp.Or(fileOrder[a.File]-fileOrder[b.File], a.Line-b.Line)
	})
	for _, i := range order {
		fmt.Fprintf(w, "%5d %10d  %s %d\n", p.ticks[i], p.visits[i], p.lines[i].File, p.lines[i].Line)
	}
}
