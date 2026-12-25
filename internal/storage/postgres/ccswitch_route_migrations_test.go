package postgres

import (
	"context"
	"encoding/json"
	"os"
	"reflect"
	"strings"
	"testing"
)

// The migration is replayed under a throwaway version, because the shipped one
// has already run by the time the fixture has presets to convert.
func TestCcSwitchRoutesBecomePathRoutes(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("CLIRELAY_POSTGRES_TEST_DSN"))
	if dsn == "" {
		t.Skip("CLIRELAY_POSTGRES_TEST_DSN is not set")
	}
	ctx := context.Background()
	db := newDisposableMigratedDB(t, ctx, dsn, "ccswitch_routes")

	const (
		withRoutes    = "00000000-0000-0000-0000-0000000000a1"
		withoutRoutes = "00000000-0000-0000-0000-0000000000a2"
		noRouting     = "00000000-0000-0000-0000-0000000000a3"
		noPresets     = "00000000-0000-0000-0000-0000000000a4"
	)
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := db.ExecContext(ctx, query, args...); err != nil {
			t.Fatalf("seed: %v", err)
		}
	}
	for i, tenant := range []string{withRoutes, withoutRoutes, noRouting, noPresets} {
		exec(`INSERT INTO tenants (id, slug, name, type, expires_at) VALUES ($1, $2, $2, 'standard', now() + interval '1 day')`, tenant, "tenant-"+string(rune('a'+i)))
	}
	routing := func(tenant, payload string) {
		t.Helper()
		exec(`INSERT INTO routing_config (tenant_id, id, payload, updated_at, version) VALUES ($1, 1, $2, 'before', 4)`, tenant, payload)
	}
	const untouched = `{"strategy":"round-robin","channel-groups":[{"name":"team"}]}`
	routing(withRoutes, `{"strategy":"session-sticky","include-default-group":true,
		"channel-groups":[{"name":"default"},{"name":"deepseek+chatgpt","allowed-models":["gpt-6.1-sol"]}],
		"path-routes":[{"path":"/chatgpt","group":"deepseek+chatgpt","strip-prefix":true,"fallback":"default"},
			{"path":"/kept/cs_taken","group":"default","fallback":"none"}]}`)
	routing(withoutRoutes, `{"channel-groups":[{"name":"team"}]}`)
	routing(noPresets, untouched)

	preset := func(tenant, id, routePath, groups string) {
		t.Helper()
		exec(`INSERT INTO ccswitch_import_configs (tenant_id, id, client_type, provider_name, default_model, allowed_channel_groups, route_path)
			VALUES ($1, $2, 'codex', 'preset', 'gpt-6.1-sol', $3, $4)`, tenant, id, groups, routePath)
	}
	preset(withRoutes, "b", "/deepseek-chatgpt/cs_b", `["deepseek+chatgpt"]`)
	preset(withRoutes, "a", "/deepseek-chatgpt/cs_a", `["deepseek+chatgpt","default"]`)
	preset(withRoutes, "taken", "/kept/cs_taken", `["deepseek+chatgpt"]`)
	preset(withRoutes, "gone", "/gone/cs_gone", `["gone"]`)
	preset(withRoutes, "ungrouped", "/ungrouped/cs_x", `[]`)
	preset(withRoutes, "unrouted", "", `["deepseek+chatgpt"]`)
	preset(withoutRoutes, "a", "/team/cs_a", `["team"]`)
	preset(noRouting, "a", "/team/cs_a", `["team"]`)

	replay := func(version string) {
		t.Helper()
		if err := ApplyMigrations(ctx, db, []Migration{{Version: version, SQL: ccSwitchRoutesToPathRoutesSQL}}); err != nil {
			t.Fatalf("replay migration: %v", err)
		}
	}
	type route struct {
		Path        string `json:"path"`
		Group       string `json:"group"`
		StripPrefix bool   `json:"strip-prefix"`
		Fallback    string `json:"fallback"`
	}
	read := func(tenant string) (payload map[string]json.RawMessage, routes []route, version int64) {
		t.Helper()
		var raw string
		if err := db.QueryRowContext(ctx, `SELECT payload, version FROM routing_config WHERE tenant_id = $1 AND id = 1`, tenant).Scan(&raw, &version); err != nil {
			t.Fatalf("read routing of %s: %v", tenant, err)
		}
		if err := json.Unmarshal([]byte(raw), &payload); err != nil {
			t.Fatalf("decode routing of %s: %v", tenant, err)
		}
		if encoded, ok := payload["path-routes"]; ok {
			if err := json.Unmarshal(encoded, &routes); err != nil {
				t.Fatalf("decode path routes of %s: %v", tenant, err)
			}
		}
		return payload, routes, version
	}

	// Twice: the second run finds every path taken and must change nothing.
	replay("test_replay_ccswitch_routes_1")
	replay("test_replay_ccswitch_routes_2")

	payload, routes, version := read(withRoutes)
	want := []route{
		{Path: "/chatgpt", Group: "deepseek+chatgpt", StripPrefix: true, Fallback: "default"},
		{Path: "/kept/cs_taken", Group: "default", Fallback: "none"},
		{Path: "/deepseek-chatgpt/cs_a", Group: "deepseek+chatgpt", StripPrefix: true, Fallback: "none"},
		{Path: "/deepseek-chatgpt/cs_b", Group: "deepseek+chatgpt", StripPrefix: true, Fallback: "none"},
	}
	if !reflect.DeepEqual(routes, want) {
		t.Fatalf("path routes = %#v, want %#v", routes, want)
	}
	if version != 5 {
		t.Fatalf("version = %d, want one bump to 5", version)
	}
	if string(payload["strategy"]) != `"session-sticky"` || !strings.Contains(string(payload["channel-groups"]), "gpt-6.1-sol") {
		t.Fatalf("the rest of the routing config changed: %s", payload)
	}

	if _, routes, _ = read(withoutRoutes); !reflect.DeepEqual(routes, []route{{Path: "/team/cs_a", Group: "team", StripPrefix: true, Fallback: "none"}}) {
		t.Fatalf("path routes of a tenant that had none = %#v", routes)
	}

	var raw string
	if err := db.QueryRowContext(ctx, `SELECT payload FROM routing_config WHERE tenant_id = $1`, noPresets).Scan(&raw); err != nil || raw != untouched {
		t.Fatalf("routing of a tenant without presets = %q (%v), want it untouched", raw, err)
	}
	var routingRows, presets int
	if err := db.QueryRowContext(ctx, `SELECT (SELECT count(*) FROM routing_config WHERE tenant_id = $1), (SELECT count(*) FROM ccswitch_import_configs)`, noRouting).Scan(&routingRows, &presets); err != nil {
		t.Fatal(err)
	}
	if routingRows != 0 || presets != 8 {
		t.Fatalf("routing rows of a tenant without routing = %d, presets = %d; want 0 and all 8 kept", routingRows, presets)
	}
}
