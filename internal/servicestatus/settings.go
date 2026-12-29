// Package servicestatus answers what a portal user asks when a request fails:
// is it me or is it the service. It turns the outcomes the gateway already
// records into a verdict per upstream family, and, when the operator agrees,
// adds how much the account pools have left.
//
// What it says is meant for people outside the operator's team, so it names no
// account, no channel and no model, and gives shares instead of counts: how many
// requests or accounts the operator has is the operator's business.
package servicestatus

// SettingKey is the tenant's runtime_settings row.
const SettingKey = "service-status"

// Settings is what the tenant published until 2026-12-29: the status itself, and
// what is left of the account pools. Both are switches of package portalaccess
// now, and only read here for a tenant whose row there does not say it yet. The
// row also held the notice, which package announcement has taken over.
type Settings struct {
	Enabled   bool `json:"enabled"`
	ShowPools bool `json:"show_pools"`
}
