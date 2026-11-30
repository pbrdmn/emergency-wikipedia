// Package progress provides a small, dependency-free progress renderer for
// long-running CLI operations.
package progress

import (
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"time"

	"golang.org/x/term"
)

var phaseInfo = map[string]struct {
	Index int
	Label string
}{
	"ranking":    {1, "Pageview rankings"},
	"resolving":  {2, "Resolving titles"},
	"fetching":   {3, "Fetching articles"},
	"images":     {3, "Fetching images"},
	"linking":    {4, "Indexing links"},
	"optimizing": {4, "Optimizing search"},
	"reindex":    {4, "Rebuilding search"},
}

type Renderer struct {
	mu      sync.Mutex
	out     io.Writer
	enabled bool
	ansi    bool
	last    time.Time

	phase      string
	phaseStart time.Time
	phaseDone  int
}

// New creates a renderer. mode may be "auto", "plain" or "none".
func New(mode string) *Renderer {
	return NewWriter(os.Stderr, mode)
}

func NewWriter(out io.Writer, mode string) *Renderer {
	if mode == "none" || mode == "" && os.Getenv("WIKI_NO_PROGRESS") != "" {
		return &Renderer{out: out, enabled: false}
	}
	tty := false
	if f, ok := out.(*os.File); ok {
		tty = term.IsTerminal(int(f.Fd()))
	}
	ansi := tty
	if mode == "plain" {
		ansi = false
	}
	if mode != "auto" && mode != "plain" && mode != "none" {
		mode = "auto"
	}
	return &Renderer{out: out, enabled: mode != "none", ansi: ansi}
}

func (r *Renderer) Update(phase string, done, total int, detail string) {
	if r == nil || !r.enabled {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	now := time.Now()
	if r.phase != phase {
		r.phase = phase
		r.phaseStart = now
		r.phaseDone = done
		r.last = time.Time{}
	}
	if r.ansi {
		if now.Sub(r.last) < 100*time.Millisecond && done < total {
			return
		}
		r.last = now
		r.renderANSI(done, total, detail)
		return
	}
	if now.Sub(r.last) < 3*time.Second && done < total {
		return
	}
	r.last = now
	if total > 0 {
		fmt.Fprintf(r.out, "Phase %d/4  %-18s %d/%d (%d%%)  %s\n", phaseInfo[phase].Index, phaseInfo[phase].Label, done, total, done*100/total, detail)
	} else {
		fmt.Fprintf(r.out, "Phase %d/4  %-18s %d  %s\n", phaseInfo[phase].Index, phaseInfo[phase].Label, done, detail)
	}
}

func (r *Renderer) renderANSI(done, total int, detail string) {
	info := phaseInfo[r.phase]
	label := fmt.Sprintf("Phase %d/4  %-18s", info.Index, info.Label)
	var bar, stats string
	if total > 0 {
		const width = 20
		filled := done * width / total
		if filled > width {
			filled = width
		}
		bar = "[" + strings.Repeat("█", filled) + strings.Repeat("░", width-filled) + "]"
		stats = fmt.Sprintf("%d/%d (%d%%)", done, total, done*100/total)
		if rate, eta := r.rateETA(done, total); rate > 0 {
			stats += fmt.Sprintf("  %.1f/s  eta %s", rate, shortDuration(eta))
		}
	} else {
		spinner := []string{"⠋", "⠙", "⠹", "⠸", "⠼", "⠴", "⠦", "⠧", "⠇", "⠏"}
		bar = "[" + spinner[int(time.Since(r.phaseStart)/(120*time.Millisecond))%len(spinner)] + "]"
		stats = fmt.Sprintf("%d", done)
	}
	line := label + " " + bar + " " + stats
	if detail != "" {
		line += "  " + detail
	}
	fmt.Fprintf(r.out, "\r\x1b[2K%s", truncate(line, 150))
}

func (r *Renderer) rateETA(done, total int) (float64, time.Duration) {
	elapsed := time.Since(r.phaseStart).Seconds()
	delta := done - r.phaseDone
	if elapsed < 1 || delta <= 0 {
		return 0, 0
	}
	rate := float64(delta) / elapsed
	remaining := time.Duration(float64(total-done)/rate) * time.Second
	return rate, remaining
}

func shortDuration(d time.Duration) string {
	if d < time.Minute {
		return fmt.Sprintf("%ds", int(d.Seconds()))
	}
	if d < time.Hour {
		return fmt.Sprintf("%dm%02ds", int(d.Minutes()), int(d.Seconds())%60)
	}
	return fmt.Sprintf("%dh%02dm", int(d.Hours()), int(d.Minutes())%60)
}

func truncate(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n-1]) + "…"
}

func (r *Renderer) Finish() {
	if r == nil || !r.enabled {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.ansi {
		fmt.Fprint(r.out, "\r\x1b[2K")
	}
}

func (r *Renderer) Line(format string, args ...any) {
	if r == nil || !r.enabled {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.ansi {
		fmt.Fprint(r.out, "\r\x1b[2K")
	}
	fmt.Fprintf(r.out, format+"\n", args...)
}
