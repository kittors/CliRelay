package updateflow

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"clirelay.local/updater/protocol"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/config"
)

func TestBuildUpdateCheckWarnsOnPanelRepositoryMismatch(t *testing.T) {
	panelDir := t.TempDir()
	t.Setenv("MANAGEMENT_PANEL_DIR", panelDir)
	t.Setenv(UpdaterTokenEnv, "")
	metadata := `{"commit":"ccb42fd","repository":"https://github.com/kittors/codeProxy"}`
	if err := os.WriteFile(filepath.Join(panelDir, "panel-meta.json"), []byte(metadata), 0o644); err != nil {
		t.Fatalf("write panel metadata: %v", err)
	}

	const legacyRepo = "router-for-me/Cli-Proxy-API-Management-Center"
	cfg := &config.Config{}
	cfg.AutoUpdate.Enabled = true
	cfg.AutoUpdate.Channel = "main"
	cfg.RemoteManagement.PanelGitHubRepository = "https://github.com/" + legacyRepo
	service := New(cfg, Dependencies{
		CurrentCommit: "aff5245",
		FetchBranchCommit: func(_ context.Context, _ *http.Client, repo, channel string) (BranchCommitInfo, error) {
			if repo == legacyRepo {
				return BranchCommitInfo{SHA: "98adea3"}, nil
			}
			return BranchCommitInfo{SHA: "aff5245"}, nil
		},
		FetchLatestReleaseInfo: func(context.Context, *http.Client, string) (ReleaseInfo, error) {
			return ReleaseInfo{}, nil
		},
		FetchSuccessfulWorkflowRun: func(context.Context, *http.Client, string, string, string) (WorkflowRunInfo, error) {
			return WorkflowRunInfo{HeadSHA: "aff5245"}, nil
		},
	})

	resp, err := service.BuildUpdateCheck(context.Background())
	if err != nil {
		t.Fatalf("BuildUpdateCheck() error = %v", err)
	}
	if resp.UpdateAvailable {
		t.Fatal("unexpected Docker update for a commit from a different panel repository")
	}
	if !strings.Contains(resp.Message, "kittors/codeProxy") || !strings.Contains(resp.Message, legacyRepo) {
		t.Fatalf("Message = %q, want both panel repositories", resp.Message)
	}
}

// The published image is built with FRONTEND_REPOSITORY=https://github.com/kittors/codeProxy.git
// and records that value verbatim, so the default configuration already spells the same
// repository two ways. Every spelling here must keep the panel comparison running.
func TestBuildUpdateCheckComparesPanelCommitForSameRepository(t *testing.T) {
	tests := []struct {
		name       string
		repository string
		configured string
	}{
		{"published image metadata", "https://github.com/kittors/codeProxy.git", config.DefaultPanelGitHubRepository},
		{"configured clone URL", "https://github.com/kittors/codeProxy", "https://github.com/kittors/codeProxy.git"},
		{"ssh checkout", "git@github.com:kittors/codeProxy.git", config.DefaultPanelGitHubRepository},
		{"different case", "https://github.com/Kittors/codeproxy.git", config.DefaultPanelGitHubRepository},
		{"trailing slash", "https://github.com/kittors/codeProxy.git/", config.DefaultPanelGitHubRepository},
		{"repository not recorded", "", config.DefaultPanelGitHubRepository},
		{"repository not recognizable", "codeProxy", config.DefaultPanelGitHubRepository},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			service := newPanelSourceTestService(t, tt.repository, tt.configured, "aff5245")

			resp, err := service.BuildUpdateCheck(context.Background())
			if err != nil {
				t.Fatalf("BuildUpdateCheck() error = %v", err)
			}
			if !resp.UpdateAvailable {
				t.Fatalf("UpdateAvailable = false (message %q), want the newer panel commit to be offered", resp.Message)
			}
			if resp.LatestUICommit != "98adea3" {
				t.Fatalf("LatestUICommit = %q, want the panel source head", resp.LatestUICommit)
			}
			if resp.Message != "" {
				t.Fatalf("Message = %q, want none", resp.Message)
			}
		})
	}
}

// A backend update is still offered on a mismatch, and what it hands the updater as the
// UI target must not come from the other repository: the run reports that target back to
// the panel once it completes.
func TestBuildUpdateCheckKeepsUITargetOnPanelRepositoryMismatch(t *testing.T) {
	service := newPanelSourceTestService(t,
		"https://github.com/kittors/codeProxy.git",
		"https://github.com/router-for-me/Cli-Proxy-API-Management-Center",
		"0000000",
	)

	resp, err := service.BuildUpdateCheck(context.Background())
	if err != nil {
		t.Fatalf("BuildUpdateCheck() error = %v", err)
	}
	if !resp.UpdateAvailable || resp.LatestCommit != "aff5245" {
		t.Fatalf("UpdateAvailable = %v, LatestCommit = %q, want the backend update", resp.UpdateAvailable, resp.LatestCommit)
	}
	if resp.LatestUIVersion != resp.CurrentUIVersion || resp.LatestUICommit != "ccb42fd" || resp.LatestUICommitURL != "" {
		t.Fatalf("UI target = %q %q %q, want the running panel", resp.LatestUIVersion, resp.LatestUICommit, resp.LatestUICommitURL)
	}
	if !strings.Contains(resp.Message, "https://github.com/kittors/codeProxy ") {
		t.Fatalf("Message = %q, want the repository URL to put in the config", resp.Message)
	}
}

