package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// streaming.idle-timeout-seconds distinguishes "not configured" (take
// DefaultStreamingIdleTimeout, 10 minutes) from an explicit 0 (disabled).
func TestStreamingIdleTimeoutKeepsUnsetApartFromZero(t *testing.T) {
	cases := []struct {
		name        string
		yaml        string
		want        *int
		wantTimeout time.Duration
		wantWritten string
		wantJSON    string
	}{
		{"unset", "port: 8317\nstreaming:\n  keepalive-seconds: 20\n", nil, DefaultStreamingIdleTimeout, "", ""},
		{"explicit zero", "port: 8317\nstreaming:\n  idle-timeout-seconds: 0\n", new(0), 0, "idle-timeout-seconds: 0", `"idle-timeout-seconds":0`},
		{"explicit value", "port: 8317\nstreaming:\n  idle-timeout-seconds: 30\n", new(30), 30 * time.Second, "idle-timeout-seconds: 30", `"idle-timeout-seconds":30`},
		{"negative disables", "port: 8317\nstreaming:\n  idle-timeout-seconds: -5\n", new(-5), 0, "idle-timeout-seconds: -5", `"idle-timeout-seconds":-5`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "config.yaml")
			if err := os.WriteFile(path, []byte(tc.yaml), 0o600); err != nil {
				t.Fatal(err)
			}
			cfg, err := LoadConfig(path)
			if err != nil {
				t.Fatal(err)
			}
			assertOptionalInt(t, "after load", cfg.Streaming.IdleTimeoutSeconds, tc.want)
			if got := cfg.Streaming.IdleTimeout(); got != tc.wantTimeout {
				t.Fatalf("IdleTimeout() = %v, want %v", got, tc.wantTimeout)
			}

			encoded, err := json.Marshal(cfg.Streaming)
			if err != nil {
				t.Fatal(err)
			}
			if tc.wantJSON == "" && strings.Contains(string(encoded), "idle-timeout-seconds") {
				t.Fatalf("management JSON reports an unset value: %s", encoded)
			}
			if tc.wantJSON != "" && !strings.Contains(string(encoded), tc.wantJSON) {
				t.Fatalf("management JSON %s lost %s", encoded, tc.wantJSON)
			}

			if err := SaveConfigPreserveComments(path, cfg); err != nil {
				t.Fatal(err)
			}
			saved, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if tc.wantWritten == "" && strings.Contains(string(saved), "idle-timeout-seconds") {
				t.Fatalf("an unset key was written back:\n%s", saved)
			}
			if tc.wantWritten != "" && !strings.Contains(string(saved), tc.wantWritten) {
				t.Fatalf("saved file lost %q:\n%s", tc.wantWritten, saved)
			}
			restored, err := LoadConfig(path)
			if err != nil {
				t.Fatal(err)
			}
			assertOptionalInt(t, "after save and reload", restored.Streaming.IdleTimeoutSeconds, tc.want)
			if got := restored.Streaming.IdleTimeout(); got != tc.wantTimeout {
				t.Fatalf("restored IdleTimeout() = %v, want %v", got, tc.wantTimeout)
			}

			var decoded StreamingConfig
			if err := json.Unmarshal(encoded, &decoded); err != nil {
				t.Fatal(err)
			}
			assertOptionalInt(t, "after a JSON round trip", decoded.IdleTimeoutSeconds, tc.want)
		})
	}
}
