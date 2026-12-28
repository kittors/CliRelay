package authfiles

import (
	"encoding/json"
	"fmt"
	"io"

	"github.com/router-for-me/CLIProxyAPI/v6/internal/api/bodyutil"
)

// editableSettingKeys are the fields of a credential file an operator edits,
// in every spelling older files use. The list is an allow list on purpose: a
// provider's file may hold a secret under any name, so a field nobody listed
// here is never shown.
var editableSettingKeys = [][]string{
	{"type", "prefix", "priority"},
	{"proxy_id", "proxy_url", "proxy-url", "proxyUrl"},
	subscriptionStartKeys,
	subscriptionPeriodKeys,
	subscriptionExpirationKeys,
	{"concurrency_limit", "concurrency", "concurrency-limit"},
	{metadataKeyCodexConvergenceMode, "convergence_mode", "codex-convergence-mode"},
	{metadataKeyCodexServiceTier, "service_tier", "codex-service-tier"},
	{"disable_cooling", "disable-cooling"},
}

// ReadEditableSettings reads a credential file and returns only the settings an
// operator edits, without the credential.
func ReadEditableSettings(file io.Reader) (map[string]any, error) {
	raw, err := io.ReadAll(io.LimitReader(file, bodyutil.AuthFileBodyLimit))
	if err != nil {
		return nil, err
	}
	var stored map[string]any
	if err := json.Unmarshal(raw, &stored); err != nil {
		return nil, fmt.Errorf("auth file is not a JSON object: %w", err)
	}
	settings := make(map[string]any)
	for _, keys := range editableSettingKeys {
		for _, key := range keys {
			if value, ok := stored[key]; ok {
				settings[key] = value
			}
		}
	}
	return settings, nil
}
