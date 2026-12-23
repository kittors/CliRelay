package config

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCodexImageFilesDefaultsAndNil(t *testing.T) {
	var nilCfg *Config
	if nilCfg.CodexImageFilesEnabledForKey("sk-any") {
		t.Fatal("nil config must be disabled")
	}
	if nilCfg.CodexImageFilesMinBytes() != 32<<10 {
		t.Fatalf("nil config min bytes = %d, want %d", nilCfg.CodexImageFilesMinBytes(), 32<<10)
	}
	if nilCfg.CodexImageFilesMaxUploadsPerHour() != 60 {
		t.Fatalf("nil config max uploads = %d, want 60", nilCfg.CodexImageFilesMaxUploadsPerHour())
	}

	empty := &Config{}
	if empty.CodexImageFilesEnabledForKey("sk-any") {
		t.Fatal("zero config must default to disabled")
	}
	if empty.CodexImageFilesMinBytes() != 32<<10 {
		t.Fatalf("default min bytes = %d, want %d", empty.CodexImageFilesMinBytes(), 32<<10)
	}
	if empty.CodexImageFilesMaxUploadsPerHour() != 60 {
		t.Fatalf("default max uploads = %d, want 60", empty.CodexImageFilesMaxUploadsPerHour())
	}

	nonPositive := &Config{CodexImageFiles: CodexImageFilesConfig{MinImageKB: -5, MaxUploadsPerHour: -1}}
	if nonPositive.CodexImageFilesMinBytes() != 32<<10 || nonPositive.CodexImageFilesMaxUploadsPerHour() != 60 {
		t.Fatalf("non-positive overrides must fall back to defaults: min=%d max=%d", nonPositive.CodexImageFilesMinBytes(), nonPositive.CodexImageFilesMaxUploadsPerHour())
	}

	custom := &Config{CodexImageFiles: CodexImageFilesConfig{MinImageKB: 64, MaxUploadsPerHour: 120}}
	if custom.CodexImageFilesMinBytes() != 64<<10 || custom.CodexImageFilesMaxUploadsPerHour() != 120 {
		t.Fatalf("custom values: min=%d max=%d", custom.CodexImageFilesMinBytes(), custom.CodexImageFilesMaxUploadsPerHour())
	}
}

func TestCodexImageFilesEnabledForKey(t *testing.T) {
	sum := sha256.Sum256([]byte("sk-hashed"))
	hashEntry := "sha256:" + strings.ToUpper(hex.EncodeToString(sum[:]))
	cfg := &Config{
		CodexImageFiles: CodexImageFilesConfig{
			Enabled:   true,
			AllowKeys: []string{"", "   ", hashEntry, "sk-plain"},
		},
	}
	for key, want := range map[string]bool{
		"sk-hashed":   true,
		" sk-hashed ": true,
		"sk-plain":    true,
		"sk-other":    false,
		"":            false,
	} {
		if got := cfg.CodexImageFilesEnabledForKey(key); got != want {
			t.Fatalf("EnabledForKey(%q) = %t, want %t", key, got, want)
		}
	}

	cfg.CodexImageFiles.Enabled = false
	if cfg.CodexImageFilesEnabledForKey("sk-plain") {
		t.Fatal("disabled config must reject allowed keys")
	}

	allKeys := &Config{CodexImageFiles: CodexImageFilesConfig{Enabled: true}}
	if !allKeys.CodexImageFilesEnabledForKey("anything") || !allKeys.CodexImageFilesEnabledForKey("") {
		t.Fatal("enabled config with empty allow-keys must allow every key")
	}
}

func TestCodexImageFilesSurvivesYAMLSave(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	yaml := "# operator config\ncodex-image-files:\n  enabled: true\n  allow-keys:\n    - sha256:abc\n  min-image-kb: 48\n  max-uploads-per-hour: 90\n"
	if err := os.WriteFile(path, []byte(yaml), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := SaveConfigPreserveComments(path, cfg); err != nil {
		t.Fatal(err)
	}
	restored, err := LoadConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	got := restored.CodexImageFiles
	if !got.Enabled || len(got.AllowKeys) != 1 || got.AllowKeys[0] != "sha256:abc" ||
		got.MinImageKB != 48 || got.MaxUploadsPerHour != 90 {
		t.Fatalf("after save and reload: %+v", got)
	}

	unset := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(unset, []byte("port: 8317\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err = LoadConfig(unset)
	if err != nil {
		t.Fatal(err)
	}
	if err := SaveConfigPreserveComments(unset, cfg); err != nil {
		t.Fatal(err)
	}
	saved, err := os.ReadFile(unset)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(saved), "codex-image-files") {
		t.Fatalf("an unset block was written back:\n%s", saved)
	}
}
