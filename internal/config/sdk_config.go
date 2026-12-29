// Package config provides configuration management for the CLI Proxy API server.
// It handles loading and parsing YAML configuration files, and provides structured
// access to application settings including server port, authentication directory,
// debug settings, proxy configuration, and API keys.
package config

import (
	"time"

	"github.com/router-for-me/CLIProxyAPI/v6/internal/quota"
)

// SDKConfig represents the application's configuration, loaded from a YAML file.
type SDKConfig struct {
	// ProxyURL is the URL of an optional proxy server to use for outbound requests.
	ProxyURL string `yaml:"proxy-url" json:"proxy-url"`

	// PreferIPv4 forces all outbound upstream connections to use IPv4 only.
	// When true, the dialer binds to 0.0.0.0 and skips IPv6 resolution.
	// Useful when the server's IPv6 route quality is poor (e.g. SIT tunnel).
	PreferIPv4 bool `yaml:"prefer-ipv4" json:"prefer-ipv4"`

	// ForceModelPrefix requires explicit model prefixes (e.g., "teamA/gemini-3-pro-preview")
	// to target prefixed credentials. When false, unprefixed model requests may use prefixed
	// credentials as well.
	ForceModelPrefix bool `yaml:"force-model-prefix" json:"force-model-prefix"`

	// RequestLog enables or disables detailed request logging functionality.
	RequestLog bool `yaml:"request-log" json:"request-log"`

	// RequestLogStorage controls how full request/response bodies are retained.
	RequestLogStorage RequestLogStorageConfig `yaml:"request-log-storage" json:"request-log-storage"`

	// APIKeys is a list of keys for authenticating clients to this proxy server.
	APIKeys []string `yaml:"api-keys" json:"api-keys"`

	// AllowUnauthenticated controls whether client API requests are allowed when
	// no authentication providers (API keys) are configured. Default is false
	// (secure-by-default).
	AllowUnauthenticated bool `yaml:"allow-unauthenticated" json:"allow-unauthenticated"`

	// APIKeyEntries is a list of API key entries with metadata for advanced management.
	// Keys from both APIKeys and APIKeyEntries are valid for authentication.
	APIKeyEntries []APIKeyEntry `yaml:"api-key-entries,omitempty" json:"api-key-entries,omitempty"`

	// PassthroughHeaders controls whether upstream response headers are forwarded to downstream clients.
	// Default is false (disabled).
	PassthroughHeaders bool `yaml:"passthrough-headers" json:"passthrough-headers"`

	// Streaming configures server-side streaming behavior (keep-alives and safe bootstrap retries).
	Streaming StreamingConfig `yaml:"streaming" json:"streaming"`

	// ResponsesWebsocket tunes the client-facing Responses WebSocket entry.
	ResponsesWebsocket ResponsesWebsocketConfig `yaml:"responses-websocket,omitempty" json:"responses-websocket,omitempty"`

	// NonStreamKeepAliveInterval controls how often blank lines are emitted for non-streaming responses.
	// <= 0 disables keep-alives. Value is in seconds.
	NonStreamKeepAliveInterval int `yaml:"nonstream-keepalive-interval,omitempty" json:"nonstream-keepalive-interval,omitempty"`

	// InsecureSkipVerify disables TLS certificate verification for upstream HTTPS connections.
	// When true, the proxy will accept any certificate presented by upstream servers.
	// This is insecure and should only be used in testing or trusted internal networks.
	InsecureSkipVerify bool `yaml:"insecure-skip-verify" json:"insecure-skip-verify"`

	// CACert is the path to a PEM-encoded CA certificate file used to verify upstream server certificates.
	// When empty, the system default root CA pool is used.
	CACert string `yaml:"ca-cert" json:"ca-cert"`
}

