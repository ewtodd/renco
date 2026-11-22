package config_test

// Phase 14: [images] (daemon/phases/14-images.md).

import (
	"strings"
	"testing"
)

func TestImagesUnsetIsNotConfigured(t *testing.T) {
	cfg := load(t, home(t, sample, ""))
	if ep, ok, err := cfg.ImageEndpoint(); ok || err != nil || ep.Model != "" {
		t.Fatalf("ImageEndpoint() without [images] = %+v, %v, %v", ep, ok, err)
	}
	cfg = load(t, home(t, sample+"\n[images]\nmodel = \"  \"\n", ""))
	if _, ok, err := cfg.ImageEndpoint(); ok || err != nil {
		t.Fatalf("a blank model = %v, %v", ok, err)
	}
}

func TestImagesDefaultToTheModelProvider(t *testing.T) {
	t.Setenv("SOA_TEST_KEY", "")
	cfg := load(t, home(t, sample+"\n[images]\nmodel = \"radiance/qwen-image-2.1-turbo\"\n", "SOA_TEST_KEY=from-dotenv\n"))
	ep, ok, err := cfg.ImageEndpoint()
	if !ok || err != nil {
		t.Fatalf("ImageEndpoint() = %v, %v", ok, err)
	}
	if ep.BaseURL != "http://maitred.test/v1" || ep.Model != "radiance/qwen-image-2.1-turbo" || ep.APIKey != "from-dotenv" {
		t.Fatalf("ImageEndpoint() = %+v", ep)
	}
}

func TestImagesNameTheirProvider(t *testing.T) {
	t.Setenv("IMG_KEY", "from-env")
	extra := "\n[custom_providers.pictures]\nbase_url = \"http://pictures.test/v1/\"\nkey_env = \"IMG_KEY\"\n\n" +
		"[images]\nmodel = \"turbo\"\nprovider = \"pictures\"\n"
	ep, ok, err := load(t, home(t, sample+extra, "")).ImageEndpoint()
	if !ok || err != nil || ep.BaseURL != "http://pictures.test/v1" || ep.APIKey != "from-env" || ep.Model != "turbo" {
		t.Fatalf("ImageEndpoint() = %+v, %v, %v", ep, ok, err)
	}
}

func TestImagesWithAnUnknownProviderIsAnError(t *testing.T) {
	cfg := load(t, home(t, sample+"\n[images]\nmodel = \"turbo\"\nprovider = \"nowhere\"\n", ""))
	_, ok, err := cfg.ImageEndpoint()
	if ok || err == nil || !strings.Contains(err.Error(), `"nowhere"`) || !strings.Contains(err.Error(), "[custom_providers.nowhere]") {
		t.Fatalf("an unknown provider = %v, %v", ok, err)
	}
}
