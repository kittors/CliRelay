package diff

import (
	"slices"
	"strings"
	"testing"

	"github.com/router-for-me/CLIProxyAPI/v6/internal/config"
)

func TestBuildConfigChangeDetailsReportsCodexImageFiles(t *testing.T) {
	oldCfg := &config.Config{
		CodexImageFiles: config.CodexImageFilesConfig{
			AllowKeys: []string{"sk-secret-old"},
		},
	}
	newCfg := &config.Config{
		CodexImageFiles: config.CodexImageFilesConfig{
			Enabled:           true,
			AllowKeys:         []string{"sk-secret-1", "sha256:deadbeef"},
			MinImageKB:        64,
			MaxUploadsPerHour: 120,
		},
	}

	details := BuildConfigChangeDetails(oldCfg, newCfg)
	for _, want := range []string{
		"codex-image-files.enabled: false -> true",
		"codex-image-files.allow-keys: 1 -> 2 entries",
		"codex-image-files.min-image-kb: 32 -> 64",
		"codex-image-files.max-uploads-per-hour: 60 -> 120",
	} {
		if !slices.Contains(details, want) {
			t.Fatalf("details %v do not contain %q", details, want)
		}
	}
	joined := strings.Join(details, "\n")
	for _, secret := range []string{"sk-secret-old", "sk-secret-1", "deadbeef"} {
		if strings.Contains(joined, secret) {
			t.Fatalf("details leaked allow-keys entry %q:\n%s", secret, joined)
		}
	}

	// Effective defaults (0) match explicit defaults and emit no diff entries.
	defaultA := &config.Config{}
	defaultB := &config.Config{
		CodexImageFiles: config.CodexImageFilesConfig{
			MinImageKB:        32,
			MaxUploadsPerHour: 60,
		},
	}
	for _, detail := range BuildConfigChangeDetails(defaultA, defaultB) {
		if strings.Contains(detail, "codex-image-files") {
			t.Fatalf("unexpected diff entry for equivalent defaults: %q", detail)
		}
	}
}