// RequestLogStorageConfig controls retention and cleanup of request log metadata/bodies.
// Stats live in usage_rollup_buckets and are never deleted by these policies.
type RequestLogStorageConfig struct {
	// StoreContent toggles persistence of full request and response bodies.
	// Request details remain stored when this is false. Disabling through the
	// management API also clears previously stored request/response bodies.
	StoreContent bool `yaml:"store-content" json:"store-content"`

	// RetentionDays is how long request_logs metadata rows are kept for diagnostics.
	// Default 7. Stats are projected separately and survive cleanup.
	RetentionDays int `yaml:"retention-days,omitempty" json:"retention-days,omitempty"`

	// ContentRetentionDays defines how many days full request/response bodies are kept.
	// Should not exceed RetentionDays. 0 keeps content until size/metadata caps apply.
	ContentRetentionDays int `yaml:"content-retention-days,omitempty" json:"content-retention-days,omitempty"`

	// CleanupEnabled toggles the background metadata/content cleanup job.
	CleanupEnabled *bool `yaml:"cleanup-enabled,omitempty" json:"cleanup-enabled,omitempty"`

	// CleanupIntervalMinutes controls how often the background cleanup job runs.
	CleanupIntervalMinutes int `yaml:"cleanup-interval-minutes,omitempty" json:"cleanup-interval-minutes,omitempty"`

	// CleanupBatchSize is the max metadata rows deleted per batch.
	CleanupBatchSize int `yaml:"cleanup-batch-size,omitempty" json:"cleanup-batch-size,omitempty"`

	// CleanupMaxRuntimeSeconds caps a single cleanup pass wall time.
	CleanupMaxRuntimeSeconds int `yaml:"cleanup-max-runtime-seconds,omitempty" json:"cleanup-max-runtime-seconds,omitempty"`

	// MaxRows caps request_logs row count; oldest rows are pruned first.
	MaxRows int `yaml:"max-rows,omitempty" json:"max-rows,omitempty"`

	// MaxMetadataSizeMB caps request_logs heap+index relation size (best-effort on Postgres).
	MaxMetadataSizeMB int `yaml:"max-metadata-size-mb,omitempty" json:"max-metadata-size-mb,omitempty"`

	// MaxTotalSizeMB caps the total size of stored request/response bodies.
	// When the cap is exceeded, the oldest stored bodies are pruned before the
	// normal retention window elapses. 0 disables the size cap.
	MaxTotalSizeMB int `yaml:"max-total-size-mb,omitempty" json:"max-total-size-mb,omitempty"`
}

// StreamingConfig holds server streaming behavior configuration.
type StreamingConfig struct {
	// KeepAliveSeconds controls how often the server emits SSE heartbeats (": keep-alive\n\n").
	// < 0 disables keep-alives. Default is 15.
	KeepAliveSeconds int `yaml:"keepalive-seconds,omitempty" json:"keepalive-seconds,omitempty"`

	// BootstrapRetries controls how many times a streaming request may move to another account when the
	// upstream fails before any byte has reached the client.
	//
	// It is a pointer because "not configured" and "configured as 0" mean different things: nil takes the
	// built-in default (handlers.StreamingBootstrapRetries, on by default), while an explicit 0 or a
	// negative value turns the retries off. An int with omitempty could not tell the two apart, so a
	// config that had written 0 to switch them off would silently turn them back on.
	BootstrapRetries *int `yaml:"bootstrap-retries,omitempty" json:"bootstrap-retries,omitempty"`

	// BusyWaitMaxWaiters caps how many requests, across the whole process, may sit in a busy wait at
	// once (a channel group's busy-wait-max-seconds); a request that would be the next one fails at
	// once instead, as if the group had waiting off. Streaming or not, they all count.
	//
	// A waiting request keeps its client connection open and idle, and it counts against the reverse
	// proxy's limit on connections to this process like any other request: with nginx's max_conns on
	// the upstream (400 in the production deployment), every waiter is a slot taken from traffic that
	// is not waiting. Keep this well below that limit. The cap is for the whole process, not per
	// tenant: one tenant's waiters can use up all of it.
	//
	// 0, unset or negative takes the default (DefaultBusyWaitMaxWaiters); it does not mean unlimited.
	// It only matters while some group has busy waiting on. A reload applies it to waits that start
	// afterwards; requests already waiting keep their slot.
	BusyWaitMaxWaiters int `yaml:"busy-wait-max-waiters,omitempty" json:"busy-wait-max-waiters,omitempty"`

	// IdleTimeoutSeconds controls how long an upstream HTTP stream read may wait
	// without receiving any bytes before the proxy cancels the upstream request
	// and ends the stream with a timeout error.
	//
	// It is a pointer because unset (default DefaultStreamingIdleTimeout, 10 minutes)
	// and an explicit 0 (disabled) mean different things.
	IdleTimeoutSeconds *int `yaml:"idle-timeout-seconds,omitempty" json:"idle-timeout-seconds,omitempty"`
}

