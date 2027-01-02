// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"bufio"
	"bytes"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"

	"github.com/charmbracelet/x/ansi"
	"golang.org/x/term"

	"github.com/ackstorm/ach/internal/cli/hydrate"
)

// ui renders the cargo-framed, git-itemised output every workspace verb shares:
// a right-aligned 12-col verb column, +/~/-/! item lines, and a Finished line.
// Color only on a terminal and only without NO_COLOR.
type ui struct {
	w       io.Writer
	color   bool
	verbose bool
}

// maxItems is how many item lines print before collapsing (--verbose shows all).
const maxItems = 8

func newUI(w io.Writer, verbose bool) *ui {
	f, ok := w.(*os.File)
	return &ui{w: w, verbose: verbose,
		color: ok && term.IsTerminal(int(f.Fd())) && os.Getenv("NO_COLOR") == ""}
}

const upToDate = "up to date"

const (
	green  = "32"
	yellow = "33"
	red    = "31"
	dim    = "2"
)

var verbColor = map[string]string{
	"Cloning": green, "Installing": green, "Removing": green, "Finished": green, "Launching": green,
	"Checking": green, "Downloading": green, "Verifying": green, "Replacing": green,
	"error": red, "Warning": yellow, "hint": dim, "Note": dim, "Notice": dim,
}

var opColor = map[hydrate.Op]string{hydrate.OpAdd: green, hydrate.OpUpdate: yellow, hydrate.OpRemove: red, '!': red}

func (u *ui) paint(code, s string) string {
	if !u.color || code == "" {
		return s
	}
	return "\x1b[" + code + "m" + s + "\x1b[0m"
}

func (u *ui) verb(v, format string, args ...any) {
	pad := fmt.Sprintf("%12s", v)
	_, _ = fmt.Fprintf(u.w, "%s %s\n", u.paint(verbColor[v], pad), fmt.Sprintf(format, args...))
}

// items prints one line per change; label fills the verb column of the first
// line only (a target or environment name in multi-row views).
func (u *ui) items(label string, cs []hydrate.ItemChange) {
	for i, c := range cs {
		if i == maxItems && !u.verbose {
			u.verb("", "… %d more (--verbose)", len(cs)-maxItems)
			return
		}
		if i > 0 {
			label = ""
		}
		line := strings.TrimRight(fmt.Sprintf("%s %-7s %-16s %s",
			u.paint(opColor[c.Op], string(rune(c.Op))), c.Kind, c.Name, filesNote(c.Files)), " ")
		u.verb(label, "%s", line)
	}
}

// targetItems prints each target's changes under its name, or one unlabelled
// list when every target changed the same items.
func (u *ui) targetItems(results []hydrate.Result, none string) {
	if len(results) == 0 {
		return
	}
	if sameChanges(results) {
		u.items("", results[0].Changes)
		return
	}
	for _, r := range results {
		if len(r.Changes) == 0 {
			u.verb(r.PlatformID, "%s", none)
			continue
		}
		u.items(r.PlatformID, r.Changes)
	}
}

// relay re-emits the engine's buffered stderr after the Finished line (build
// u on stderr: these stay off stdout), mapping its "note:"/"notice:"/
// "warning:" lines onto the verb column. A repeated note prints once (one per
// target otherwise, e.g. the .gitignore note); other lines pass verbatim.
func (u *ui) relay(buf *bytes.Buffer) {
	seen := map[string]bool{}
	sc := bufio.NewScanner(buf)
	for sc.Scan() {
		line := sc.Text()
		prefixed := strings.HasPrefix(line, "note: ") || strings.HasPrefix(line, "notice: ") ||
			strings.HasPrefix(line, "warning: ")
		if prefixed && seen[line] {
			continue
		}
		seen[line] = true
		switch {
		case strings.HasPrefix(line, "note: "), strings.HasPrefix(line, "notice: "):
			u.verb("Note", "%s", line[strings.IndexByte(line, ' ')+1:])
		case strings.HasPrefix(line, "warning: "):
			u.verb("Warning", "%s", strings.TrimPrefix(line, "warning: "))
		default:
			_, _ = fmt.Fprintln(u.w, line)
		}
	}
}

