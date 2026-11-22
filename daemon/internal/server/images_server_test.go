package server_test

// Phase 14 through the daemon: generate_image (daemon/phases/14-images.md),
// against internal/fakellm's /v1/images/generations and internal/signalfake.

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"image/jpeg"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ewtodd/son-of-anton/daemon/internal/cron"
	"github.com/ewtodd/son-of-anton/daemon/internal/fakellm"
	"github.com/ewtodd/son-of-anton/daemon/internal/signal"
	"github.com/ewtodd/son-of-anton/daemon/internal/signalfake"
)

const imagesConfig = "[images]\nmodel = \"test-image\"\n"

func offers(names []string, tool string) bool {
	for _, n := range names {
		if n == tool {
			return true
		}
	}
	return false
}

// toolText is the text of a tool call's result as the wire carries it: the
// content itself, or its text part when images ride beside it.
func toolText(t *testing.T, fake *fakellm.Server, callID string) map[string]any {
	t.Helper()
	var out map[string]any
	waitUntil(t, "the result of "+callID, func() bool {
		for i := 0; i < fake.Count(); i++ {
			for _, m := range rawWire(t, fake, i) {
				if str(m, "role") != "tool" || str(m, "tool_call_id") != callID {
					continue
				}
				text := str(m, "content")
				if parts, ok := m["content"].([]any); ok {
					for _, p := range parts {
						if pm, _ := p.(map[string]any); str(pm, "type") == "text" {
							text = str(pm, "text")
						}
					}
				}
				if json.Unmarshal([]byte(text), &out) == nil {
					return true
				}
			}
		}
		return false
	})
	return out
}

func TestWithoutImagesThereIsNoImageTool(t *testing.T) {
	for _, c := range []struct {
		name, config string
		want         bool
	}{
		{"no [images]", "", false},
		{"an unknown provider", "[images]\nmodel = \"test-image\"\nprovider = \"nowhere\"\n", false},
		{"[images] model", imagesConfig, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			fake := fakellm.New(t, fakellm.Turn{Content: "hello"})
			h := newHarness(t, fake, c.config)
			cl := h.dial()
			id := cl.create(t.TempDir())
			cl.attach(id, "driver")
			cl.send(id, "hi")
			cl.turn()
			if got := offers(toolNames(t, fake.Request(0)), "generate_image"); got != c.want {
				t.Fatalf("generate_image offered = %v; want %v (%v)", got, c.want, toolNames(t, fake.Request(0)))
			}
		})
	}
}

func TestAChatWithoutImagesHasNoImageTool(t *testing.T) {
	fake := fakellm.New(t, fakellm.Turn{When: asFiona, Content: "Hello."})
	r := newChatRig(t, fake, "")
	r.say("hi")
	r.reply(sigGroup, "Hello.")
	if offers(toolNames(t, fake.Request(0)), "generate_image") {
		t.Fatalf("fiona has generate_image without [images]: %v", toolNames(t, fake.Request(0)))
	}
}

