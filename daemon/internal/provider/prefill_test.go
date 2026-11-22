package provider_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/ewtodd/son-of-anton/daemon/internal/provider"
)

// A prefill-only request is the turn's request with max_tokens 0 sent
// (not omitted), streamed like every request; the reply's usage chunk,
// with eklow's restored_tokens and prefill fields, is what comes back.
func TestPrefillSendsMaxTokensZeroAndReadsTheUsage(t *testing.T) {
	var got map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if err := json.Unmarshal(body, &got); err != nil {
			t.Errorf("body %s: %v", body, err)
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, `data: {"choices":[{"index":0,"delta":{},"finish_reason":"length"}]}`+"\n\n"+
			`data: {"choices":[],"usage":{"prompt_tokens":900,"completion_tokens":0,`+
			`"prompt_tokens_details":{"cached_tokens":700,"restored_tokens":512},"prefill":{"positions":900,"complete":true}}}`+"\n\n"+
			"data: [DONE]\n\n")
	}))
	defer srv.Close()
	c := provider.New(srv.URL, "k")
	res, err := c.Prefill(context.Background(), provider.Request{Model: "eklow/bolt", ReasoningEffort: "high",
		Messages: []provider.Message{{Role: "system", Content: "sys"}, {Role: "user", Content: "hi"}}, MaxTokens: 99})
	if err != nil {
		t.Fatal(err)
	}
	if res != (provider.Prefilled{PromptTokens: 900, CachedTokens: 700, RestoredTokens: 512, Positions: 900, Complete: true}) {
		t.Fatalf("Prefill = %+v", res)
	}
	if mt, ok := got["max_tokens"].(float64); !ok || mt != 0 {
		t.Fatalf("max_tokens = %v (%v); it must be sent as 0", got["max_tokens"], ok)
	}
	if got["stream"] != true || got["model"] != "eklow/bolt" || got["reasoning_effort"] != "high" {
		t.Fatalf("body = %v", got)
	}
}

// A server that refuses the request is an HTTPError; a stream without usage
// is an error too.
func TestPrefillFailures(t *testing.T) {
	refuse := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, `{"error":"max_tokens must be positive"}`, http.StatusBadRequest)
	}))
	defer refuse.Close()
	_, err := provider.New(refuse.URL, "k").Prefill(context.Background(), provider.Request{Model: "m"})
	var he *provider.HTTPError
	if !errors.As(err, &he) || he.Status != http.StatusBadRequest {
		t.Fatalf("err = %v", err)
	}
	bare := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "data: [DONE]\n\n")
	}))
	defer bare.Close()
	if _, err := provider.New(bare.URL, "k").Prefill(context.Background(), provider.Request{Model: "m"}); err == nil {
		t.Fatal("a reply without usage was taken")
	}
}
