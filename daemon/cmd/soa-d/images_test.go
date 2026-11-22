package main

// Phase 14: generate_image in soa-d oneshot and query (-z and -q)
// (daemon/phases/14-images.md).

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ewtodd/son-of-anton/daemon/internal/fakellm"
)

func withImages(t *testing.T, home, table string) {
	t.Helper()
	p := filepath.Join(home, "config.toml")
	cfg, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, append(cfg, "\n"+table...), 0o600); err != nil {
		t.Fatal(err)
	}
}

func offersTool(fake *fakellm.Server, i int, name string) bool {
	list, _ := fake.Request(i)["tools"].([]any)
	for _, raw := range list {
		fn, _ := raw.(map[string]any)["function"].(map[string]any)
		if fn["name"] == name {
			return true
		}
	}
	return false
}

func TestOneshotMakesPicturesWhenImagesAreConfigured(t *testing.T) {
	fake := fakellm.New(t,
		fakellm.Turn{ToolCalls: []fakellm.ToolCall{{ID: "g1", Name: "generate_image", Arguments: `{"prompt":"a fox","size":"256x256"}`}}},
		fakellm.Turn{Content: "made it"},
	)
	home := testHome(t, fake)
	withImages(t, home, "[images]\nmodel = \"test-image\"\n")
	code, out, errOut := runIn(t, "oneshot", "--home", home, "draw a fox")
	if code != 0 || out != "made it\n" {
		t.Fatalf("exit %d, stdout %q, stderr %q", code, out, errOut)
	}
	if !offersTool(fake, 0, "generate_image") || len(fake.ImageCalls()) != 1 {
		t.Fatalf("generate_image offered %v, %d image requests", offersTool(fake, 0, "generate_image"), len(fake.ImageCalls()))
	}
	saved, _ := filepath.Glob(filepath.Join(home, "cache", "images", "*", "*.png"))
	if len(saved) != 1 {
		t.Fatalf("saved = %v; want one PNG under the session's directory", saved)
	}
}

func TestOneshotWithABrokenImagesProviderSaysSoAndRuns(t *testing.T) {
	fake := fakellm.New(t, fakellm.Turn{Content: "ok"})
	home := testHome(t, fake)
	withImages(t, home, "[images]\nmodel = \"test-image\"\nprovider = \"nowhere\"\n")
	code, out, errOut := runIn(t, "oneshot", "--home", home, "hi")
	if code != 0 || out != "ok\n" || !strings.Contains(errOut, `[images] provider "nowhere" is not configured`) ||
		!strings.Contains(errOut, "generate_image is off") {
		t.Fatalf("exit %d, stdout %q, stderr %q", code, out, errOut)
	}
	if offersTool(fake, 0, "generate_image") {
		t.Fatal("generate_image offered with a provider that is not configured")
	}
}
