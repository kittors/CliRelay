package handlers

import (
	"encoding/json"
	"fmt"
	"slices"

	"github.com/router-for-me/CLIProxyAPI/v6/sdk/cliproxy/routetrace"
)

// forOutputLimit skips members that cannot serve a request with a small explicit
// output limit. The original request is left unchanged for every other member.
func (p *VirtualModelPlan) forOutputLimit(raw []byte) *VirtualModelPlan {
	if !slices.ContainsFunc(p.Members, func(member VirtualModelMember) bool {
		return member.Skip == "" && member.MinOutputTokens > 0
	}) {
		return p
	}
	var body map[string]json.RawMessage
	if json.Unmarshal(raw, &body) != nil {
		return p
	}
	limit := 0
	for _, field := range []string{"max_tokens", "max_completion_tokens", "max_output_tokens"} {
		var value int
		if json.Unmarshal(body[field], &value) == nil && value > 0 && (limit == 0 || value < limit) {
			limit = value
		}
	}
	if limit == 0 {
		return p
	}
	var filtered *VirtualModelPlan
	for i, member := range p.Members {
		if member.Skip != "" || member.MinOutputTokens <= limit {
			continue
		}
		if filtered == nil {
			copy := *p
			copy.Members = slices.Clone(p.Members)
			filtered = &copy
		}
		filtered.Members[i].Skip = routetrace.MemberNotAllowed
		filtered.Members[i].Detail = fmt.Sprintf("output limit is below member minimum of %d tokens", member.MinOutputTokens)
	}
	if filtered == nil {
		return p
	}
	return filtered
}
