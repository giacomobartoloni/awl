package awl

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

func semanticModelCacheRoot() (string, error) {
	configHome, err := os.UserConfigDir()
	if err != nil {
		return "", fail("SEMANTIC_MODEL_UNAVAILABLE", fmt.Sprintf("resolve the AWL user configuration directory: %v", err))
	}
	configPath := filepath.Join(configHome, "awl", "config.yaml")
	config, err := configRead(configPath, map[string]bool{
		"models":          true,
		"models.cacheDir": true,
		"schema":          true,
	})
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return "", fail("SEMANTIC_MODEL_UNAVAILABLE", fmt.Sprintf("read AWL user configuration %q: %v", configPath, err))
	}
	if err == nil {
		if cacheRoot := config["models.cacheDir"]; cacheRoot != "" {
			if !filepath.IsAbs(cacheRoot) || filepath.Clean(cacheRoot) != cacheRoot {
				return "", fail("SEMANTIC_MODEL_UNAVAILABLE", "AWL user setting models.cacheDir must be a clean absolute path")
			}
			return cacheRoot, nil
		}
	}

	cacheHome, err := os.UserCacheDir()
	if err != nil {
		return "", fail("SEMANTIC_MODEL_UNAVAILABLE", fmt.Sprintf("resolve the user cache directory: %v", err))
	}
	return filepath.Join(cacheHome, "awl", "models"), nil
}