func TestGenerateImageSavesThePicturesAndAttachesCopies(t *testing.T) {
	fake := fakellm.New(t,
		fakellm.Turn{ToolCalls: []fakellm.ToolCall{call("g1", "generate_image", `{"prompt":"a red fox","size":"2048x1024","n":2,"seed":42}`)}},
		fakellm.Turn{Content: "made them"},
	)
	h := newHarness(t, fake, imagesConfig)
	c := h.dial()
	id := c.create(t.TempDir())
	c.attach(id, "driver")
	c.send(id, "draw a fox")
	rows := toolRows(c.turn())
	if len(rows) != 1 {
		t.Fatalf("rows = %v", rows)
	}
	res := decodeRow(t, rows[0])
	if res["success"] != true || res["model"] != "test-image" || res["attached"] != true || res["sent_to_chat"] != nil {
		t.Fatalf("generate_image = %v", res)
	}
	calls := fake.ImageCalls()
	if len(calls) != 1 || calls[0].Body["model"] != "test-image" || calls[0].Header.Get("Authorization") != "Bearer s3cret" {
		t.Fatalf("the image request: %+v", calls)
	}
	images := res["images"].([]any)
	if len(images) != 2 {
		t.Fatalf("images = %v", images)
	}
	for i, raw := range images {
		path := str(raw.(map[string]any), "path")
		if filepath.Dir(path) != filepath.Join(h.home, "cache", "images", id) {
			t.Fatalf("picture %d saved at %q; want it under the session's directory", i, path)
		}
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		cfg, err := png.DecodeConfig(bytes.NewReader(data))
		if err != nil || cfg.Width != 2048 || cfg.Height != 1024 {
			t.Fatalf("picture %d on disk: %+v, %v", i, cfg, err)
		}
	}
	text, parts := toolRowParts(t, fake, 1)
	if len(parts) != 3 || !strings.Contains(text, "attached to this result") {
		t.Fatalf("the tool message = %q, %d parts", text, len(parts))
	}
	for _, p := range parts {
		if str(p, "type") != "image_url" {
			continue
		}
		raw := decodeDataURL(t, str(obj(p, "image_url"), "url"))
		cfg, err := jpeg.DecodeConfig(bytes.NewReader(raw))
		if err != nil || cfg.Width != 1024 || cfg.Height != 512 {
			t.Fatalf("the attached copy = %+v, %v; want a 1024x512 JPEG", cfg, err)
		}
	}
}

func TestFionaSendsThePictureToTheChat(t *testing.T) {
	fake := fakellm.New(t,
		fakellm.Turn{When: asFiona, ToolCalls: []fakellm.ToolCall{call("g1", "generate_image", `{"prompt":"a red fox"}`)}},
		fakellm.Turn{When: asFiona, Content: "Here it is."},
	)
	r := newChatRig(t, fake, imagesConfig)
	r.say("draw me a fox")
	r.reply(sigGroup, "Here it is.")
	if !offers(toolNames(t, fake.Request(0)), "generate_image") {
		t.Fatalf("fiona lacks generate_image: %v", toolNames(t, fake.Request(0)))
	}

	res := toolText(t, fake, "g1")
	images, _ := res["images"].([]any)
	if res["success"] != true || res["sent_to_chat"] != true || len(images) != 1 {
		t.Fatalf("generate_image in a chat = %v", res)
	}
	e := images[0].(map[string]any)
	name := str(e, "name")
	if name == "" || e["path"] != nil || e["size"] != "1024x1024" {
		t.Fatalf("a chat's picture = %v; want its name, no path", e)
	}
	saved, _ := filepath.Glob(filepath.Join(r.h.home, "cache", "images", "*", name))
	if len(saved) != 1 {
		t.Fatalf("%s saved %d times under cache/images", name, len(saved))
	}
	onDisk, err := os.ReadFile(saved[0])
	if err != nil {
		t.Fatal(err)
	}

	picAt, replyAt := -1, -1
	var pic string
	for i, m := range r.sig.Sends() {
		if len(m.Attachments) > 0 {
			if picAt >= 0 {
				t.Fatalf("more than one attachment sent: %+v", m)
			}
			picAt, pic = i, m.Attachments[0]
			if m.To != "group:"+sigGroup || m.Text != "" || len(m.Attachments) != 1 {
				t.Fatalf("the picture's message: to %s, text %q, %d attachments", m.To, m.Text, len(m.Attachments))
			}
		}
		if m.Text == "Here it is." {
			replyAt = i
		}
	}
	if picAt < 0 || picAt > replyAt {
		t.Fatalf("the picture (send %d) must come before fiona's word about it (send %d)", picAt, replyAt)
	}
	prefix := "data:image/png;filename=" + name + ";base64,"
	b64, ok := strings.CutPrefix(pic, prefix)
	if !ok {
		t.Fatalf("the attachment starts %.80q, want %q", pic, prefix)
	}
	data, err := base64.StdEncoding.DecodeString(b64)
	if err != nil || !bytes.Equal(data, onDisk) {
		t.Fatalf("the attachment is not the saved PNG: %v", err)
	}
	if cfg, err := png.DecodeConfig(bytes.NewReader(data)); err != nil || cfg.Width != 1024 || cfg.Height != 1024 {
		t.Fatalf("the attachment = %+v, %v", cfg, err)
	}
}

