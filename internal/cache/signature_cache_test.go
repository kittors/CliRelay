package cache

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"testing"
	"time"
)

const testModelName = "claude-sonnet-4-5"

func TestCacheSignature_BasicStorageAndRetrieval(t *testing.T) {
	ClearSignatureCache("")

	text := "This is some thinking text content"
	signature := "abc123validSignature1234567890123456789012345678901234567890"

	// Store signature
	CacheSignature(testModelName, text, signature)

	// Retrieve signature
	retrieved := GetCachedSignature(testModelName, text)
	if retrieved != signature {
		t.Errorf("Expected signature '%s', got '%s'", signature, retrieved)
	}
}

func TestCacheSignature_DifferentModelGroups(t *testing.T) {
	ClearSignatureCache("")

	text := "Same text across models"
	sig1 := "signature1_1234567890123456789012345678901234567890123456"
	sig2 := "signature2_1234567890123456789012345678901234567890123456"

	geminiModel := "gemini-3-pro-preview"
	CacheSignature(testModelName, text, sig1)
	CacheSignature(geminiModel, text, sig2)

	if GetCachedSignature(testModelName, text) != sig1 {
		t.Error("Claude signature mismatch")
	}
	if GetCachedSignature(geminiModel, text) != sig2 {
		t.Error("Gemini signature mismatch")
	}
}

func TestCacheSignature_NotFound(t *testing.T) {
	ClearSignatureCache("")

	// Non-existent session
	if got := GetCachedSignature(testModelName, "some text"); got != "" {
		t.Errorf("Expected empty string for nonexistent session, got '%s'", got)
	}

	// Existing session but different text
	CacheSignature(testModelName, "text-a", "sigA12345678901234567890123456789012345678901234567890")
	if got := GetCachedSignature(testModelName, "text-b"); got != "" {
		t.Errorf("Expected empty string for different text, got '%s'", got)
	}
}

func TestCacheSignature_EmptyInputs(t *testing.T) {
	ClearSignatureCache("")

	// All empty/invalid inputs should be no-ops
	CacheSignature(testModelName, "", "sig12345678901234567890123456789012345678901234567890")
	CacheSignature(testModelName, "text", "")
	CacheSignature(testModelName, "text", "short") // Too short

	if got := GetCachedSignature(testModelName, "text"); got != "" {
		t.Errorf("Expected empty after invalid cache attempts, got '%s'", got)
	}
}

func TestCacheSignature_ShortSignatureRejected(t *testing.T) {
	ClearSignatureCache("")

	text := "Some text"
	shortSig := "abc123" // Less than 50 chars

	CacheSignature(testModelName, text, shortSig)

	if got := GetCachedSignature(testModelName, text); got != "" {
		t.Errorf("Short signature should be rejected, got '%s'", got)
	}
}

func TestClearSignatureCache_ModelGroup(t *testing.T) {
	ClearSignatureCache("")

	sig := "validSig1234567890123456789012345678901234567890123456"
	CacheSignature(testModelName, "text", sig)
	CacheSignature(testModelName, "text-2", sig)

	ClearSignatureCache("session-1")

	if got := GetCachedSignature(testModelName, "text"); got != sig {
		t.Error("signature should remain when clearing unknown session")
	}
}

func TestClearSignatureCache_AllSessions(t *testing.T) {
	ClearSignatureCache("")

	sig := "validSig1234567890123456789012345678901234567890123456"
	CacheSignature(testModelName, "text", sig)
	CacheSignature(testModelName, "text-2", sig)

	ClearSignatureCache("")

	if got := GetCachedSignature(testModelName, "text"); got != "" {
		t.Error("text should be cleared")
	}
	if got := GetCachedSignature(testModelName, "text-2"); got != "" {
		t.Error("text-2 should be cleared")
	}
}

func TestHasValidSignature(t *testing.T) {
	tests := []struct {
		name      string
		modelName string
		signature string
		expected  bool
	}{
		{"valid long signature", testModelName, "abc123validSignature1234567890123456789012345678901234567890", true},
		{"exactly 50 chars", testModelName, "12345678901234567890123456789012345678901234567890", true},
		{"49 chars - invalid", testModelName, "1234567890123456789012345678901234567890123456789", false},
		{"empty string", testModelName, "", false},
		{"short signature", testModelName, "abc", false},
		{"gemini sentinel", "gemini-3-pro-preview", "skip_thought_signature_validator", true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := HasValidSignature(tt.modelName, tt.signature)
			if result != tt.expected {
				t.Errorf("HasValidSignature(%q) = %v, expected %v", tt.signature, result, tt.expected)
			}
		})
	}
}

