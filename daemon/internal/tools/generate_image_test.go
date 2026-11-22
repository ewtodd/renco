package tools_test

// Phase 14: generate_image (daemon/phases/14-images.md), against
// internal/fakellm's /v1/images/generations.

import (
	"bytes"
	"context"
	"errors"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ewtodd/son-of-anton/daemon/internal/fakellm"
	"github.com/ewtodd/son-of-anton/daemon/internal/tools"
)

// imageFixture is a session whose only tool is generate_image on fake, saving
// under a temp directory.
func imageFixture(t *testing.T, fake *fakellm.Server) (*fixture, string) {
	t.Helper()
	f := setup(t, nil)
	dir := filepath.Join(t.TempDir(), "cache", "images")
	f.reg = tools.NewRegistry(tools.GenerateImage(tools.ImageGen{BaseURL: fake.URL, APIKey: "k3y", Model: "pics", Dir: dir}))
	f.env.SessionID = "sess1"
	return f, dir
}

func TestGenerateImageRefusesBadArgumentsWithoutAsking(t *testing.T) {
	fake := fakellm.New(t)
	f, dir := imageFixture(t, fake)
	for _, args := range []map[string]any{
		{"prompt": ""},
		{"prompt": "   "},
		{"size": "1024x1024"},
		{"prompt": "a fox", "size": "big"},
		{"prompt": "a fox", "size": "1024"},
		{"prompt": "a fox", "size": "auto"},
		{"prompt": "a fox", "size": "100x100"},
		{"prompt": "a fox", "size": "5000x5000"},
		{"prompt": "a fox", "size": "1024x0"},
		{"prompt": "a fox", "n": 0},
		{"prompt": "a fox", "n": 5},
		{"prompt": "a fox", "n": "two"},
	} {
		res := f.call(t, "generate_image", args)
		if e, _ := res["error"].(string); e == "" || res["success"] == true {
			t.Errorf("%v = %v; want an error", args, res)
		}
	}
	if res := f.call(t, "generate_image", map[string]any{"prompt": "a fox", "size": "5000x5000"}); !strings.Contains(res["error"].(string), "256 to 2048 a side") {
		t.Errorf("a size out of range says the range: %v", res)
	}
	if res := f.call(t, "generate_image", map[string]any{"prompt": "a fox", "n": 9}); res["error"] != "n must be 1 to 4; got 9" {
		t.Errorf("n out of range = %v", res)
	}
	if n := len(fake.ImageCalls()); n != 0 {
		t.Fatalf("%d image requests for refused calls", n)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("refused calls made %s: %v", dir, err)
	}
}

func TestGenerateImageAsksTheServerAndSavesPNGs(t *testing.T) {
	fake := fakellm.New(t)
	f, dir := imageFixture(t, fake)
	res := f.call(t, "generate_image", map[string]any{"prompt": "  a red fox in snow ", "size": "512x256", "n": 2, "seed": 42})
	if res["success"] != true || res["model"] != "pics" || res["sent_to_chat"] != nil || res["attached"] != nil {
		t.Fatalf("result = %v", res)
	}
	calls := fake.ImageCalls()
	if len(calls) != 1 {
		t.Fatalf("image requests = %d", len(calls))
	}
	body := calls[0].Body
	if body["model"] != "pics" || body["prompt"] != "a red fox in snow" || body["size"] != "512x256" ||
		body["n"] != float64(2) || body["seed"] != float64(42) || body["output_format"] != "png" {
		t.Fatalf("request body = %v", body)
	}
	if _, ok := body["response_format"]; ok {
		t.Fatalf("response_format was sent: %v", body)
	}
	if got := calls[0].Header.Get("Authorization"); got != "Bearer k3y" {
		t.Fatalf("Authorization = %q", got)
	}
	images, _ := res["images"].([]any)
	if len(images) != 2 {
		t.Fatalf("images = %v", res["images"])
	}
	for i, raw := range images {
		e := raw.(map[string]any)
		path, _ := e["path"].(string)
		if filepath.Dir(path) != filepath.Join(dir, "sess1") || !strings.HasSuffix(path, ".png") || e["name"] != nil {
			t.Fatalf("picture %d's path = %q (%v)", i, path, e)
		}
		if e["size"] != "512x256" || e["seed"] != float64(42+i) || e["revised_prompt"] != nil {
			t.Fatalf("picture %d = %v", i, e)
		}
		fi, err := os.Stat(path)
		if err != nil || fi.Mode().Perm() != 0o600 {
			t.Fatalf("picture %d on disk: %v %v", i, fi, err)
		}
		data, _ := os.ReadFile(path)
		cfg, err := png.DecodeConfig(bytes.NewReader(data))
		if err != nil || cfg.Width != 512 || cfg.Height != 256 {
			t.Fatalf("picture %d is not a 512x256 PNG: %+v %v", i, cfg, err)
		}
	}
	if images[0].(map[string]any)["path"] == images[1].(map[string]any)["path"] {
		t.Fatal("two pictures, one file")
	}

	res = f.call(t, "generate_image", map[string]any{"prompt": "a fox"})
	body = fake.ImageCalls()[1].Body
	if res["success"] != true || body["size"] != "1024x1024" || body["n"] != float64(1) {
		t.Fatalf("the defaults: %v, sent %v", res, body)
	}
	if _, ok := body["seed"]; ok {
		t.Fatalf("a seed was sent unasked: %v", body)
	}
}