// DefaultStreamingIdleTimeout is how long an upstream HTTP stream read may go
// without receiving any bytes when streaming.idle-timeout-seconds is unset.
const DefaultStreamingIdleTimeout = 10 * time.Minute

// IdleTimeout returns the configured upstream HTTP stream idle timeout.
// Unset returns DefaultStreamingIdleTimeout; 0 or negative disables it.
func (c StreamingConfig) IdleTimeout() time.Duration {
	if c.IdleTimeoutSeconds == nil {
		return DefaultStreamingIdleTimeout
	}
	if *c.IdleTimeoutSeconds <= 0 {
		return 0
	}
	return time.Duration(*c.IdleTimeoutSeconds) * time.Second
}

// DefaultBusyWaitMaxWaiters is how many requests may wait for a cooling account at once when
// streaming.busy-wait-max-waiters is not set: about a sixth of the 400 connections nginx lets
// through to the process in the production deployment, so a pool-wide stall cannot fill that
// allowance with idle waiters.
const DefaultBusyWaitMaxWaiters = 64

// BusyWaiters returns the cap on requests in a busy wait at once.
func (c StreamingConfig) BusyWaiters() int {
	if c.BusyWaitMaxWaiters <= 0 {
		return DefaultBusyWaitMaxWaiters
	}
	return c.BusyWaitMaxWaiters
}

