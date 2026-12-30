package portalappearance

import (
	"errors"
	"testing"
)

func TestSettingsStartWithTheDefaults(t *testing.T) {
	want := Settings{KeysView: "cards", Density: "comfortable", TextSize: "standard", Width: "standard"}
	if got := (Settings{}).Normalized(); got != want {
		t.Fatalf("empty settings = %+v", got)
	}
	// A choice of a later version, read after going back to this one.
	if got := (Settings{KeysView: "hologram", Density: "compact"}).Normalized(); got.KeysView != "cards" || got.Density != "compact" {
		t.Fatalf("unknown choice = %+v", got)
	}
}

func TestApplyChangesOnlyWhatIsMentioned(t *testing.T) {
	table, wide, huge := "table", "wide", "huge"
	next, err := (Settings{Density: "compact"}).Apply(Change{KeysView: &table, Width: &wide})
	if err != nil {
		t.Fatal(err)
	}
	if want := (Settings{KeysView: "table", Density: "compact", TextSize: "standard", Width: "wide"}); next != want {
		t.Fatalf("applied = %+v", next)
	}
	var invalid *InvalidChoiceError
	if _, err := next.Apply(Change{TextSize: &huge}); !errors.As(err, &invalid) || invalid.Field != "text_size" {
		t.Fatalf("an unknown choice was taken: %v", err)
	}
}
