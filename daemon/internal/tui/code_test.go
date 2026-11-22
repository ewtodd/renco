package tui_test

import (
	"encoding/base64"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/ewtodd/son-of-anton/daemon/internal/fakellm"
	"github.com/ewtodd/son-of-anton/daemon/internal/tui"
)

// A click on a code row opens the whole uncut block, and one key copies it —
// every line, with no rail or feed margin and no tail lost to the cut.
func TestClickingACodeBlockCopiesTheWholeBlock(t *testing.T) {
	first := "echo first"
	long := "nix build .#soa-d " + strings.Repeat("--with-flag ", 10) + "--done"
	last := "echo last"
	want := strings.Join([]string{first, long, last}, "\n")
	fake := fakellm.New(t, fakellm.Turn{Content: "Run this:\n\n```sh\n" + want + "\n```"})
	d := newDaemon(t, fake)
	a := open(t, d, tui.Options{})
	send(a, "go")
	s := idle(t, a, "Run this:")
	row, col := rowOf(s, "▎"+first)
	if row < 0 {
		t.Fatalf("the code line is not on the screen:\n%s", s)
	}
	if a.Copied() != "" {
		t.Fatal("something was copied before the click")
	}
	a.Click(col+2, row) // past the feed margin and the ▎ rail
	waitScreen(t, a, "Code block", first, last)
	if got := a.Copied(); got != "" {
		t.Fatalf("opening the viewer copied %q", got)
	}
	if strings.Contains(a.Screen(), "--done") {
		t.Fatalf("the viewer drew the long line whole instead of scrolling it:\n%s", a.Screen())
	}
	// Arrows walk the line under the viewer's narrower card.
	for range 30 {
		a.Press("right")
	}
	waitScreen(t, a, "--done")
	a.Press("enter")
	waitScreen(t, a, "copied")
	if got := a.Copied(); got != want {
		t.Fatalf("the viewer copied %q, want the whole block", got)
	}
	a.Press("esc")
	waitGone(t, a, "Code block")
}

// Each code row opens its own block, and 'c' copies just that one.
func TestTheCodeViewerOpensTheClickedBlock(t *testing.T) {
	one, two := "first block line", "second block line"
	fake := fakellm.New(t, fakellm.Turn{Content: "Two blocks:\n\n```\n" + one + "\n```\n\n```\n" + two + "\n```"})
	d := newDaemon(t, fake)
	a := open(t, d, tui.Options{})
	send(a, "go")
	s := idle(t, a, "Two blocks:")
	for _, tc := range []struct {
		text  string
		title string
	}{{one, "Code block (1 of 2)"}, {two, "Code block (2 of 2)"}} {
		row, col := rowOf(s, "▎"+tc.text)
		if row < 0 {
			t.Fatalf("%q is not on the screen:\n%s", tc.text, s)
		}
		a.Click(col+2, row)
		waitScreen(t, a, tc.title)
		a.Press("c")
		waitScreen(t, a, "copied")
		if got := a.Copied(); got != tc.text {
			t.Fatalf("the viewer copied %q, want %q", got, tc.text)
		}
		a.Press("esc")
		s = waitGone(t, a, "Code block")
	}
}

// A block taller than the card scrolls a line at a time; no key reaches the
// session while the viewer is open.
func TestTheCodeViewerScrollsTallBlocks(t *testing.T) {
	var b strings.Builder
	for i := range 24 {
		fmt.Fprintf(&b, "cmd %02d --flag\n", i)
	}
	code := strings.TrimSuffix(b.String(), "\n")
	fake := fakellm.New(t, fakellm.Turn{Content: "Many lines:\n\n```\n" + code + "\n```"})
	d := newDaemon(t, fake)
	a := open(t, d, tui.Options{})
	send(a, "go")
	s := idle(t, a, "cmd 23")
	row, col := rowOf(s, "▎cmd")
	if row < 0 {
		t.Fatalf("the code block is not on the screen:\n%s", s)
	}
	a.Click(col+2, row)
	waitScreen(t, a, "Code block")
	if strings.Contains(a.Screen(), "cmd 23") {
		t.Fatalf("the viewer drew the whole block:\n%s", a.Screen())
	}
	for range 24 {
		a.Press("down")
	}
	waitScreen(t, a, "cmd 23")
	a.Press("esc")
	waitGone(t, a, "Code block")
}

// Copying from the viewer puts the same bytes on the terminal clipboard as a
// drag copy: OSC 52, in a real terminal session.
func TestTheCodeViewerCopiesOverOSC52(t *testing.T) {
	code := "echo copy me\nsecond line"
	fake := fakellm.New(t, fakellm.Turn{Content: "```\n" + code + "\n```"})
	d := newDaemon(t, fake)
	term := openTerminal(t, d)
	send(term.App, "go")
	s := waitScreen(t, term.App, "▎echo copy me")
	row, col := rowOf(s, "▎echo copy me")
	term.Click(col+2, row)
	waitScreen(t, term.App, "Code block")
	term.Press("enter")
	want := "\x1b]52;c;" + base64.StdEncoding.EncodeToString([]byte(code)) + "\x07"
	deadline := time.Now().Add(waitFor)
	for {
		if strings.Contains(term.output(), want) {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("no OSC 52 copy of %q in the terminal output", code)
		}
		time.Sleep(20 * time.Millisecond)
	}
}
