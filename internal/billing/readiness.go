package billing

import (
	"context"
	"strings"
)

// MissingStep is what a tenant still has to do before its portal users can buy
// a plan, or "" once they can.
type MissingStep string

const (
	// MissingSwitch: self-service payment is off.
	MissingSwitch MissingStep = "switch"
	// MissingChannel: no way to pay is set up.
	MissingChannel MissingStep = "channel"
	// MissingPlan: there is no plan on offer.
	MissingPlan MissingStep = "plan"
	// MissingBinding: no plan is assigned to a portal user or one of their keys.
	MissingBinding MissingStep = "binding"
)

// PortalMissing returns the first step still missing for the portal user, or,
// for "", for every one of the tenant's.
func (s *Service) PortalMissing(ctx context.Context, tenantID, endUserID string) (MissingStep, error) {
	settings, _, err := s.store.GetSettings(ctx, tenantID)
	if err != nil {
		return "", err
	}
	if !settings.Enabled {
		return MissingSwitch, nil
	}
	if len(settings.EnabledChannels()) == 0 {
		return MissingChannel, nil
	}
	plans, err := s.store.ListPlans(ctx, tenantID, true)
	if err != nil {
		return "", err
	}
	if len(plans) == 0 {
		return MissingPlan, nil
	}
	planByID := make(map[string]Plan, len(plans))
	for _, plan := range plans {
		planByID[plan.ID] = plan
	}
	bindings, err := s.store.ListBindings(ctx, tenantID)
	if err != nil {
		return "", err
	}
	for _, binding := range bindings {
		owner := strings.TrimSpace(binding.EndUserID)
		if !binding.Enabled || owner == "" || (endUserID != "" && owner != endUserID) || len(resolveBindingPlans(binding, planByID)) == 0 {
			continue
		}
		if s.lookupTargetMeta(ctx, tenantID, binding.TargetKind, binding.TargetID).Active {
			return "", nil
		}
	}
	return MissingBinding, nil
}
