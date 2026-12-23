// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"bytes"
	"fmt"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/ackstorm/ach/internal/cli/hydrate"
)

func TestUI_ItemsCollapse(t *testing.T) {
	var b bytes.Buffer
	u := newUI(&b, false)
	var cs []hydrate.ItemChange
	for i := 0; i < 10; i++ {
		cs = append(cs, hydrate.ItemChange{Op: hydrate.OpAdd, Kind: "plugin", Name: fmt.Sprintf("p%d", i), Files: 3})
	}
	u.items("", cs)
	got := b.String()
	if !strings.HasPrefix(got, "             + plugin  p0               3 files\n") {
		t.Fatalf("first line wrong:\n%q", got)
	}
	if !strings.Contains(got, "… 2 more (--verbose)") || strings.Count(got, "\n") != 9 {
		t.Fatalf("collapse wrong:\n%s", got)
	}
}

func TestUI_RelayRewritesEngineNotes(t *testing.T) {
	var b bytes.Buffer
	u := newUI(&b, false)
	u.relay(bytes.NewBufferString("note: claude-code: x\nnotice: z\nwarning: y\nplain\n"))
	want := "        Note claude-code: x\n        Note z\n     Warning y\nplain\n"
	if b.String() != want {
		t.Fatalf("got %q want %q", b.String(), want)
	}
}

func TestUI_Verb(t *testing.T) {
	var b bytes.Buffer
	newUI(&b, false).verb("Finished", "3 changed, 50 unchanged in %s", elapsed(1400*time.Millisecond))
	if b.String() != "    Finished 3 changed, 50 unchanged in 1.4s\n" {
		t.Fatalf("%q", b.String())
	}
}

func TestProgress(t *testing.T) {
	const erase = "\r\x1b[K"
	for _, tc := range []struct {
		name string
		tty  bool
		wait time.Duration
		want string
	}{
		{"no terminal", false, 2 * time.Second, ""},
		{"fast answer", true, progressDelay / 2, ""},
		{"slow answer", true, progressDelay + progressTick/2, erase + "⠋ Searching… 1/2 (0s)" + erase},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				var out bytes.Buffer
				p := startProgress(&out, tc.tty, "Searching")
				p.total.Store(2)
				p.done.Add(1)
				time.Sleep(tc.wait)
				p.stop()
				p.stop()
				if out.String() != tc.want {
					t.Errorf("progress = %q, want %q", out.String(), tc.want)
				}
			})
		})
	}
	synctest.Test(t, func(t *testing.T) {
		var out bytes.Buffer
		p := startProgress(&out, true, "Reading crm")
		time.Sleep(83*time.Second + progressTick/2)
		p.stop()
		if !strings.Contains(out.String(), " Reading crm… (1m23s)\r\x1b[K") {
			t.Errorf("no elapsed time in %q", out.String()[max(0, out.Len()-80):])
		}
	})
}

func TestProgressNote(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var out bytes.Buffer
		p := startProgress(&out, false, "")
		p.note("bot", "\x1b[31mStill\a working\b...\u009b\x1b[0m\nsecond line")
		time.Sleep(progressRepeat / 2)
		p.note("bot", "Still working...")
		time.Sleep(progressRepeat)
		p.note("bot", "Still working...")
		p.stop()
		if want := "[00:00] Still working...\n[01:30] Still working...\n"; out.String() != want {
			t.Errorf("lines = %q, want %q", out.String(), want)
		}
	})
	synctest.Test(t, func(t *testing.T) {
		var out bytes.Buffer
		p := startProgress(&out, true, "Waiting for bot")
		p.note("bot", "Still working...")
		time.Sleep(progressDelay + progressTick/2)
		p.stop()
		if !strings.Contains(out.String(), "⠋ bot: Still working… (0s)\r\x1b[K") {
			t.Errorf("spinner = %q", out.String())
		}
	})
}
