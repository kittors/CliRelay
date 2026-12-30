package portalappearance

import (
	"encoding/json"
	"errors"
	"testing"
)

func text(t *testing.T, s Settings) string {
	t.Helper()
	out, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	return string(out)
}

func TestSettingsStartWithTheDefaults(t *testing.T) {
	const want = `{"keys_view":"cards","density":"comfortable","text_size":"standard","width":"standard","key":{"density":"comfortable","text_size":"standard","width":"standard"}}`
	if got := text(t, Settings{}.Normalized()); got != want {
		t.Fatalf("empty settings = %s", got)
	}
	// A choice of a later version, read after going back to this one.
	if got := (Settings{KeysView: "hologram", Look: Look{Density: "compact"}}).Normalized(); got.KeysView != "cards" || got.Density != "compact" {
		t.Fatalf("unknown choice = %+v", got)
	}
}

func TestApplyChangesOnlyWhatIsMentioned(t *testing.T) {
	table, wide, huge := "table", "wide", "huge"
	next, err := (Settings{Look: Look{Density: "compact"}}).Apply(Change{KeysView: &table, LookChange: LookChange{Width: &wide}})
	if err != nil {
		t.Fatal(err)
	}
	// The key lookup looked like the portal so far, and stays as it was.
	const want = `{"keys_view":"table","density":"compact","text_size":"standard","width":"wide","key":{"density":"compact","text_size":"standard","width":"standard"}}`
	if got := text(t, next); got != want {
		t.Fatalf("applied = %s", got)
	}
	var invalid *InvalidChoiceError
	if _, err := next.Apply(Change{LookChange: LookChange{TextSize: &huge}}); !errors.As(err, &invalid) || invalid.Field != "text_size" {
		t.Fatalf("an unknown choice was taken: %v", err)
	}
	if _, err := next.Apply(Change{Key: &LookChange{TextSize: &huge}}); !errors.As(err, &invalid) || invalid.Field != "key.text_size" {
		t.Fatalf("an unknown choice for the key lookup was taken: %v", err)
	}

	large := "large"
	keyed, err := next.Apply(Change{Key: &LookChange{TextSize: &large}})
	if err != nil || keyed.ForKey().TextSize != "large" || keyed.ForKey().Width != "standard" || keyed.ForAccount().TextSize != "standard" || keyed.ForAccount().Width != "wide" {
		t.Fatalf("each page has its own look: %s %v", text(t, keyed), err)
	}
	if next.ForKey().TextSize != "standard" {
		t.Fatal("the settings the change was applied to have changed")
	}
}