func TestGenerateImagePassesTheServersErrorThrough(t *testing.T) {
	notLoaded := "radiance/qwen-image-2.1-turbo is not loaded: ask the admin to switch to image (llm-mode)"
	for _, c := range []struct {
		status     int
		body, want string
	}{
		{503, `{"error":{"message":"` + notLoaded + `","type":"model_not_loaded"}}`, notLoaded},
		{429, `{"error":"the image server is busy"}`, "the image server is busy"},
		{422, `{"detail":"prompt is too long"}`, "prompt is too long"},
		{500, "oops", "the image server answered HTTP 500: oops"},
		{502, "", "the image server answered HTTP 502"},
	} {
		fake := fakellm.New(t)
		fake.SetImageError(c.status, c.body)
		f, dir := imageFixture(t, fake)
		res := f.call(t, "generate_image", map[string]any{"prompt": "a fox"})
		if res["error"] != c.want || res["success"] == true {
			t.Errorf("HTTP %d %s = %v; want the error %q", c.status, c.body, res, c.want)
		}
		if len(fake.ImageCalls()) != 1 {
			t.Errorf("HTTP %d was asked %d times; once is the rule", c.status, len(fake.ImageCalls()))
		}
		if _, err := os.Stat(dir); !os.IsNotExist(err) {
			t.Errorf("a failed request saved something: %v", err)
		}
	}
}

func TestGenerateImageSavesAnotherFormatAsPNG(t *testing.T) {
	fake := fakellm.New(t)
	fake.SetImageFormat("jpeg")
	f, _ := imageFixture(t, fake)
	res := f.call(t, "generate_image", map[string]any{"prompt": "a fox", "size": "256x256"})
	images, _ := res["images"].([]any)
	if len(images) != 1 {
		t.Fatalf("result = %v", res)
	}
	data, err := os.ReadFile(images[0].(map[string]any)["path"].(string))
	if err != nil || tools.SniffImage(data) != "image/png" {
		t.Fatalf("a JPEG answer saved as %q: %v", tools.SniffImage(data), err)
	}
}

func TestGenerateImageSendsEachPictureToTheChat(t *testing.T) {
	fake := fakellm.New(t)
	f, dir := imageFixture(t, fake)
	type sent struct {
		text, name, mime string
		data             []byte
	}
	var got []sent
	f.env.SendFile = func(_ context.Context, text, name, mime string, data []byte) error {
		got = append(got, sent{text, name, mime, data})
		return nil
	}
	res := f.call(t, "generate_image", map[string]any{"prompt": "a fox", "size": "256x256", "n": 2})
	if res["success"] != true || res["sent_to_chat"] != true || !strings.Contains(str(res, "note"), "already in the chat") {
		t.Fatalf("result = %v", res)
	}
	images, _ := res["images"].([]any)
	if len(images) != 2 || len(got) != 2 {
		t.Fatalf("%d pictures, %d sent", len(images), len(got))
	}
	for i, raw := range images {
		e := raw.(map[string]any)
		name, _ := e["name"].(string)
		if e["path"] != nil || name == "" {
			t.Fatalf("a chat's picture %d = %v; want its name and no path", i, e)
		}
		s := got[i]
		saved, err := os.ReadFile(filepath.Join(dir, "sess1", name))
		if err != nil || s.name != name || s.mime != "image/png" || s.text != "" || !bytes.Equal(s.data, saved) {
			t.Fatalf("send %d = %q %q %q (%d bytes); saved %d bytes, %v", i, s.text, s.name, s.mime, len(s.data), len(saved), err)
		}
	}

	f.env.SendFile = func(context.Context, string, string, string, []byte) error { return errors.New("signal is down") }
	res = f.call(t, "generate_image", map[string]any{"prompt": "a fox", "size": "256x256"})
	if e := str(res, "error"); !strings.Contains(e, "0 of 1 sent") || !strings.Contains(e, "signal is down") {
		t.Fatalf("a failed send = %v", res)
	}
}

func TestGenerateImageSaysWhenTheServerCannotBeReached(t *testing.T) {
	f := setup(t, nil)
	f.reg = tools.NewRegistry(tools.GenerateImage(tools.ImageGen{BaseURL: "http://127.0.0.1:1/v1", Model: "pics", Dir: t.TempDir()}))
	res := f.call(t, "generate_image", map[string]any{"prompt": "a fox"})
	if !strings.HasPrefix(str(res, "error"), "the image server could not be reached: ") {
		t.Fatalf("an unreachable server = %v", res)
	}
}
