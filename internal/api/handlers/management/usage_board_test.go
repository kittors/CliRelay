package management

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/identity"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/management/aiaccountstatus"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/usage"
	coreauth "github.com/router-for-me/CLIProxyAPI/v6/sdk/cliproxy/auth"
)

func usageBoardRouter(h *Handler, tenant string) *gin.Engine {
	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.Use(func(c *gin.Context) {
		c.Set(managementPrincipalKey, identity.Principal{EffectiveTenant: identity.Tenant{ID: tenant}})
	})
	router.GET("/ai-accounts/usage-board", h.GetAIAccountUsageBoard)
	router.GET("/usage/daily-consumers", h.GetDailyConsumers)
	return router
}

func getUsageBoard(t *testing.T, router *gin.Engine, path string, into any) string {
	t.Helper()
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET %s: %d %s", path, rec.Code, rec.Body.String())
	}
	if err := json.Unmarshal(rec.Body.Bytes(), into); err != nil {
		t.Fatal(err)
	}
	return rec.Body.String()
}

func TestUsageBoardOnStoredData(t *testing.T) {
	initAlertSourcesDB(t)
	const tenant = "tenant-board"
	now := time.Now().UTC().Truncate(time.Second)
	reset := now.Add(48 * time.Hour)

	manager := coreauth.NewManager(nil, nil, nil)
	register := func(auth *coreauth.Auth) string {
		t.Helper()
		auth.TenantID, auth.Provider = tenant, "codex"
		if _, err := manager.Register(context.Background(), auth); err != nil {
			t.Fatal(err)
		}
		return usage.ResolveAuthSubjectIdentity(auth).ID
	}
	member := func(name string) map[string]any {
		return map[string]any{"account_id": "acct-" + name, "chatgpt_user_id": "user-" + name}
	}
	subject := register(&coreauth.Auth{ID: "codex-b", Label: "b", Status: coreauth.StatusActive, Metadata: member("b")})
	// The same account signed in twice is one row, on while either copy is.
	if again := register(&coreauth.Auth{ID: "codex-b-2", Label: "b", Status: coreauth.StatusDisabled, Disabled: true, Metadata: member("b")}); again != subject {
		t.Fatalf("two sign-ins of one account resolve to %s and %s", subject, again)
	}
	register(&coreauth.Auth{ID: "codex-a", Label: "a", Status: coreauth.StatusActive, Metadata: member("a")})
	register(&coreauth.Auth{ID: "codex-key", Label: "a key", Status: coreauth.StatusActive, Attributes: map[string]string{"api_key": "sk-never-in-a-board"}})

	for _, step := range []struct {
		ago  time.Duration
		left float64
	}{{2 * time.Hour, 80}, {time.Minute, 72}} {
		if err := usage.RecordAIAccountSubjectQuotaPoints(subject, "codex", []usage.QuotaSnapshotPoint{{
			RecordedAt: now.Add(-step.ago), Provider: "codex", QuotaKey: "code_week", QuotaLabel: "Weekly",
			Percent: ptr(step.left), ResetAt: &reset, WindowSeconds: 604800,
		}}); err != nil {
			t.Fatal(err)
		}
	}
	checked := now.Add(-time.Minute)
	if err := usage.UpsertAIAccountSubjectStatus(usage.AIAccountSubjectStatusRecord{
		AuthSubjectID: subject, Provider: "codex", PlanType: "pro", UpstreamCheckedAt: &checked,
		Quotas: []usage.QuotaWindowDTO{{QuotaKey: "code_week", QuotaLabel: "Weekly", Percent: ptr(72.0), ResetAt: &reset, WindowSeconds: 604800}},
	}); err != nil {
		t.Fatal(err)
	}

	router := usageBoardRouter(&Handler{authManager: manager}, tenant)
	var board aiaccountstatus.UsageBoard
	body := getUsageBoard(t, router, "/ai-accounts/usage-board", &board)
	if strings.Contains(body, "sk-never-in-a-board") {
		t.Fatalf("the board carries a key: %s", body)
	}
	if len(board.Days) != usageBoardDefaultDays || len(board.Accounts) != 2 || board.Accounts[0].Name != "a" || board.Accounts[1].Name != "b" {
		t.Fatalf("board = %+v, want the two signed-in accounts by name over %d days", board, usageBoardDefaultDays)
	}
	account := board.Accounts[1]
	if account.Disabled || account.Plan != "pro" || len(account.Windows) != 1 || len(account.Windows[0].Periods) != 1 || *account.Windows[0].Periods[0].UsedPercent != 28 {
		t.Fatalf("account = %+v, want 28%% of its running week used", account)
	}

	// One account by its subject, with its whole history; a stranger's is not there.
	for asked, want := range map[string]int{subject: 1, "authsub_somebody_else": 0} {
		var one aiaccountstatus.UsageBoard
		getUsageBoard(t, router, "/ai-accounts/usage-board?view=overview&days=90&account="+asked, &one)
		if len(one.Accounts) != want || len(one.Days) != 90 || (want == 1 && one.Accounts[0].Subject != subject) {
			t.Errorf("account %q: %d accounts over %d days, want %d over 90", asked, len(one.Accounts), len(one.Days), want)
		}
	}
	// The overview is cached apart from the full board.
	var overview aiaccountstatus.UsageBoard
	if getUsageBoard(t, router, "/ai-accounts/usage-board?view=overview", &overview); len(overview.Accounts) != 2 {
		t.Errorf("overview lists %d accounts, want 2", len(overview.Accounts))
	}

	// Another tenant has no accounts, and does not get the cached answer.
	var other aiaccountstatus.UsageBoard
	if body := getUsageBoard(t, usageBoardRouter(&Handler{authManager: manager}, "tenant-without-accounts"), "/ai-accounts/usage-board", &other); !strings.Contains(body, `"accounts":[]`) {
		t.Fatalf("other tenant: %s, want an empty list", body)
	}
}

