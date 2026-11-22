package provider

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
)

// prefillRequest is a prefill-only request's body: the request a turn would
// send, with max_tokens 0 sent rather than omitted. It streams, as every
// request does; only the usage chunk matters.
type prefillRequest struct {
	Model           string        `json:"model"`
	Messages        []Message     `json:"messages"`
	Tools           []Tool        `json:"tools,omitempty"`
	ReasoningEffort string        `json:"reasoning_effort,omitempty"`
	MaxTokens       int           `json:"max_tokens"`
	Stream          bool          `json:"stream"`
	StreamOptions   streamOptions `json:"stream_options"`
}

// Prefilled is what a prefill-only request reports.
type Prefilled struct {
	PromptTokens int
	// CachedTokens were in the server's cache already; RestoredTokens of them
	// came back from a cache outside its slots (eklow's disk cache).
	CachedTokens, RestoredTokens int
	// Positions is how many of the prompt's positions the server held when it
	// ended; Complete is false when a request that needed the slot took it.
	Positions int
	Complete  bool
}

type prefillUsage struct {
	PromptTokens        int `json:"prompt_tokens"`
	PromptTokensDetails struct {
		CachedTokens   int `json:"cached_tokens"`
		RestoredTokens int `json:"restored_tokens"`
	} `json:"prompt_tokens_details"`
	Prefill struct {
		Positions int  `json:"positions"`
		Complete  bool `json:"complete"`
	} `json:"prefill"`
}

// Prefill sends req as a prefill-only request (max_tokens 0) to a server that
// takes one: it prefills the prompt into its cache and generates nothing. One
// attempt, no retry, since it only saves the next turn time.
// req.ToolChoice, MaxTokens, Temperature, ResponseFormat and OnServed are not
// sent.
func (c *Client) Prefill(ctx context.Context, req Request) (Prefilled, error) {
	body, err := json.Marshal(prefillRequest{
		Model:           req.Model,
		Messages:        req.Messages,
		Tools:           req.Tools,
		ReasoningEffort: req.ReasoningEffort,
		Stream:          true,
		StreamOptions:   streamOptions{IncludeUsage: true},
	})
	if err != nil {
		return Prefilled{}, fmt.Errorf("provider: encoding request: %w", err)
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, c.BaseURL+"/chat/completions", bytes.NewReader(body))
	if err != nil {
		return Prefilled{}, err
	}
	httpReq.Header.Set("Authorization", "Bearer "+c.APIKey)
	httpReq.Header.Set("Content-Type", "application/json")
	resp, err := c.http.Do(httpReq)
	if err != nil {
		return Prefilled{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		data, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		return Prefilled{}, &HTTPError{Status: resp.StatusCode, Body: string(data)}
	}
	var usage *prefillUsage
	sc := bufio.NewScanner(resp.Body)
	sc.Buffer(make([]byte, 64*1024), 4<<20)
	for sc.Scan() {
		data, ok := strings.CutPrefix(sc.Text(), "data:")
		if data = strings.TrimSpace(data); !ok || data == "" || data == "[DONE]" {
			continue
		}
		var chunk struct {
			Usage *prefillUsage `json:"usage"`
		}
		if err := json.Unmarshal([]byte(data), &chunk); err != nil {
			return Prefilled{}, fmt.Errorf("provider: decoding a prefill reply: %w", err)
		}
		if chunk.Usage != nil {
			usage = chunk.Usage
		}
	}
	if err := sc.Err(); err != nil {
		return Prefilled{}, err
	}
	if usage == nil {
		return Prefilled{}, errors.New("provider: a prefill reply without usage")
	}
	return Prefilled{PromptTokens: usage.PromptTokens, CachedTokens: usage.PromptTokensDetails.CachedTokens,
		RestoredTokens: usage.PromptTokensDetails.RestoredTokens, Positions: usage.Prefill.Positions,
		Complete: usage.Prefill.Complete}, nil
}