const (
	progressDelay = 500 * time.Millisecond
	progressTick  = 100 * time.Millisecond
	// progressRepeat is how soon a repeated message prints again without a terminal.
	progressRepeat = time.Minute
)

// progress is one status line redrawn in place while a command waits; only a
// terminal shows it, and only once the wait passes progressDelay. It leaves the
// cursor after the text: at column 0 a block cursor hides the spinner.
type progress struct {
	w           io.Writer
	tty         bool
	began       time.Time
	label       atomic.Pointer[string]
	done, total atomic.Int64
	mu          sync.Mutex
	last        string
	lastAt      time.Time
	quit        chan struct{}
	wg          sync.WaitGroup
	once        sync.Once
}

// redraws reports whether w is a terminal that can erase and rewrite a line.
func redraws(w io.Writer) bool { return isTerminal(w) && os.Getenv("TERM") != "dumb" }

func startProgress(w io.Writer, tty bool, label string) *progress {
	p := &progress{w: w, tty: tty, began: time.Now(), quit: make(chan struct{})}
	p.label.Store(&label)
	if tty {
		p.wg.Add(1)
		go p.run()
	}
	return p
}

func (p *progress) run() {
	defer p.wg.Done()
	select {
	case <-p.quit:
		return
	case <-time.After(progressDelay):
	}
	frames := []rune("⠋⠙⠹⠸⠼⠴⠦⠧⠇⠏")
	tick := time.NewTicker(progressTick)
	defer tick.Stop()
	for i := 0; ; i++ {
		count := ""
		if total := p.total.Load(); total > 0 {
			count = fmt.Sprintf(" %d/%d", p.done.Load(), total)
		}
		tail := fmt.Sprintf("…%s (%s)", count, time.Since(p.began).Truncate(time.Second))
		label := *p.label.Load()
		// A line wider than the terminal wraps, and the erase would miss its first row.
		if f, ok := p.w.(*os.File); ok {
			if width, _, err := term.GetSize(int(f.Fd())); err == nil {
				label = ansi.Truncate(label, max(0, width-3-ansi.StringWidth(tail)), "")
			}
		}
		_, _ = fmt.Fprintf(p.w, "\r\x1b[K%c %s%s", frames[i%len(frames)], label, tail)
		select {
		case <-p.quit:
			_, _ = fmt.Fprint(p.w, "\r\x1b[K")
			return
		case <-tick.C:
		}
	}
}

// plain drops escape sequences and control characters, except line breaks and
// tabs, from text a server wrote: printed raw it could clear the screen or set
// the clipboard.
func plain(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) && r != '\n' && r != '\t' {
			return -1
		}
		return r
	}, ansi.Strip(s))
}

// note shows a message the server sent about a call: in the spinner on a
// terminal, else as a "[mm:ss] message" line, so an assistant sees the call is alive.
func (p *progress) note(who, message string) {
	message, _, _ = strings.Cut(strings.TrimSpace(plain(message)), "\n")
	if message = ansi.Truncate(message, 80, "…"); message == "" {
		return
	}
	if p.tty {
		label := who + ": " + strings.TrimRight(message, ".…")
		p.label.Store(&label)
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if message == p.last && time.Since(p.lastAt) < progressRepeat {
		return
	}
	p.last, p.lastAt = message, time.Now()
	waited := int(time.Since(p.began).Seconds())
	_, _ = fmt.Fprintf(p.w, "[%02d:%02d] %s\n", waited/60, waited%60, message)
}

// stop erases the line; call it before printing anything else.
func (p *progress) stop() {
	p.once.Do(func() { close(p.quit) })
	p.wg.Wait()
}

func elapsed(d time.Duration) string { return fmt.Sprintf("%.1fs", d.Seconds()) }

func filesNote(n int) string {
	if n <= 1 {
		return ""
	}
	return fmt.Sprintf("%d files", n)
}