func TestUsageBoardDayRange(t *testing.T) {
	initAlertSourcesDB(t)
	router := usageBoardRouter(&Handler{authManager: coreauth.NewManager(nil, nil, nil)}, "tenant-board")
	for query, want := range map[string]int{"": 14, "?days=7": 7, "?days=0": 14, "?days=-3": 14, "?days=x": 14, "?days=9999": 90} {
		var board aiaccountstatus.UsageBoard
		var consumers consumerDaysResponse
		getUsageBoard(t, router, "/ai-accounts/usage-board"+query, &board)
		body := getUsageBoard(t, router, "/usage/daily-consumers"+query, &consumers)
		if len(board.Days) != want || len(consumers.Days) != want {
			t.Errorf("%q covers %d and %d days, want %d", query, len(board.Days), len(consumers.Days), want)
		}
		if !strings.Contains(body, `"rows":[]`) || !strings.Contains(body, `"consumers":[]`) {
			t.Errorf("%q: %s, want empty lists, not null", query, body)
		}
	}
}

func TestUsageBoardFailureIsAPlain500(t *testing.T) {
	gin.SetMode(gin.TestMode)
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	writeUsageBoardFailure(c, "usage board", context.DeadlineExceeded)
	if rec.Code != http.StatusInternalServerError || !strings.Contains(rec.Body.String(), "usage_board_failed") || strings.Contains(rec.Body.String(), "deadline") {
		t.Fatalf("failure = %d %s", rec.Code, rec.Body.String())
	}
}

func TestUsageBoardRoutesAreTenantScoped(t *testing.T) {
	operator := identity.Principal{EffectiveTenant: identity.Tenant{ID: "tenant-potato"}, HomeTenant: identity.Tenant{ID: "tenant-potato"}}
	for path, permission := range map[string]string{
		"/v0/management/ai-accounts/usage-board": "auth_files.read",
		"/v0/management/usage/daily-consumers":   "monitor.read",
	} {
		if !isTenantScopedManagementPath(path) || deniesTenantResourceScope(operator, path) {
			t.Errorf("a business tenant must reach %s", path)
		}
		if got := permissionForManagementRequest(http.MethodGet, path); got != permission {
			t.Errorf("%s needs %q, want %q", path, got, permission)
		}
	}
}
