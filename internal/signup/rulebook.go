package signup

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/google/uuid"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/configsync"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/usage"
)

// RulebookKey is the runtime_settings row with the templates a tenant changed or
// added. What is not in it is as it came.
const RulebookKey = "portal-invite-rules"

const (
	maxTemplates    = 50
	maxTemplateName = 60
)

// Template is a set of terms with a name, to choose from.
type Template struct {
	ID string `json:"id"`
	// Name is empty for a built-in template nobody renamed: the panel has its
	// name in every language.
	Name  string `json:"name"`
	Terms Terms  `json:"terms"`
}

// TemplateView is a template and where it comes from.
type TemplateView struct {
	Template
	Builtin  bool `json:"builtin"`
	Modified bool `json:"modified"`
}

// KindView is a moment or a reward as the form needs it.
type KindView struct {
	ID     string  `json:"id"`
	Fields []Field `json:"fields"`
	Ready  bool    `json:"ready"`
	Needs  string  `json:"needs"`
}

// Rulebook is everything the rules page shows.
type Rulebook struct {
	Triggers  []KindView     `json:"triggers"`
	Rewards   []KindView     `json:"rewards"`
	Templates []TemplateView `json:"templates"`
	// Selected is the template the users' own codes go by.
	Selected string `json:"selected"`
}

func isBuiltin(id string) bool {
	return slices.ContainsFunc(builtinTemplates(), func(t Template) bool { return t.ID == id })
}

type rulebookRow struct {
	Templates []Template `json:"templates"`
}

func loadRulebook(ctx context.Context, tenantID string) (rulebookRow, int64, error) {
	var row rulebookRow
	if !usage.ConfigStoreAvailable() {
		return row, 0, nil
	}
	payload, version, ok, err := usage.LoadRuntimeSettingForTenantContext(ctx, tenantID, RulebookKey)
	if err != nil || !ok {
		return row, 0, err
	}
	if json.Unmarshal(payload, &row) != nil {
		return rulebookRow{}, version, nil
	}
	return row, version, nil
}

// templates lists the built-in ones first, with the tenant's changes, and then
// its own in the order they were made.
func (r rulebookRow) templates() []TemplateView {
	builtins := builtinTemplates()
	out := make([]TemplateView, 0, len(builtins)+len(r.Templates))
	for _, template := range builtins {
		view := TemplateView{Template: template, Builtin: true}
		if at := r.index(template.ID); at >= 0 {
			view.Template, view.Modified = r.Templates[at], true
		}
		out = append(out, view)
	}
	for _, template := range r.Templates {
		if !isBuiltin(template.ID) {
			out = append(out, TemplateView{Template: template})
		}
	}
	return out
}

func (r rulebookRow) index(id string) int {
	return slices.IndexFunc(r.Templates, func(t Template) bool { return t.ID == id })
}

// pick finds the template by id; one that is gone gives way to the default.
func (r rulebookRow) pick(id string) TemplateView {
	templates := r.templates()
	if at := slices.IndexFunc(templates, func(t TemplateView) bool { return t.ID == id }); at >= 0 {
		return templates[at]
	}
	return templates[0]
}

// Rulebook reads the tenant's templates and the kinds they are made of.
func (s *Service) Rulebook(ctx context.Context, tenantID string) (Rulebook, error) {
	if !s.usable() {
		return Rulebook{}, ErrUnavailable
	}
	settings, _, err := LoadSettings(ctx, tenantID)
	if err != nil {
		return Rulebook{}, err
	}
	row, _, err := loadRulebook(ctx, tenantID)
	if err != nil {
		return Rulebook{}, err
	}
	out := Rulebook{Templates: row.templates(), Selected: row.pick(settings.InviteTemplate).ID}
	for _, trigger := range s.catalog.Triggers {
		view, err := s.kindView(ctx, tenantID, trigger.ID, trigger.Fields, trigger.Needs)
		if err != nil {
			return Rulebook{}, err
		}
		out.Triggers = append(out.Triggers, view)
	}
	for _, reward := range s.catalog.Rewards {
		view, err := s.kindView(ctx, tenantID, reward.ID, reward.Fields, "")
		if err != nil {
			return Rulebook{}, err
		}
		out.Rewards = append(out.Rewards, view)
	}
	return out, nil
}

