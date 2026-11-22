package agent_test

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/ewtodd/son-of-anton/daemon/internal/fakellm"
	"github.com/ewtodd/son-of-anton/daemon/internal/prompt"
	"github.com/ewtodd/son-of-anton/daemon/internal/store"
)

// A message read without a turn (Session.ReadAt, an unmentioned group
// message) is a user row stamped as a turn's would be. Reading sends nothing;
// the next turn's request joins the read rows and its own message into one
// user message, so roles still alternate and the earlier request stays a byte
// prefix of it.
func TestReadMessagesJoinTheNextTurn(t *testing.T) {
	st := newStore(t)
	fake := fakellm.New(t, fakellm.Turn{Content: "one"}, fakellm.Turn{Content: "two"})
	r := runner(st, fake, "sys "+prompt.Guidance, nil)
	r.MessageTimestamps = true
	s, err := r.NewSession(ctx, "chat", "/w")
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("TZ", "UTC")
	at := time.Date(2026, 11, 22, 15, 0, 0, 0, time.UTC)
	if _, err := s.SendAt(ctx, "hello", at, nil); err != nil {
		t.Fatal(err)
	}

	m, err := s.ReadAt(ctx, "Mom: dinner at six", nil, at.Add(time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	if m.Seq == 0 || m.Role != "user" || m.Content != "Mom: dinner at six" ||
		m.APIContent != "[Sun 2026-11-22 15:01 UTC] Mom: dinner at six" {
		t.Fatalf("read row = %+v", m)
	}
	if _, err := s.ReadAt(ctx, "Dad: I'll bring pie", nil, at.Add(2*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if n := fake.Count(); n != 1 {
		t.Fatalf("requests = %d; reading sends nothing", n)
	}

	if _, err := s.SendAt(ctx, "what's the plan?", at.Add(3*time.Minute), nil); err != nil {
		t.Fatal(err)
	}
	req := decode(t, fake.Messages(1))
	var roles []string
	for _, w := range req {
		roles = append(roles, w.Role)
	}
	if strings.Join(roles, ",") != "system,user,assistant,user" {
		t.Fatalf("roles = %v", roles)
	}
	want := "[Sun 2026-11-22 15:01 UTC] Mom: dinner at six\n\n" +
		"[Sun 2026-11-22 15:02 UTC] Dad: I'll bring pie\n\n" +
		"[Sun 2026-11-22 15:03 UTC] what's the plan?"
	if req[3].Content != want {
		t.Fatalf("joined user message = %q, want %q", req[3].Content, want)
	}
	for i, raw := range fake.Messages(0) {
		if !bytes.Equal(raw, fake.Messages(1)[i]) {
			t.Fatalf("message %d changed between requests:\n%s\n%s", i, raw, fake.Messages(1)[i])
		}
	}

	rows, err := st.Messages(ctx, s.ID())
	if err != nil {
		t.Fatal(err)
	}
	roles = roles[:0]
	for _, row := range rows {
		roles = append(roles, row.Role)
	}
	if strings.Join(roles, ",") != "user,assistant,user,user,user,assistant" {
		t.Fatalf("stored roles = %v; each read is its own row", roles)
	}
}

// A read row's images ride the joined message: its text, its image, then the
// turn's text as the next paragraph.
func TestAReadImageJoinsTheNextTurn(t *testing.T) {
	st := newStore(t)
	fake := fakellm.New(t, fakellm.Turn{Content: "nice"})
	r := runner(st, fake, "sys", nil)
	r.Vision = func(string) bool { return true }
	s, err := r.NewSession(ctx, "chat", "/w")
	if err != nil {
		t.Fatal(err)
	}
	img, err := st.PutMedia(ctx, "image/png", "dog.png", []byte("png bytes"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.ReadAt(ctx, "Mom: look at the dog", []store.Image{img}, time.Now()); err != nil {
		t.Fatal(err)
	}
	send(t, s, "cute, right?")
	var msgs []struct {
		Role    string          `json:"role"`
		Content json.RawMessage `json:"content"`
	}
	for _, raw := range fake.Messages(0) {
		var m struct {
			Role    string          `json:"role"`
			Content json.RawMessage `json:"content"`
		}
		if err := json.Unmarshal(raw, &m); err != nil {
			t.Fatal(err)
		}
		msgs = append(msgs, m)
	}
	if len(msgs) != 2 || msgs[1].Role != "user" {
		t.Fatalf("request = %+v; one joined user message after the system prompt", msgs)
	}
	var parts []struct {
		Type     string `json:"type"`
		Text     string `json:"text"`
		ImageURL *struct {
			URL string `json:"url"`
		} `json:"image_url"`
	}
	if err := json.Unmarshal(msgs[1].Content, &parts); err != nil {
		t.Fatalf("content %s: %v", msgs[1].Content, err)
	}
	if len(parts) != 3 || parts[0].Text != "Mom: look at the dog" || parts[1].Type != "image_url" ||
		parts[1].ImageURL == nil || !strings.HasPrefix(parts[1].ImageURL.URL, "data:image/png;base64,") ||
		parts[2].Text != "\n\ncute, right?" {
		t.Fatalf("parts = %+v", parts)
	}
}

// PrefillRequest is the next turn's request up to its last stored row: the
// same messages, the read rows as its last user message, the session's
// effort, on the model asked for. After a turn's reply there is nothing to
// prefill.
func TestPrefillRequestIsTheNextTurnsStart(t *testing.T) {
	st := newStore(t)
	fake := fakellm.New(t, fakellm.Turn{Content: "one"}, fakellm.Turn{Content: "two"})
	r := runner(st, fake, "sys "+prompt.Guidance, nil)
	r.MessageTimestamps = true
	s, err := r.NewSession(ctx, "chat", "/w")
	if err != nil {
		t.Fatal(err)
	}
	send(t, s, "hello")
	if _, ok, err := s.PrefillRequest(ctx, "eklow/bolt"); ok || err != nil {
		t.Fatalf("after a reply: ok %v, err %v", ok, err)
	}
	for _, m := range []string{"Mom: dinner at six?", "Dad: or seven?"} {
		if _, err := s.ReadAt(ctx, m, nil, time.Now()); err != nil {
			t.Fatal(err)
		}
	}
	req, ok, err := s.PrefillRequest(ctx, "eklow/bolt")
	if err != nil || !ok {
		t.Fatalf("ok %v, err %v", ok, err)
	}
	if req.Model != "eklow/bolt" || req.ReasoningEffort != "high" || len(req.Messages) != 4 {
		t.Fatalf("request = %+v", req)
	}
	send(t, s, "so?")
	turn := decode(t, fake.Messages(1))
	for i := 0; i < 3; i++ {
		if turn[i].Role != req.Messages[i].Role || turn[i].Content != req.Messages[i].Content {
			t.Fatalf("message %d: turn %+v, prefill %+v", i, turn[i], req.Messages[i])
		}
	}
	last := req.Messages[3].Content
	if req.Messages[3].Role != "user" || !strings.HasPrefix(turn[3].Content, last+"\n\n") {
		t.Fatalf("the turn's user message %q does not start with the prefilled one %q", turn[3].Content, last)
	}
}

// Reading never runs into a turn: it fails while one runs.
func TestReadingFailsDuringATurn(t *testing.T) {
	st := newStore(t)
	hold := make(chan struct{})
	fake := fakellm.New(t, fakellm.Turn{Content: "slow", Release: hold})
	s, err := runner(st, fake, "sys", nil).NewSession(ctx, "chat", "/w")
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		_, err := s.Send(ctx, "go", nil)
		done <- err
	}()
	deadline := time.Now().Add(5 * time.Second)
	for fake.Count() < 1 {
		if time.Now().After(deadline) {
			t.Fatal("the turn never reached the model")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if _, err := s.ReadAt(ctx, "aside", nil, time.Now()); err == nil {
		t.Fatal("ReadAt during a turn succeeded")
	}
	close(hold)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}
