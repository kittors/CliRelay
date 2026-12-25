package requestdispatch

import (
	"context"
	"testing"

	sdkrouting "github.com/router-for-me/CLIProxyAPI/v6/sdk/routing"
)

func TestResolveRequestDetails_RouteGroupRejectsConflictingModelPrefix(t *testing.T) {
	ctx := sdkrouting.WithPathRouteContext(context.Background(), &sdkrouting.PathRouteContext{
		RoutePath: "/pro",
		Group:     "pro",
		Fallback:  "none",
	})

	_, _, errMsg := ResolveRequestDetails(ctx, "free/gpt-5")
	if errMsg == nil {
		t.Fatal("expected model_prefix_conflict error")
	}
	if errMsg.StatusCode != 400 {
		t.Fatalf("status = %d, want 400", errMsg.StatusCode)
	}
}
