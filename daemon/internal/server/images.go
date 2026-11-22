package server

// generate_image and a chat's /image (daemon/phases/14-images.md).

import (
	"path/filepath"

	"github.com/ewtodd/son-of-anton/daemon/internal/config"
	"github.com/ewtodd/son-of-anton/daemon/internal/tools"
)

// imageGen is where the instance at home makes pictures, saving under
// <home>/cache/images. It is nil, with no error, when [images] names no
// model; an [images] whose provider cannot be resolved is nil and the error.
func imageGen(cfg *config.Config, home string) (*tools.ImageGen, error) {
	ep, ok, err := cfg.ImageEndpoint()
	if !ok || err != nil {
		return nil, err
	}
	return &tools.ImageGen{BaseURL: ep.BaseURL, APIKey: ep.APIKey, Model: ep.Model,
		Dir: filepath.Join(home, "cache", "images")}, nil
}

// ImageTool is generate_image for the instance at home, nil when imageGen is.
func ImageTool(cfg *config.Config, home string) (tools.Tool, error) {
	g, err := imageGen(cfg, home)
	if g == nil {
		return nil, err
	}
	return tools.GenerateImage(*g), nil
}