func (s *Service) kindView(ctx context.Context, tenantID, id string, fields []Field, needs string) (KindView, error) {
	view := KindView{ID: id, Fields: fields, Needs: needs, Ready: true}
	if view.Fields == nil {
		view.Fields = []Field{}
	}
	if needs == NeedsPayments {
		settings, _, err := s.payments.GetSettings(ctx, tenantID)
		if err != nil {
			return KindView{}, err
		}
		view.Ready = settings.Enabled && len(settings.EnabledChannels()) > 0
	}
	return view, nil
}

// selectedTerms are what the codes of the tenant's users promise today.
func (s *Service) selectedTerms(ctx context.Context, tenantID string, settings Settings) (Terms, error) {
	row, _, err := loadRulebook(ctx, tenantID)
	if err != nil {
		return Terms{}, err
	}
	return row.pick(settings.InviteTemplate).Terms, nil
}

// SaveTemplate stores a template under its id, or as a new one without.
// Accounts that are already open keep the terms they signed up under.
func (s *Service) SaveTemplate(ctx context.Context, tenantID, id, name string, terms Terms) (string, error) {
	if !s.usable() {
		return "", ErrUnavailable
	}
	terms, err := s.catalog.Check(terms)
	if err != nil {
		return "", err
	}
	id, name = strings.TrimSpace(id), strings.TrimSpace(name)
	if len([]rune(name)) > maxTemplateName {
		return "", invalid("name", fmt.Sprintf("at most %d characters", maxTemplateName))
	}
	if name == "" && !isBuiltin(id) {
		return "", invalid("name", "required")
	}
	next := Template{ID: id, Name: name, Terms: terms}
	if id == "" {
		next.ID = uuid.NewString()
	}
	return next.ID, s.changeRulebook(ctx, tenantID, func(row *rulebookRow) error {
		switch at := row.index(next.ID); {
		case at >= 0:
			row.Templates[at] = next
		case id != "" && !isBuiltin(id):
			return ErrTemplateNotFound
		case len(row.Templates) >= maxTemplates:
			return invalid("templates", fmt.Sprintf("at most %d", maxTemplates))
		default:
			row.Templates = append(row.Templates, next)
		}
		return nil
	})
}

// RemoveTemplate deletes a template of the tenant's own, and puts a built-in one
// back to how it came. The one in use cannot be deleted: everybody's code would
// quietly promise something else.
func (s *Service) RemoveTemplate(ctx context.Context, tenantID, id string) error {
	if !s.usable() {
		return ErrUnavailable
	}
	settings, _, err := LoadSettings(ctx, tenantID)
	if err != nil {
		return err
	}
	return s.changeRulebook(ctx, tenantID, func(row *rulebookRow) error {
		at := row.index(id)
		switch {
		case isBuiltin(id) && at < 0:
			return nil
		case at < 0:
			return ErrTemplateNotFound
		case !isBuiltin(id) && settings.InviteTemplate == id:
			return ErrTemplateInUse
		}
		row.Templates = slices.Delete(row.Templates, at, at+1)
		return nil
	})
}

func (s *Service) changeRulebook(ctx context.Context, tenantID string, change func(*rulebookRow) error) error {
	_, err := swapSetting(ctx, tenantID, RulebookKey, loadRulebook, func(row rulebookRow) (rulebookRow, error) {
		err := change(&row)
		return row, err
	})
	return err
}

// swapSetting stores what change makes of a settings row, and does it again if
// someone else saved in between.
func swapSetting[T any](ctx context.Context, tenantID, key string, load func(context.Context, string) (T, int64, error), change func(T) (T, error)) (T, error) {
	var none T
	if !usage.ConfigStoreAvailable() {
		return none, ErrNotPersistent
	}
	var lastErr error
	for range saveAttempts {
		current, version, err := load(ctx, tenantID)
		if err != nil {
			return none, err
		}
		next, err := change(current)
		if err != nil {
			return none, err
		}
		if _, lastErr = usage.CompareAndSwapRuntimeSetting(ctx, tenantID, key, next, version); lastErr == nil {
			return next, nil
		}
		if !errors.Is(lastErr, configsync.ErrVersionConflict) {
			break
		}
	}
	return none, lastErr
}
