package awl

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSemanticModelCacheRootUsesPlatformDefault(t *testing.T) {
	configHome := t.TempDir()
	cacheHome := t.TempDir()
	setSemanticModelUserDirectories(t, configHome, cacheHome)

	cacheRoot, err := os.UserCacheDir()
	if err != nil {
		t.Fatal(err)
	}
	got, err := semanticModelCacheRoot()
	want := filepath.Join(cacheRoot, "awl", "models")
	if err != nil || got != want {
		t.Fatalf("semantic model cache root=%q, want %q, err=%v", got, want, err)
	}
}

func TestSemanticModelCacheRootReadsGeneralUserConfig(t *testing.T) {
	configHome := t.TempDir()
	cacheHome := t.TempDir()
	customCache := filepath.Join(t.TempDir(), "models with spaces")
	setSemanticModelUserDirectories(t, configHome, cacheHome)

	userConfigHome, err := os.UserConfigDir()
	if err != nil {
		t.Fatal(err)
	}
	configPath := filepath.Join(userConfigHome, "awl", "config.yaml")
	if err := os.MkdirAll(filepath.Dir(configPath), 0o700); err != nil {
		t.Fatal(err)
	}
	content := "schema: 1\nmodels:\n  cacheDir: " + customCache + "\n"
	if err := os.WriteFile(configPath, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}

	got, err := semanticModelCacheRoot()
	if err != nil || got != customCache {
		t.Fatalf("semantic model cache root=%q, want %q, err=%v", got, customCache, err)
	}
}

func TestSemanticModelCacheRootRejectsRelativeUserSetting(t *testing.T) {
	configHome := t.TempDir()
	setSemanticModelUserDirectories(t, configHome, t.TempDir())
	userConfigHome, err := os.UserConfigDir()
	if err != nil {
		t.Fatal(err)
	}
	configPath := filepath.Join(userConfigHome, "awl", "config.yaml")
	if err := os.MkdirAll(filepath.Dir(configPath), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(configPath, []byte("schema: 1\nmodels:\n  cacheDir: relative/models\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	if _, err := semanticModelCacheRoot(); err == nil || coded(err).Code != "SEMANTIC_MODEL_UNAVAILABLE" {
		t.Fatalf("relative models.cacheDir was accepted: %v", err)
	}
}

func TestPinnedSemanticDownloadUsesConfiguredCacheRoot(t *testing.T) {
	configHome := t.TempDir()
	cacheHome := t.TempDir()
	customCache := filepath.Join(t.TempDir(), "configured models")
	setSemanticModelUserDirectories(t, configHome, cacheHome)

	userConfigHome, err := os.UserConfigDir()
	if err != nil {
		t.Fatal(err)
	}
	configPath := filepath.Join(userConfigHome, "awl", "config.yaml")
	if err := os.MkdirAll(filepath.Dir(configPath), 0o700); err != nil {
		t.Fatal(err)
	}
	content := "schema: 1\nmodels:\n  cacheDir: " + customCache + "\n"
	if err := os.WriteFile(configPath, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}

	payload := []byte("configured cache test")
	digest := sha256.Sum256(payload)
	revision := strings.Repeat("b", 40)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write(payload)
	}))
	defer server.Close()
	t.Setenv("HF_ENDPOINT", server.URL)
	t.Setenv("HF_HUB_OFFLINE", "0")

	got, err := downloadPinnedSemanticModel(context.Background(), "test/model", revision, []semanticModelArtifact{{
		Path: "weights.bin", SHA256: hex.EncodeToString(digest[:]),
	}})
	want := filepath.Join(customCache, "test", "model", revision)
	if err != nil || got != want {
		t.Fatalf("downloaded snapshot path=%q, want %q, err=%v", got, want, err)
	}
	if _, err := os.Stat(filepath.Join(want, "weights.bin")); err != nil {
		t.Fatalf("configured cache did not receive the model artifact: %v", err)
	}
}

func setSemanticModelUserDirectories(t *testing.T, configHome, cacheHome string) {
	t.Helper()
	t.Setenv("HOME", cacheHome)
	t.Setenv("XDG_CONFIG_HOME", configHome)
	t.Setenv("XDG_CACHE_HOME", cacheHome)
	t.Setenv("AppData", configHome)
	t.Setenv("LocalAppData", cacheHome)
}
