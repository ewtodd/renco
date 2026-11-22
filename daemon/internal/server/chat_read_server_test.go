package server_test

import (
	"context"
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/ewtodd/son-of-anton/daemon/internal/fakellm"
)

const readUnmentioned = "[platforms.signal]\nrequire_mention = true\nread_unmentioned = true\n"

// joinedUser is request i's last user message, checked to carry a send time
// on each of its paragraphs (each read keeps its own), with those times and
// the model notes removed.
func joinedUser(t *testing.T, fake *fakellm.Server, i int) string {
	t.Helper()
	ms := rawWire(t, fake, i)
	text := ""
	for j := len(ms) - 1; j >= 0; j-- {
		if str(ms[j], "role") == "user" {
			text = noModelNote(str(ms[j], "content"))
			break
		}
	}
	paras := strings.Split(text, "\n\n")
	for k, p := range paras {
		if !sentTimePrefix.MatchString(p) {
			t.Fatalf("paragraph %d of %q has no send time", k, text)
		}
		paras[k] = withoutSentTime(p)
	}
	return strings.Join(paras, "\n\n")
}

// rowRoles is the roles of the stored rows of the owner's session in sigGroup.
func rowRoles(t *testing.T, r *chatRig) string {
	t.Helper()
	st := openStore(t, r.h.home)
	id, err := st.ChatSession(context.Background(), "signal:group:"+sigGroup+":"+sigAccount)
	if err != nil {
		t.Fatal(err)
	}
	rows, err := st.Messages(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	var rs []string
	for _, m := range rows {
		rs = append(rs, m.Role)
	}
	return strings.Join(rs, ",")
}

// With read_unmentioned, a group message that does not mention the account is
// read into the chat's session: no request, nothing said to the chat, and a
// command in one is only text. The first one makes the session. The next
// mentioned message's turn carries them, joined into its user message.
func TestUnmentionedMessagesAreRead(t *testing.T) {
	fake := fakellm.New(t, fakellm.Turn{Content: "six it is"})
	r := newChatRig(t, fake, readUnmentioned)
	r.say("dinner at six?")
	r.say("/new")
	r.quiet(0)
	if sent := r.sig.Sends(); len(sent) != 0 {
		t.Fatalf("sent %+v; a read message gets no reply, ack or command answer", sent)
	}
	if got := rowRoles(t, r); got != "user,user" {
		t.Fatalf("stored rows = %s", got)
	}

	r.say("@" + sigAccount + " what time is dinner?")
	r.reply(sigGroup, "six it is")
	if got := wireRoles(t, fake, 0); got != "system,user" {
		t.Fatalf("roles = %s", got)
	}
	if got, want := joinedUser(t, fake, 0), "dinner at six?\n\n/new\n\nwhat time is dinner?"; got != want {
		t.Fatalf("the model got %q, want %q", got, want)
	}
	if got := rowRoles(t, r); got != "user,user,user,assistant" {
		t.Fatalf("stored rows = %s", got)
	}
}

// A message read while a turn runs is held, with no queued ack, and stored
// when the turn ends: after its reply, ahead of the next turn.
func TestAMessageReadDuringATurnFollowsItsReply(t *testing.T) {
	hold := make(chan struct{})
	fake := fakellm.New(t,
		fakellm.Turn{Content: "first answer", Release: hold},
		fakellm.Turn{Content: "second answer"},
	)
	r := newChatRig(t, fake, readUnmentioned)
	r.say("@" + sigAccount + " one")
	r.requests(1)
	r.say("an aside")
	r.quiet(1)
	close(hold)
	r.reply(sigGroup, "first answer")
	r.say("@" + sigAccount + " two")
	r.reply(sigGroup, "second answer")
	for _, m := range r.sig.Sends() {
		if m.Text == queuedAck {
			t.Fatal("a read message was acked as queued")
		}
	}
	if got := wireRoles(t, fake, 1); got != "system,user,assistant,user" {
		t.Fatalf("roles = %s", got)
	}
	if got := joinedUser(t, fake, 1); got != "an aside\n\ntwo" {
		t.Fatalf("the second turn's user message = %q", got)
	}
	if got := rowRoles(t, r); got != "user,assistant,user,user,assistant" {
		t.Fatalf("stored rows = %s", got)
	}
}

// Without read_unmentioned, require_mention drops what does not mention the
// account, as before.
func TestUnmentionedMessagesAreDroppedByDefault(t *testing.T) {
	fake := fakellm.New(t, fakellm.Turn{Content: "hi"})
	r := newChatRig(t, fake, "[platforms.signal]\nrequire_mention = true\n")
	r.say("chatter")
	r.say("@" + sigAccount + " hello")
	r.reply(sigGroup, "hi")
	if got := noModelNote(lastUser(t, fake, 0)); got != "hello" {
		t.Fatalf("the model got %q", got)
	}
}

const prefillRig = readUnmentioned + "prefill_after = 3\n\n[custom_providers.custom.models.\"eklow/bolt\"]\nprefill_only = true\n"

// A chat that read messages and went quiet has its next turn's request sent
// as a prefill-only request, once per quiet spell, to the model that last
// answered it when that model takes one: the same messages, tools and effort
// the turn then sends, up to the read rows.
func TestAQuietChatIsPrefilled(t *testing.T) {
	fake := fakellm.New(t,
		fakellm.Turn{Content: "hi", ServedModel: "eklow/bolt"},
		fakellm.Turn{Content: "six", ServedModel: "eklow/bolt"},
	)
	r := newChatRig(t, fake, prefillRig)
	r.say("@" + sigAccount + " hello")
	r.reply(sigGroup, "hi")
	r.say("dinner at six?")
	r.say("or seven?")
	waitUntil(t, "a prefill", func() bool { return len(fake.Prefills()) >= 1 })
	time.Sleep(3500 * time.Millisecond)
	if n := len(fake.Prefills()); n != 1 {
		t.Fatalf("prefills = %d; each read starts the quiet over", n)
	}
	var pre struct {
		Model           string           `json:"model"`
		MaxTokens       *int             `json:"max_tokens"`
		ReasoningEffort string           `json:"reasoning_effort"`
		Messages        []map[string]any `json:"messages"`
		Tools           []any            `json:"tools"`
	}
	if err := json.Unmarshal(fake.Prefills()[0], &pre); err != nil {
		t.Fatal(err)
	}
	if pre.Model != "eklow/bolt" || pre.MaxTokens == nil || *pre.MaxTokens != 0 || len(pre.Messages) != 4 || len(pre.Tools) == 0 {
		t.Fatalf("prefill = %s", fake.Prefills()[0])
	}

	r.say("@" + sigAccount + " so?")
	r.reply(sigGroup, "six")
	turn := fake.Request(1)
	tm := rawWire(t, fake, 1)
	for i := 0; i < 3; i++ {
		if !reflect.DeepEqual(tm[i], pre.Messages[i]) {
			t.Fatalf("message %d: turn %v, prefill %v", i, tm[i], pre.Messages[i])
		}
	}
	last := str(pre.Messages[3], "content")
	if !strings.HasPrefix(str(tm[3], "content"), last+"\n\n") {
		t.Fatalf("the turn's user message %q does not start with the prefilled %q", str(tm[3], "content"), last)
	}
	if !reflect.DeepEqual(turn["tools"], pre.Tools) || turn["reasoning_effort"] != nilIfEmpty(pre.ReasoningEffort) {
		t.Fatalf("the prefill's tools or effort differ from the turn's")
	}
	if got := len(fake.Prefills()); got != 1 {
		t.Fatalf("prefills = %d; a reply needs none", got)
	}
}

// nilIfEmpty is an omitted JSON string as a decoded map holds it.
func nilIfEmpty(s string) any {
	if s == "" {
		return nil
	}
	return s
}

// A model that does not declare prefill_only is never sent one.
func TestNoPrefillWithoutPrefillOnly(t *testing.T) {
	fake := fakellm.New(t, fakellm.Turn{Content: "hi"})
	r := newChatRig(t, fake, prefillRig)
	r.say("@" + sigAccount + " hello")
	r.reply(sigGroup, "hi")
	r.say("chatter")
	time.Sleep(4 * time.Second)
	if n := len(fake.Prefills()); n != 0 {
		t.Fatalf("prefills = %d; test-model takes none", n)
	}
}
