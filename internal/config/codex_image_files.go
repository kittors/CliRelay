package config

const (
	// DefaultCodexImageFilesMinKB is the smallest inline image uploaded for
	// reuse; smaller images stay inline to avoid extra upload round trips.
	DefaultCodexImageFilesMinKB = 32
	// DefaultCodexImageFilesMaxUploadsPerHour caps how many images one account
	// uploads per rolling hour.
	DefaultCodexImageFilesMaxUploadsPerHour = 60
)

// CodexImageFilesConfig controls replacing repeated inline screenshots with
// uploaded ChatGPT backend file_id references (codex-image-files).
//
// An image is sent inline the first time it appears and uploaded in the
// background after the request succeeds; later full requests send its file_id
// instead of the base64 bytes. If the upstream rejects a file_id, the request
// is resent with the inline image and the account is not faulted. This saves
// upload bytes only, not tokens. Uploaded images stay in that account's file
// storage. Only Codex OAuth accounts take part; disabled by default.
type CodexImageFilesConfig struct {
	// Enabled turns the feature on. Default is false.
	Enabled bool `yaml:"enabled,omitempty" json:"enabled,omitempty"`
	// AllowKeys limits the feature to these downstream API keys. Empty means
	// every key. Entries are the key itself or "sha256:" followed by the hex
	// SHA-256 of the key, which keeps the key out of the config file.
	AllowKeys []string `yaml:"allow-keys,omitempty" json:"allow-keys,omitempty"`
	// MinImageKB leaves inline images smaller than this size (in KiB) inline;
	// 0 means the default (32).
	MinImageKB int `yaml:"min-image-kb,omitempty" json:"min-image-kb,omitempty"`
	// MaxUploadsPerHour caps uploads per account per rolling hour; 0 means the
	// default (60).
	MaxUploadsPerHour int `yaml:"max-uploads-per-hour,omitempty" json:"max-uploads-per-hour,omitempty"`
}

// CodexImageFilesEnabledForKey reports whether requests of this downstream API
// key may replace inline screenshots with uploaded file IDs.
func (c *Config) CodexImageFilesEnabledForKey(apiKey string) bool {
	if c == nil || !c.CodexImageFiles.Enabled {
		return false
	}
	return allowKeyMatches(c.CodexImageFiles.AllowKeys, apiKey)
}

// CodexImageFilesMinBytes returns the minimum inline image size (in bytes)
// eligible for background upload.
func (c *Config) CodexImageFilesMinBytes() int {
	kb := DefaultCodexImageFilesMinKB
	if c != nil && c.CodexImageFiles.MinImageKB > 0 {
		kb = c.CodexImageFiles.MinImageKB
	}
	return kb << 10
}

// CodexImageFilesMaxUploadsPerHour returns how many images one account may
// upload in a rolling hour.
func (c *Config) CodexImageFilesMaxUploadsPerHour() int {
	if c != nil && c.CodexImageFiles.MaxUploadsPerHour > 0 {
		return c.CodexImageFiles.MaxUploadsPerHour
	}
	return DefaultCodexImageFilesMaxUploadsPerHour
}
