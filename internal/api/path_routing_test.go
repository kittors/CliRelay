package api

import (
	"path/filepath"
	"testing"

	"github.com/router-for-me/CLIProxyAPI/v6/internal/config"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/identity"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/usage"
	cliproxyauth "github.com/router-for-me/CLIProxyAPI/v6/sdk/cliproxy/auth"
)

// A path route may be deeper than one segment. The addresses of the removed CC
// Switch presets ("/<group>/cs_<token>") live on as such routes.
func TestResolvePathRouteContextUsesNestedPathRoute(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "usage.db")
	if err := usage.InitDB(dbPath, config.RequestLogStorageConfig{}, nil); err != nil {
		t.Fatalf("usage.InitDB() error = %v", err)
	}
	defer usage.CloseDB()

	routing := config.RoutingConfig{
		ChannelGroups: []config.RoutingChannelGroup{{Name: "kimi+code"}},
		PathRoutes:    []config.RoutingPathRoute{{Path: "/kimi-code/cs_opus", Group: "kimi+code", StripPrefix: true}},
	}
	if err := usage.UpsertRoutingConfig(routing); err != nil {
		t.Fatalf("UpsertRoutingConfig() error = %v", err)
	}
	authManager := cliproxyauth.NewManager(nil, nil, nil)
	authManager.SetConfig(&config.Config{Routing: routing})

	route, ok := resolvePathRouteContext(&config.Config{}, authManager, identity.SystemTenantID, "/kimi-code/cs_opus")
	if !ok || route == nil {
		t.Fatal("resolvePathRouteContext() did not resolve the nested path route")
	}
	if route.Group != "kimi+code" || route.RoutePath != "/kimi-code/cs_opus" || route.Fallback != "none" {
		t.Fatalf("route = %#v, want group kimi+code on /kimi-code/cs_opus without fallback", route)
	}
	if unknown, ok := resolvePathRouteContext(&config.Config{}, authManager, identity.SystemTenantID, "/kimi-code/cs_other"); ok {
		t.Fatalf("resolvePathRouteContext() resolved an unknown path to %#v", unknown)
	}
}