func TestTheImageServersErrorReachesTheModel(t *testing.T) {
	msg := "radiance/qwen-image-2.1-turbo is not loaded: ask the admin to switch to image (llm-mode)"
	fake := fakellm.New(t,
		fakellm.Turn{ToolCalls: []fakellm.ToolCall{call("g1", "generate_image", `{"prompt":"a red fox"}`)}},
		fakellm.Turn{Content: "the image server is off"},
	)
	fake.SetImageError(503, `{"error":{"message":"`+msg+`","type":"model_not_loaded"}}`)
	h := newHarness(t, fake, imagesConfig)
	c := h.dial()
	id := c.create(t.TempDir())
	c.attach(id, "driver")
	c.send(id, "draw a fox")
	rows := toolRows(c.turn())
	if len(rows) != 1 {
		t.Fatalf("rows = %v", rows)
	}
	if res := decodeRow(t, rows[0]); res["error"] != msg {
		t.Fatalf("generate_image = %v; want maitred's message verbatim", res)
	}
	if _, err := os.Stat(filepath.Join(h.home, "cache", "images")); !os.IsNotExist(err) {
		t.Fatalf("a failed request saved something: %v", err)
	}
}

// A local job makes pictures as a terminal session does; a Signal-bound job
// has no chat to send one to, so it has no generate_image.
func TestOnlyALocalJobHasTheImageTool(t *testing.T) {
	t.Setenv("SON_OF_ANTON_TIMEZONE", "UTC")
	fake := fakellm.New(t,
		fakellm.Turn{When: "the signal job", Content: "Signal done."},
		fakellm.Turn{When: "the local job", Content: "local done"},
	)
	r := newChatRig(t, fake, "cron = true\ncron_tick = 1\n\n"+imagesConfig)
	origin := map[string]any{"platform": "signal", "chat_id": "group:" + sigGroup, "chat_name": "The Group", "thread_id": nil, "user_id": sigAccount}
	writeJobs(t, r.h.home,
		cronJob("ccccccccccc1", "Pictures", "the signal job", map[string]any{"deliver": "origin", "origin": origin}),
		cronJob("ccccccccccc2", "Local", "the local job", nil),
	)
	done, _ := signal.Format(cron.Frame("Pictures", "ccccccccccc1", "Signal done."))
	r.reply(sigGroup, done)
	waitJob(t, r.h.home, "ccccccccccc2", "the local job to run", func(j map[string]any) bool { return j["last_status"] == "ok" })
	for i := 0; i < fake.Count(); i++ {
		b, _ := json.Marshal(fake.Request(i))
		has := offers(toolNames(t, fake.Request(i)), "generate_image")
		switch {
		case strings.Contains(string(b), "the signal job") && has:
			t.Fatal("a Signal-bound job has generate_image")
		case strings.Contains(string(b), "the local job") && !has:
			t.Fatalf("a local job lacks generate_image: %v", toolNames(t, fake.Request(i)))
		}
	}
}

