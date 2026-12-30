// Package portalappearance is how a tenant's portal looks: how the keys are laid
// out, how close things sit, how large the text is and how wide the page gets.
//
// It is the same for everyone who opens the portal or looks a key up. What they
// get to see at all is package portalaccess.
package portalappearance

import (
	"fmt"
	"slices"
)

// SettingKey is the tenant's runtime_settings row.
const SettingKey = "portal-appearance"

// Settings is one choice per question. Load it through Normalized: a missing or
// unknown choice is the default.
type Settings struct {
	// KeysView is how "My keys" shows the keys: a tag for each, or a table.
	KeysView string `json:"keys_view"`
	// Density is how much room there is between things.
	Density string `json:"density"`
	// TextSize scales the text alone.
	TextSize string `json:"text_size"`
	// Width is how far the content spreads on a wide screen.
	Width string `json:"width"`
}

// Change is a partial update: what it does not mention stays as it is.
type Change struct {
	KeysView *string `json:"keys_view"`
	Density  *string `json:"density"`
	TextSize *string `json:"text_size"`
	Width    *string `json:"width"`
}

// The choices of each question, the default first.
var (
	keysViews = []string{"cards", "table"}
	densities = []string{"comfortable", "compact"}
	textSizes = []string{"standard", "small", "large", "larger"}
	widths    = []string{"standard", "wide", "full"}
)

// InvalidChoiceError names a choice this version does not have.
type InvalidChoiceError struct {
	Field, Value string
	Choices      []string
}

func (e *InvalidChoiceError) Error() string {
	return fmt.Sprintf("%s: %q is not one of %v", e.Field, e.Value, e.Choices)
}

// Normalized replaces what is missing or unknown, as after a downgrade, by the
// default.
func (s Settings) Normalized() Settings {
	for _, field := range []struct {
		value   *string
		choices []string
	}{{&s.KeysView, keysViews}, {&s.Density, densities}, {&s.TextSize, textSizes}, {&s.Width, widths}} {
		if !slices.Contains(field.choices, *field.value) {
			*field.value = field.choices[0]
		}
	}
	return s
}

// Apply returns s with the change made.
func (s Settings) Apply(change Change) (Settings, error) {
	for _, field := range []struct {
		name    string
		value   *string
		next    *string
		choices []string
	}{
		{"keys_view", &s.KeysView, change.KeysView, keysViews},
		{"density", &s.Density, change.Density, densities},
		{"text_size", &s.TextSize, change.TextSize, textSizes},
		{"width", &s.Width, change.Width, widths},
	} {
		if field.next == nil {
			continue
		}
		if !slices.Contains(field.choices, *field.next) {
			return Settings{}, &InvalidChoiceError{Field: field.name, Value: *field.next, Choices: field.choices}
		}
		*field.value = *field.next
	}
	return s.Normalized(), nil
}
