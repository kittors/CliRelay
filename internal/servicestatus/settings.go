// Package servicestatus answers what a portal user asks when a request fails:
// is it me or is it the service. It turns the outcomes the gateway already
// records into a verdict per upstream family, and, when the operator agrees,
// adds how much the account pools have left.
//
// What it says is meant for people outside the operator's team, so it names no
// account, no channel and no model, and gives shares instead of counts: how many
// requests or accounts the operator has is the operator's business.
package servicestatus

import (
	"errors"
	"strings"
	"time"
	"unicode/utf8"
)

// SettingKey is the tenant's runtime_settings row.
const SettingKey = "service-status"

// MaxNoticeRunes bounds the operator's message: it is a line on a status board,
// not an article.
const MaxNoticeRunes = 500

// ErrNoticeTooLong is returned for a notice over MaxNoticeRunes.
var ErrNoticeTooLong = errors.New("the notice is longer than 500 characters")

// Settings is what a tenant decides to show its portal users. The zero value
// shows nothing: publishing how the service is doing is the operator's choice.
type Settings struct {
	// Enabled publishes the health of each upstream family.
	Enabled bool `json:"enabled"`
	// ShowPools adds what is left of the account pools. It says more about the
	// operator's business than the health does, so it has a switch of its own.
	ShowPools bool `json:"show_pools"`
	// Notice is a message to the users, shown while it is not empty.
	Notice string `json:"notice"`
	// NoticeAt is when the notice was last changed.
	NoticeAt *time.Time `json:"notice_at,omitempty"`
}

// Change is a partial update: a nil field stays as it is.
type Change struct {
	Enabled   *bool   `json:"enabled"`
	ShowPools *bool   `json:"show_pools"`
	Notice    *string `json:"notice"`
}

// Apply returns s with the change made at now.
func (s Settings) Apply(change Change, now time.Time) (Settings, error) {
	if change.Enabled != nil {
		s.Enabled = *change.Enabled
	}
	if change.ShowPools != nil {
		s.ShowPools = *change.ShowPools
	}
	if change.Notice != nil {
		notice := strings.TrimSpace(*change.Notice)
		if utf8.RuneCountInString(notice) > MaxNoticeRunes {
			return Settings{}, ErrNoticeTooLong
		}
		if notice != s.Notice {
			s.Notice, s.NoticeAt = notice, nil
			if notice != "" {
				at := now.UTC().Truncate(time.Second)
				s.NoticeAt = &at
			}
		}
	}
	return s, nil
}