// picturesSent waits for one message to the group carrying an attachment and
// returns the PNG it carries, decoded from its data URI.
func picturesSent(t *testing.T, r *chatRig) []byte {
	t.Helper()
	m := r.sig.WaitSend(t, "a picture", func(m signalfake.Sent) bool {
		return m.To == "group:"+sigGroup && len(m.Attachments) > 0
	})
	if len(m.Attachments) != 1 || m.Text != "" {
		t.Fatalf("the picture's message: text %q, %d attachments", m.Text, len(m.Attachments))
	}
	_, b64, ok := strings.Cut(m.Attachments[0], ";base64,")
	if !ok || !strings.HasPrefix(m.Attachments[0], "data:image/png;filename=") {
		t.Fatalf("the attachment starts %.80q", m.Attachments[0])
	}
	data, err := base64.StdEncoding.DecodeString(b64)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// /image sends the prompt to the images endpoint as typed, its first word as
// the size when it is one; no model reads it, and the picture comes back as
// an attachment and is saved under cache/images.
func TestImageCommandSendsThePromptAsTyped(t *testing.T) {
	for _, c := range []struct {
		name, text, prompt, size string
		w, h                     int
	}{
		{"with a size", "/image 1536x1024 Trump in the Oval Office, photorealistic",
			"Trump in the Oval Office, photorealistic", "1536x1024", 1536, 1024},
		{"without one", "/image   a red fox in the snow ", "a red fox in the snow", "1024x1024", 1024, 1024},
	} {
		t.Run(c.name, func(t *testing.T) {
			fake := fakellm.New(t)
			r := newChatRig(t, fake, imagesConfig)
			r.say(c.text)
			data := picturesSent(t, r)
			calls := fake.ImageCalls()
			if len(calls) != 1 {
				t.Fatalf("%d image requests", len(calls))
			}
			b := calls[0].Body
			if b["prompt"] != c.prompt || b["size"] != c.size || b["model"] != "test-image" || b["n"] != float64(1) {
				t.Fatalf("the image request = %v", b)
			}
			if cfg, err := png.DecodeConfig(bytes.NewReader(data)); err != nil || cfg.Width != c.w || cfg.Height != c.h {
				t.Fatalf("the picture = %+v, %v", cfg, err)
			}
			var saved []string
			_ = filepath.WalkDir(filepath.Join(r.h.home, "cache", "images"), func(p string, d os.DirEntry, err error) error {
				if err == nil && !d.IsDir() {
					saved = append(saved, p)
				}
				return nil
			})
			if len(saved) != 1 {
				t.Fatalf("saved %v", saved)
			}
			if onDisk, err := os.ReadFile(saved[0]); err != nil || !bytes.Equal(onDisk, data) {
				t.Fatalf("the attachment is not the saved PNG: %v", err)
			}
			r.quiet(0)
		})
	}
}

func TestImageCommandPassesTheServersRefusalOn(t *testing.T) {
	msg := "radiance/qwen-image-2.1-turbo is not loaded: ask the admin to switch to image (llm-mode)"
	fake := fakellm.New(t)
	fake.SetImageError(503, `{"error":{"message":"`+msg+`","type":"model_not_loaded"}}`)
	r := newChatRig(t, fake, imagesConfig)
	r.say("/image a red fox")
	r.reply(sigGroup, "No picture: "+msg)
	r.quiet(0)
}

func TestImageCommandWithoutAPromptOrImages(t *testing.T) {
	fake := fakellm.New(t)
	r := newChatRig(t, fake, imagesConfig)
	r.say("/image")
	r.replyLike(sigGroup, "Use /image [WIDTHxHEIGHT]")
	r.say("/image 1024x768")
	r.replyLike(sigGroup, "Use /image [WIDTHxHEIGHT]")
	r.say("/image 9000x10 a fox")
	r.replyLike(sigGroup, "No picture: size must be WIDTHxHEIGHT")
	if n := len(fake.ImageCalls()); n != 0 {
		t.Fatalf("%d image requests for prompts that make none", n)
	}
	r.quiet(0)

	off := fakellm.New(t)
	r2 := newChatRig(t, off, "")
	r2.say("/image a fox")
	r2.reply(sigGroup, "Pictures are not set up here: [images] names no model.")
	r2.quiet(0)
}