// newPanelSourceTestService runs panel commit ccb42fd built from repository. Every panel
// source has 98adea3 at its head and the backend has aff5245.
func newPanelSourceTestService(t *testing.T, repository, configured, currentCommit string) *Service {
	t.Helper()
	panelDir := t.TempDir()
	t.Setenv("MANAGEMENT_PANEL_DIR", panelDir)
	t.Setenv(UpdaterTokenEnv, "")
	metadata, err := json.Marshal(map[string]string{"commit": "ccb42fd", "repository": repository})
	if err != nil {
		t.Fatalf("marshal panel metadata: %v", err)
	}
	if err := os.WriteFile(filepath.Join(panelDir, "panel-meta.json"), metadata, 0o644); err != nil {
		t.Fatalf("write panel metadata: %v", err)
	}

	cfg := &config.Config{}
	cfg.AutoUpdate.Enabled = true
	cfg.AutoUpdate.Channel = "main"
	cfg.RemoteManagement.PanelGitHubRepository = configured
	return New(cfg, Dependencies{
		CurrentCommit: currentCommit,
		FetchBranchCommit: func(_ context.Context, _ *http.Client, repo, _ string) (BranchCommitInfo, error) {
			if repo == "kittors/CliRelay" {
				return BranchCommitInfo{SHA: "aff5245"}, nil
			}
			return BranchCommitInfo{SHA: "98adea3", HTMLURL: "https://github.com/" + repo + "/commit/98adea3"}, nil
		},
		FetchLatestReleaseInfo: func(context.Context, *http.Client, string) (ReleaseInfo, error) {
			return ReleaseInfo{}, nil
		},
		FetchSuccessfulWorkflowRun: func(context.Context, *http.Client, string, string, string) (WorkflowRunInfo, error) {
			return WorkflowRunInfo{HeadSHA: "aff5245"}, nil
		},
	})
}

func TestTriggerUpdateForwardsVersionAndReleaseMetadata(t *testing.T) {
	updater := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/update" {
			t.Fatalf("path = %q, want /v1/update", r.URL.Path)
		}
		if got := r.Header.Get("Authorization"); got != "Bearer test-token" {
			t.Fatalf("Authorization = %q, want Bearer test-token", got)
		}
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Fatalf("read request: %v", err)
		}
		// Decoded as a flat map on purpose: this is exactly what an updater sidecar
		// that predates plans sees, so the assertion doubles as a guarantee that the
		// legacy fields survive alongside the nested plan.
		var flat map[string]any
		if err := json.NewDecoder(bytes.NewReader(body)).Decode(&flat); err != nil {
			t.Fatalf("decode request: %v", err)
		}
		for key, want := range map[string]string{
			"current_version":      "main-old",
			"version":              "main-new",
			"commit_url":           "https://example.com/backend",
			"ui_commit_url":        "https://example.com/ui",
			"release_name":         "CliRelay v0.5.0",
			"release_tag":          "v0.5.0",
			"release_notes":        "latest changes",
			"release_published_at": "2026-07-10T07:30:00Z",
		} {
			if got, _ := flat[key].(string); got != want {
				t.Fatalf("payload[%q] = %q, want %q", key, got, want)
			}
		}

		var request protocol.UpdateRequest
		if err := json.NewDecoder(bytes.NewReader(body)).Decode(&request); err != nil {
			t.Fatalf("decode plan request: %v", err)
		}
		if request.Plan == nil {
			t.Fatal("no update plan was sent")
		}
		if _, err := request.Plan.Validate(); err != nil {
			t.Fatalf("the plan the application sends must be valid: %v", err)
		}
		if request.Plan.Stages[len(request.Plan.Stages)-1].Services[0] != "clirelay" {
			t.Fatalf("plan does not target the configured service: %+v", request.Plan.Stages)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"accepted","service":"clirelay","run_id":17}`))
	}))
	t.Cleanup(updater.Close)
	t.Setenv("CLIRELAY_UPDATER_URL", updater.URL)
	t.Setenv("CLIRELAY_UPDATER_TOKEN", "test-token")
	t.Setenv("CLIRELAY_TARGET_SERVICE", "clirelay")

	result, err := New(nil, Dependencies{}).TriggerUpdate(context.Background(), &CheckResponse{
		DockerImage:        "ghcr.io/kittors/clirelay",
		DockerTag:          "main",
		CurrentVersion:     "main-old",
		LatestVersion:      "main-new",
		LatestCommitURL:    "https://example.com/backend",
		LatestUICommitURL:  "https://example.com/ui",
		ReleaseName:        "CliRelay v0.5.0",
		ReleaseTag:         "v0.5.0",
		ReleaseNotes:       "latest changes",
		ReleasePublishedAt: "2026-07-10T07:30:00Z",
	})
	if err != nil {
		t.Fatalf("TriggerUpdate failed: %v", err)
	}
	if result.RunID != 17 || result.Status != "accepted" {
		t.Fatalf("result = %+v", result)
	}
}
