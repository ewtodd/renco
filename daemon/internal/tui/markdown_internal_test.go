package tui

import (
	"strings"
	"testing"
)

// Code rows carry the id of the whole span, including a code block nested in
// a list, so clicking any of its rows opens the right text.
func TestMarkdownRowsNameCodeSpans(t *testing.T) {
	src := "Intro\n\n```\none\ntwo\n```\n\n- item\n\n  ```\n  three\n  ```\n"
	md := markdownRows(markdownTheme(), src, 100)
	if len(md.spans) != 2 {
		t.Fatalf("got %d code spans, want 2: %+v", len(md.spans), md.spans)
	}
	for i, want := range []string{"one\ntwo", "three"} {
		if md.spans[i].text != want {
			t.Fatalf("span %d = %q, want %q", i+1, md.spans[i].text, want)
		}
	}
	for _, tc := range []struct {
		part string
		id   int
	}{{"Intro", 0}, {"one", 1}, {"two", 1}, {"three", 2}} {
		found := false
		for i, row := range md.rows {
			if strings.Contains(stripANSI(row), tc.part) {
				found = true
				if md.code[i] != tc.id {
					t.Fatalf("row %q has code id %d, want %d", stripANSI(row), md.code[i], tc.id)
				}
			}
		}
		if !found {
			t.Fatalf("no row holds %q", tc.part)
		}
	}
}
