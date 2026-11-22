package server

// generate_image (daemon/phases/14-images.md).

import (
	"path/filepath"

	"github.com/ewtodd/son-of-anton/daemon/internal/config"
	"github.com/ewtodd/son-of-anton/daemon/internal/tools"
)

// ImageTool is generate_image for the instance at home, saving under
// <home>/cache/images. It is nil, with no error, when [images] names no
// model; an [images] whose provider cannot be resolved is nil and the error.
func ImageTool(cfg *config.Config, home string) (tools.Tool, error) {
	ep, ok, err := cfg.ImageEndpoint()
	if !ok || err != nil {
		return nil, err
	}
	return tools.GenerateImage(tools.ImageGen{BaseURL: ep.BaseURL, APIKey: ep.APIKey, Model: ep.Model,
		Dir: filepath.Join(home, "cache", "images")}), nil
}
