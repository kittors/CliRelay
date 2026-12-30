// Package portalappearance is how a tenant's portal looks: how the keys are laid
// out, how close things sit, how large the text is and how wide the page gets.
//
// Everyone who signs in gets the same look. The page where somebody looks an API
// key up has one of its own. What they get to see at all is package portalaccess.
package portalappearance

import (
	"fmt"
	"slices"
)

// SettingKey is the tenant's runtime_settings row.
const SettingKey = "portal-appearance"

// Look is the choices both pages have.
type Look struct {
	// Density is how much room there is between things.
	Density string `json:"density"`
	// TextSize scales the text alone.
	TextSize string `json:"text_size"`
	// Width is how far the content spreads on a wide screen.
	Width string `json:"width"`
}

// Settings is one choice per question. Load it through Normalized: a missing or
// unknown choice is the default.
type Settings struct {
	// KeysView is how "My keys" shows the keys: a tag for each, or a table.
	KeysView string `json:"keys_view"`
	Look
	// Key is the look of the key lookup. Until somebody chooses it is the one
	// above.
	Key *Look `json:"key,omitempty"`
}

// ForAccount is what a portal user gets.
func (s Settings) ForAccount() Settings {
	s.Key = nil
	return s
}

// ForKey is what whoever looks a key up gets.
func (s Settings) ForKey() Settings {
	s = s.Normalized()
	s.Look, s.Key = *s.Key, nil
	return s
}

// LookChange is a partial update of a Look.
type LookChange struct {
	Density  *string `json:"density"`
	TextSize *string `json:"text_size"`
	Width    *string `json:"width"`
}

// Change is a partial update: what it does not mention stays as it is.
type Change struct {
	KeysView *string `json:"keys_view"`
	LookChange
	Key *LookChange `json:"key"`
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
	normalize(&s.KeysView, keysViews)
	s.Look = s.Look.normalized()
	key := s.Look
	if s.Key != nil {
		key = s.Key.normalized()
	}
	s.Key = &key
	return s
}

func (l Look) normalized() Look {
	normalize(&l.Density, densities)
	normalize(&l.TextSize, textSizes)
	normalize(&l.Width, widths)
	return l
}

func normalize(value *string, choices []string) {
	if !slices.Contains(choices, *value) {
		*value = choices[0]
	}
}

// Apply returns s with the change made. What the change does to one page leaves
// the other alone, also where that one had not been chosen yet.
func (s Settings) Apply(change Change) (Settings, error) {
	s = s.Normalized()
	if err := choose("keys_view", &s.KeysView, change.KeysView, keysViews); err != nil {
		return Settings{}, err
	}
	if err := s.Look.apply("", change.LookChange); err != nil {
		return Settings{}, err
	}
	if change.Key != nil {
		if err := s.Key.apply("key.", *change.Key); err != nil {
			return Settings{}, err
		}
	}
	return s, nil
}

func (l *Look) apply(prefix string, change LookChange) error {
	if err := choose(prefix+"density", &l.Density, change.Density, densities); err != nil {
		return err
	}
	if err := choose(prefix+"text_size", &l.TextSize, change.TextSize, textSizes); err != nil {
		return err
	}
	return choose(prefix+"width", &l.Width, change.Width, widths)
}

func choose(field string, value, next *string, choices []string) error {
	if next == nil {
		return nil
	}
	if !slices.Contains(choices, *next) {
		return &InvalidChoiceError{Field: field, Value: *next, Choices: choices}
	}
	*value = *next
	return nil
}
