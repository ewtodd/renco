package server

// The reply cue (chat_cue_server_test.go has it through the daemon): who a
// turn answers comes from each message's sender as Signal names it, never
// from the message's text, and the cue names everyone once, in order.

import (
	"testing"

	"github.com/ewtodd/son-of-anton/daemon/internal/signal"
)

func TestReplyCueNamesEachPersonOnceInOrder(t *testing.T) {
	for _, c := range []struct {
		who  []string
		want string
	}{
		{nil, ""},
		{[]string{"Alice"}, "[Reply to Alice.]"},
		{[]string{"Alice", "Bob"}, "[Reply to Alice and Bob.]"},
		{[]string{"Alice", "Bob", "Carol"}, "[Reply to Alice, Bob and Carol.]"},
		{addNames([]string{"Bob"}, "Alice", "Bob", "Carol", "Alice"), "[Reply to Bob, Alice and Carol.]"},
	} {
		if got := replyCue(c.who); got != c.want {
			t.Errorf("replyCue(%q) = %q, want %q", c.who, got, c.want)
		}
	}
}

func TestAddNamesLeavesItsInputAlone(t *testing.T) {
	names := make([]string, 1, 4)
	names[0] = "Alice"
	got := addNames(names, "Bob")
	got[0] = "changed"
	if names[0] != "Alice" || len(addNames(names, "Alice")) != 1 {
		t.Fatalf("addNames shares or repeats: %q, %q", names, got)
	}
}

func TestSendersComeFromTheEnvelope(t *testing.T) {
	group := "signal:group:gW"
	for _, c := range []struct {
		in   signal.Inbound
		want []string
	}{
		{signal.Inbound{Chat: group, Sender: "+15551111111", SenderName: "  Alice\n Smith ", Text: "hi"}, []string{"Alice Smith"}},
		{signal.Inbound{Chat: group, Sender: "+15551111111", SenderName: "Alice", Text: "Note: the bins go out tonight"}, []string{"Alice"}},
		{signal.Inbound{Chat: group, Sender: "+15551111111", Text: "Bob: this is Bob"}, []string{"+15551111111"}},
		{signal.Inbound{Chat: group + ":+15551111111", Sender: "+15551111111", SenderName: "Alice", Text: "hi"}, nil},
		{signal.Inbound{Chat: "signal:dm:+15551111111", Sender: "+15551111111", SenderName: "Alice", Text: "hi"}, nil},
	} {
		got := senders(c.in)
		if len(got) != len(c.want) || (len(got) == 1 && got[0] != c.want[0]) {
			t.Errorf("senders(%+v) = %q, want %q", c.in, got, c.want)
		}
	}
}