// APIKeyEntry represents an API key with optional metadata for advanced management.
type APIKeyEntry struct {
	// ID is the stable identity of this logical API key entry.
	// It is API-managed only and is not persisted back into YAML.
	ID string `yaml:"-" json:"id,omitempty"`

	// Key is the API key string used for authentication.
	Key string `yaml:"key" json:"key"`

	// Name is a human-readable label for this key.
	Name string `yaml:"name,omitempty" json:"name,omitempty"`

	// Disabled marks this key as inactive. Disabled keys cannot authenticate.
	Disabled bool `yaml:"disabled,omitempty" json:"disabled,omitempty"`

	// PermissionProfileID links this key to a reusable permission profile.
	// When set, the current profile values are used for limits and restrictions.
	PermissionProfileID string `yaml:"permission-profile-id,omitempty" json:"permission-profile-id,omitempty"`

	// DailyLimit is the maximum number of requests per day. 0 means unlimited.
	DailyLimit int `yaml:"daily-limit,omitempty" json:"daily-limit,omitempty"`

	// TotalQuota is the total number of requests allowed. 0 means unlimited.
	TotalQuota int `yaml:"total-quota,omitempty" json:"total-quota,omitempty"`

	// SpendingLimit is the maximum allowed spending in US dollars. 0 means unlimited.
	// When model pricing is configured, requests will be rejected once the API key's
	// total accumulated cost exceeds this limit.
	SpendingLimit float64 `yaml:"spending-limit,omitempty" json:"spending-limit,omitempty"`

	// DailySpendingLimit is the maximum allowed spending in US dollars per day. 0 means
	// unlimited. It resets at the project timezone day boundary. When permission-profile-id
	// is set, the effective value comes from the permission profile.
	DailySpendingLimit float64 `yaml:"daily-spending-limit,omitempty" json:"daily-spending-limit,omitempty"`

	// PeriodSpendingLimits contains fixed 5h/day/week/month USD limits. Day mirrors DailySpendingLimit.
	PeriodSpendingLimits quota.PeriodSpendingLimits `yaml:"period-spending-limits,omitempty" json:"period-spending-limits"`

	// ProfileSpendingLimit is the total its permission profile gives a standalone key
	// on top of SpendingLimit. Management list only; not persisted.
	ProfileSpendingLimit float64 `yaml:"-" json:"profile-spending-limit,omitempty"`

	// Pricing is the key's own billing rate and ProfilePricing the one of its
	// permission profile, which applies where the key has none (internal/quota/pricing.go).
	// Management list only: PATCH /api-key-entries changes Pricing, a full replace keeps it.
	Pricing        *quota.Pricing `yaml:"-" json:"pricing,omitempty"`
	ProfilePricing *quota.Pricing `yaml:"-" json:"profile-pricing,omitempty"`

	// PeriodSpending and LifetimeSpendingUsed are management-list runtime facts.
	PeriodSpending       []quota.PeriodSpending `yaml:"-" json:"period-spending"`
	LifetimeSpendingUsed float64                `yaml:"-" json:"lifetime-spending-used"`
	// RealSpending is what the key's requests cost before its billing rate;
	// absent when they were all billed at cost.
	RealSpending *quota.RealSpending `yaml:"-" json:"real-spending,omitempty"`

	// DailySpendingUsed is the effective project-day USD cost for this key (management list only).
	// After a same-day manual reset, only costs after the reset baseline count.
	DailySpendingUsed float64 `yaml:"-" json:"daily-spending-used"`

	// DailySpendingRemaining is max(limit - used, 0) when DailySpendingLimit > 0; null when unlimited.
	// Management list only; not persisted.
	DailySpendingRemaining *float64 `yaml:"-" json:"daily-spending-remaining"`

	// DailySpendingResetCount is how many times this key's daily spending was manually reset.
	// Management list only; not persisted.
	DailySpendingResetCount int `yaml:"-" json:"daily-spending-reset-count,omitempty"`

	// ConcurrencyLimit is the maximum number of concurrent requests. 0 means unlimited.
	ConcurrencyLimit int `yaml:"concurrency-limit,omitempty" json:"concurrency-limit,omitempty"`

	// RPMLimit is the maximum number of requests per minute. 0 means unlimited.
	RPMLimit int `yaml:"rpm-limit,omitempty" json:"rpm-limit,omitempty"`

	// TPMLimit is the maximum number of tokens per minute. 0 means unlimited.
	TPMLimit int `yaml:"tpm-limit,omitempty" json:"tpm-limit,omitempty"`

	// AllowedModels lists model patterns this key can access. Empty means all models.
	AllowedModels []string `yaml:"allowed-models,omitempty" json:"allowed-models,omitempty"`

	// AllowedChannels lists channel names this key can access. Empty means all channels.
	AllowedChannels []string `yaml:"allowed-channels,omitempty" json:"allowed-channels,omitempty"`

	// AllowedChannelGroups lists channel groups this key can access. Empty means all groups.
	AllowedChannelGroups []string `yaml:"allowed-channel-groups,omitempty" json:"allowed-channel-groups,omitempty"`

	// SystemPrompt is a system-level prompt that will be prepended to all requests
	// made with this API key. When set, a system message with this content is
	// automatically injected as the first message in the conversation.
	SystemPrompt string `yaml:"system-prompt,omitempty" json:"system-prompt,omitempty"`

	// CreatedAt is the ISO 8601 timestamp when this key was created.
	CreatedAt string `yaml:"created-at,omitempty" json:"created-at,omitempty"`

	// EndUserID links this key to a portal end user (management only; not YAML).
	EndUserID string `yaml:"-" json:"end_user_id,omitempty"`
	// IsDefault marks the default key for the owning end user (management only).
	IsDefault bool `yaml:"-" json:"is_default,omitempty"`
}

// AllAPIKeys returns a merged, deduplicated list of all API key strings
// from both the legacy APIKeys slice and the new APIKeyEntries slice.
func (c *SDKConfig) AllAPIKeys() []string {
	seen := make(map[string]struct{}, len(c.APIKeys)+len(c.APIKeyEntries))
	var keys []string
	for _, k := range c.APIKeys {
		trimmed := k
		if trimmed == "" {
			continue
		}
		if _, exists := seen[trimmed]; exists {
			continue
		}
		seen[trimmed] = struct{}{}
		keys = append(keys, trimmed)
	}
	for _, entry := range c.APIKeyEntries {
		trimmed := entry.Key
		if trimmed == "" || entry.Disabled {
			continue
		}
		if _, exists := seen[trimmed]; exists {
			continue
		}
		seen[trimmed] = struct{}{}
		keys = append(keys, trimmed)
	}
	return keys
}
