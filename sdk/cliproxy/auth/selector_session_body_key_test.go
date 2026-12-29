package auth

import (
	"testing"

	cliproxyexecutor "github.com/router-for-me/CLIProxyAPI/v6/sdk/cliproxy/executor"
)

// The remembered key is the one read from the body, is asked of the body only
// once, and answers for that body alone.
func TestRememberBodySessionKey(t *testing.T) {
	body := []byte(`{"model":"m","prompt_cache_key":"conversation-1","input":[]}`)
	other := []byte(`{"model":"m","prompt_cache_key":"conversation-2","input":[]}`)
	want := sessionStickyKey(cliproxyexecutor.Options{OriginalRequest: body})
	if want == "" || want == sessionStickyKey(cliproxyexecutor.Options{OriginalRequest: other}) {
		t.Fatalf("the bodies do not name two sessions: %q", want)
	}

	opts := cliproxyexecutor.Options{OriginalRequest: body, Metadata: map[string]any{}}
	rememberBodySessionKey(opts)
	if got := sessionStickyKey(opts); got != want {
		t.Fatalf("remembered %q, want %q", got, want)
	}
	if allocs := testing.AllocsPerRun(20, func() { sessionStickyKey(opts) }); allocs != 0 {
		t.Fatalf("asking again costs %v allocations", allocs)
	}

	replaced := opts
	replaced.OriginalRequest = other
	if got := sessionStickyKey(replaced); got == want {
		t.Fatalf("a replaced body answers with the key of the first: %q", got)
	}
}

func TestRememberBodySessionKeyLeavesANamedSessionAlone(t *testing.T) {
	body := []byte(`{"prompt_cache_key":"conversation-1"}`)
	for _, name := range []string{cliproxyexecutor.SessionStickyMetadataKey, cliproxyexecutor.ExecutionSessionMetadataKey} {
		opts := cliproxyexecutor.Options{OriginalRequest: body, Metadata: map[string]any{name: "named"}}
		rememberBodySessionKey(opts)
		if _, noted := opts.Metadata[bodySessionKeyMetadataKey]; noted {
			t.Errorf("%s: the key of the body was read though the request names its session", name)
		}
		delete(opts.Metadata, name)
		if got := sessionStickyKey(opts); got != sessionStickyKey(cliproxyexecutor.Options{OriginalRequest: body}) {
			t.Errorf("%s: once it is gone, the key is %q", name, got)
		}
	}
	rememberBodySessionKey(cliproxyexecutor.Options{OriginalRequest: body})
	rememberBodySessionKey(cliproxyexecutor.Options{Metadata: map[string]any{}})
}
