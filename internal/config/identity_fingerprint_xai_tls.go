package config

import (
	"encoding/json"
	"strings"

	"github.com/router-for-me/CLIProxyAPI/v6/internal/tlsfingerprint"
	"gopkg.in/yaml.v3"
)

// defaultXAIIdentityFingerprintTLS enables the rustls TLS/HTTP2 profile for xAI
// unless configuration explicitly opted out via tls-fingerprint.enabled: false.
// Official xai-org/grok-build always speaks rustls 0.23 (aws-lc-rs) + hyper/h2,
// so matching it by default closes Go's distinct ClientHello/H2 wire signal.
func defaultXAIIdentityFingerprintTLS(in XAIIdentityFingerprintConfig) XAIIdentityFingerprintConfig {
	if !in.tlsEnabledSet && in.Enabled {
		in.TLSFingerprint.Enabled = true
	}
	if in.TLSFingerprint.Enabled && strings.TrimSpace(in.TLSFingerprint.Profile) == "" {
		in.TLSFingerprint.Profile = tlsfingerprint.DefaultXAIProfile
	}
	return in
}

func xaiTLSFingerprintLegacyDefault(fp XAIIdentityFingerprintConfig) bool {
	if fp.tlsEnabledSet {
		return false
	}
	if fp.TLSFingerprint.Enabled {
		return false
	}
	return strings.TrimSpace(fp.TLSFingerprint.Profile) == ""
}

func jsonNestedObjectHasKey(data []byte, parentKey, childKey string) bool {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		return false
	}
	rawChild, ok := fields[parentKey]
	if !ok || len(rawChild) == 0 {
		return false
	}
	return jsonObjectHasKey(rawChild, childKey)
}

func yamlNestedMappingHasKey(node *yaml.Node, parentKey, childKey string) bool {
	if node == nil || node.Kind != yaml.MappingNode {
		return false
	}
	for i := 0; i+1 < len(node.Content); i += 2 {
		if node.Content[i] != nil && strings.TrimSpace(node.Content[i].Value) == parentKey {
			return yamlMappingHasKey(node.Content[i+1], childKey)
		}
	}
	return false
}