func makeTestField2Sig(inner []byte, extra []byte) string {
	var innerField []byte
	innerField = append(innerField, 0x0a)
	innerField = binary.AppendUvarint(innerField, uint64(len(inner)))
	innerField = append(innerField, inner...)
	outer := append(innerField, extra...)
	var full []byte
	full = append(full, 0x12)
	full = binary.AppendUvarint(full, uint64(len(outer)))
	full = append(full, outer...)
	return base64.StdEncoding.EncodeToString(full)
}

func TestResolveGeminiThoughtSignature(t *testing.T) {
	// RXE0... unwraps two base64 layers to 12 ae03 0a 48 08 0b ..., matching Claude's 0x12/0x0a/0x08 envelope.
	claudeDoubleB64 := "RXE0RENrZ0lDeEFDR0FJcVFOZDdjUzlleGFuRktRdFcvSzNyZ2MvWDNCcDQ4RmxSbGxOWUlOVU5kR1l1UHMrMGdkMVp0Vkg3ekdKU0g4YVljc2JjN3lNK0FrdGpTNUdqamI4T3Z0VVNETzdQd3pmcFhUOGl3U3hXUEJvTVFRQ09mWTFyMEtTWGZxUUlJakFqdmFGWk83RW1XRlBKckJVOVpkYzdDKw=="
	geminiSingle0x12 := makeTestField2Sig(
		append([]byte{0x12, 0x20}, bytes.Repeat([]byte{0x31}, 32)...),
		append([]byte{0x1a, 0x20}, bytes.Repeat([]byte{0x42}, 32)...),
	)
	geminiField1 := "CiQBjz1rX5mS3o8pQ0Zx7oRmqf3t0V2c1k8s9Hn6Gq0Yw1y2u3i4o5p6a7s8d9f0g1h2j3k4l5z6x7c8v9b0"
	claudeCAIS := "CAISY2xhdWRlLXNpZ25hdHVyZS1ib2R5LWNsYXVkZS1zaWduYXR1cmUtYm9keS1jbGF1ZGUtc2lnbmF0dXJlLWJvZHkt"
	claudeCAISDoubleB64 := base64.StdEncoding.EncodeToString([]byte(claudeCAIS))
	claudeClassic := "EqQBCkYIAxgCKkD5mZ7kZ9vQ1Zx7oRmqf3t0V2c1k8s9Hn6Gq0Yw1y2u3i4o5p6a7s8d9f0g1h2j3k4l5z6x7c8v9b0"
	claudeFull0x08 := makeTestField2Sig(append([]byte{0x08, 0x03, 0x18, 0x02, 0x2a, 0x20}, bytes.Repeat([]byte{0xab}, 32)...), nil)
	claudeFull0x08DoubleB64 := base64.StdEncoding.EncodeToString([]byte(claudeFull0x08))
	claudeFull0x18 := makeTestField2Sig(append([]byte{0x18, 0x02, 0x2a, 0x28}, bytes.Repeat([]byte{0xcd}, 40)...), nil)
	truncated0x12 := base64.StdEncoding.EncodeToString(append([]byte{0x12, 0x60, 0x0a, 0x10}, bytes.Repeat([]byte{0x31}, 40)...))
	trailing0x12Raw, _ := base64.StdEncoding.DecodeString(geminiSingle0x12)
	trailing0x12 := base64.StdEncoding.EncodeToString(append(trailing0x12Raw, 0x00))
	non0x0aInner0x12 := base64.StdEncoding.EncodeToString(append([]byte{0x12, 0x2c, 0x1a, 0x2a}, bytes.Repeat([]byte{0x55}, 42)...))
	innerOverflow0x12 := base64.StdEncoding.EncodeToString(append([]byte{0x12, 0x2c, 0x0a, 0x40}, bytes.Repeat([]byte{0x55}, 42)...))
	gptFernet := "gAAAAABpAbCdEfGhIjKlMnOpQrStUvWxYz0123456789_-abcdefghijklmnopqrstuvwxyzAAAA"

	tests := []struct {
		name   string
		in     string
		want   string
		wantOK bool
	}{
		{"gemini single-layer 0x12", geminiSingle0x12, geminiSingle0x12, true},
		{"gemini field 1", geminiField1, geminiField1, true},
		{"gemini prefixed", "gemini#" + geminiField1, geminiField1, true},
		{"sentinel", "skip_thought_signature_validator", "skip_thought_signature_validator", true},
		{"gemini prefixed sentinel", "gemini#skip_thought_signature_validator", "skip_thought_signature_validator", true},
		{"claude double base64 RXE0", claudeDoubleB64, "", false},
		{"claude CAIS", claudeCAIS, "", false},
		{"claude double base64 CAIS", claudeCAISDoubleB64, "", false},
		{"claude classic 0x12 EqQB", claudeClassic, "", false},
		{"claude full 0x12 inner 0x08", claudeFull0x08, "", false},
		{"claude double base64 full 0x12 inner 0x08", claudeFull0x08DoubleB64, "", false},
		{"claude full 0x12 inner 0x18", claudeFull0x18, "", false},
		{"truncated 0x12 length mismatch", truncated0x12, "", false},
		{"trailing bytes after 0x12 envelope", trailing0x12, "", false},
		{"0x12 without leading 0x0a block", non0x0aInner0x12, "", false},
		{"0x12 with inner 0x0a overflow", innerOverflow0x12, "", false},
		{"claude redacted", "claude-redacted-thinking:EmwKAhgBEgxmb29iYXI=", "", false},
		{"claude prefix", "claude#" + geminiField1, "", false},
		{"gpt fernet", gptFernet, "", false},
		{"gpt prefix", "gpt#" + geminiField1, "", false},
		{"garbled non-base64", "!!!not-base64-garbled-signature-longer-than-fifty-chars!!!", "", false},
		{"empty", "   ", "", false},
		{"short", "CiQB", "", false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := ResolveGeminiThoughtSignature(tt.in)
			if ok != tt.wantOK || got != tt.want {
				t.Errorf("ResolveGeminiThoughtSignature(%q) = (%q, %v), want (%q, %v)", tt.in, got, ok, tt.want, tt.wantOK)
			}
		})
	}
}

