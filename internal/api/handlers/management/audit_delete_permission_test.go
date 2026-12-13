package management

import (
	"database/sql"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/identity"
	_ "modernc.org/sqlite"
)

func TestAuditDeleteRequiresPlatformAuditDeleteNotRead(t *testing.T) {
	gin.SetMode(gin.TestMode)

	dsn := fmt.Sprintf("file:audit_delete_perm_%d?mode=memory&cache=shared", time.Now().UnixNano())
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	if _, err = db.Exec(`CREATE TABLE audit_logs (id INTEGER PRIMARY KEY, tenant_id TEXT NOT NULL)`); err != nil {
		t.Fatalf("create audit_logs: %v", err)
	}
	if _, err = db.Exec(`INSERT INTO audit_logs (id, tenant_id) VALUES (1, 'tenant-a'), (2, 'tenant-b')`); err != nil {
		t.Fatalf("seed audit_logs: %v", err)
	}

	h := &Handler{identityService: identity.NewService(db)}
	readOnlyPlatformActor := identity.Principal{
		PlatformAdmin:   false,
		EffectiveTenant: identity.Tenant{ID: "tenant-a"},
		Permissions: map[string]bool{
			"tenant.audit.delete": true,
			"platform.audit.read": true,
		},
	}

	// Attempting to delete another tenant's audit row with only platform.audit.read must fail with 404.
	{
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodDelete, "/v0/management/audit-logs/2", nil)
		c.Params = gin.Params{{Key: "id", Value: "2"}}
		c.Set(managementPrincipalKey, readOnlyPlatformActor)
		h.DeleteAuditLog(c)
		if rec.Code != http.StatusNotFound {
			t.Fatalf("DeleteAuditLog cross-tenant status = %d, want 404", rec.Code)
		}
	}

	// Clearing audit logs with only platform.audit.read must only delete tenant-a's row, leaving tenant-b intact.
	{
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodDelete, "/v0/management/audit-logs", nil)
		c.Set(managementPrincipalKey, readOnlyPlatformActor)
		h.ClearAuditLogs(c)
		if rec.Code != http.StatusOK {
			t.Fatalf("ClearAuditLogs status = %d, want 200", rec.Code)
		}
	}

	var remainingTenantB int
	if err = db.QueryRow(`SELECT COUNT(*) FROM audit_logs WHERE tenant_id = 'tenant-b'`).Scan(&remainingTenantB); err != nil {
		t.Fatalf("count tenant-b rows: %v", err)
	}
	if remainingTenantB != 1 {
		t.Fatalf("tenant-b audit logs deleted without platform.audit.delete: remaining=%d, want 1", remainingTenantB)
	}
}