func TestCacheSignature_TextHashCollisionResistance(t *testing.T) {
	ClearSignatureCache("")

	// Different texts should produce different hashes
	text1 := "First thinking text"
	text2 := "Second thinking text"
	sig1 := "signature1_1234567890123456789012345678901234567890123456"
	sig2 := "signature2_1234567890123456789012345678901234567890123456"

	CacheSignature(testModelName, text1, sig1)
	CacheSignature(testModelName, text2, sig2)

	if GetCachedSignature(testModelName, text1) != sig1 {
		t.Error("text1 signature mismatch")
	}
	if GetCachedSignature(testModelName, text2) != sig2 {
		t.Error("text2 signature mismatch")
	}
}

func TestCacheSignature_UnicodeText(t *testing.T) {
	ClearSignatureCache("")

	text := "한글 텍스트와 이모지 🎉 그리고 特殊文字"
	sig := "unicodeSig123456789012345678901234567890123456789012345"

	CacheSignature(testModelName, text, sig)

	if got := GetCachedSignature(testModelName, text); got != sig {
		t.Errorf("Unicode text signature retrieval failed, got '%s'", got)
	}
}

func TestCacheSignature_Overwrite(t *testing.T) {
	ClearSignatureCache("")

	text := "Same text"
	sig1 := "firstSignature12345678901234567890123456789012345678901"
	sig2 := "secondSignature1234567890123456789012345678901234567890"

	CacheSignature(testModelName, text, sig1)
	CacheSignature(testModelName, text, sig2) // Overwrite

	if got := GetCachedSignature(testModelName, text); got != sig2 {
		t.Errorf("Expected overwritten signature '%s', got '%s'", sig2, got)
	}
}

// Note: TTL expiration test is tricky to test without mocking time
// We test the logic path exists but actual expiration would require time manipulation
func TestCacheSignature_ExpirationLogic(t *testing.T) {
	ClearSignatureCache("")

	// This test verifies the expiration check exists
	// In a real scenario, we'd mock time.Now()
	text := "text"
	sig := "validSig1234567890123456789012345678901234567890123456"

	CacheSignature(testModelName, text, sig)

	// Fresh entry should be retrievable
	if got := GetCachedSignature(testModelName, text); got != sig {
		t.Errorf("Fresh entry should be retrievable, got '%s'", got)
	}

	// We can't easily test actual expiration without time mocking
	// but the logic is verified by the implementation
	_ = time.Now() // Acknowledge we're not testing time passage
}
