package billing

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/google/uuid"
)

func TestSearchTargetsPaginationSearchAndSecurity(t *testing.T) {
	t.Parallel()
	db := openBillingTestDB(t)
	tenantA := "00000000-0000-0000-0000-000000000001"
	tenantB := "00000000-0000-0000-0000-000000000002"

	userA1, keyA1 := seedUserAndKey(t, db, tenantA, "yuanwei2", "袁蔚", 0, "曹俊涛", "sk-b1SECRET_MID_99998o1")
	_, _ = seedUserAndKey(t, db, tenantA, "zhangjb", "张军宝", 0, "贺浩然", "sk-a3MIDDLE_HIDDEN_8wr")
	_, _ = seedUserAndKey(t, db, tenantB, "other_user", "异租户用户", 0, "异租户Key", "sk-zzOTHER_TENANT_1234")

	// Disabled key & soft-deleted key must be excluded from list search,
	// while exact target_id lookup still resolves the disabled key for edit modals.
	disabledKeyID := uuid.NewString()
	if _, err := db.Exec(`
		INSERT INTO api_keys (key, tenant_id, id, name, disabled, end_user_id, is_default, access_policy)
		VALUES ('sk-d1DISABLED_SECRET_0001', ?, ?, '已停用Key', 1, ?, 0, '{}')
	`, tenantA, disabledKeyID, userA1); err != nil {
		t.Fatalf("insert disabled key: %v", err)
	}
	deletedKeyID := uuid.NewString()
	if _, err := db.Exec(`
		INSERT INTO api_keys (key, tenant_id, id, name, disabled, end_user_id, is_default, access_policy)
		VALUES ('sk-deleted-0001', ?, ?, '已删除Key', 0, ?, 0, '{}')
	`, tenantA, deletedKeyID, userA1); err != nil {
		t.Fatalf("insert deleted key: %v", err)
	}

	// Disabled end-user excluded from active list, still resolvable by target_id.
	disabledUserID := uuid.NewString()
	if _, err := db.Exec(`
		INSERT INTO end_users (id, tenant_id, username, username_normalized, display_name, status)
		VALUES (?, ?, 'inactive_u', 'inactive_u', '停用账号', 'disabled')
	`, disabledUserID, tenantA); err != nil {
		t.Fatalf("insert disabled user: %v", err)
	}

	// Seed extra keys to exercise multi-page deterministic pagination.
	for i := range 15 {
		if _, err := db.Exec(`
			INSERT INTO api_keys (key, tenant_id, id, name, disabled, end_user_id, is_default, access_policy)
			VALUES (?, ?, ?, ?, 0, ?, 0, '{}')
		`, fmt.Sprintf("sk-p%02dEXTRA_SECRET_%04d", i, i), tenantA, uuid.NewString(), fmt.Sprintf("BatchKey_%02d", i), userA1); err != nil {
			t.Fatalf("insert batch key %d: %v", i, err)
		}
	}

	svc := NewService(ServiceOptions{Store: NewStore(db)})
	ctx := context.Background()

	// 1. Pagination across 17 active tenant-A keys (page size 10 -> 10 + 7, no duplicates).
	p1, err := svc.SearchTargets(ctx, tenantA, TargetFilter{Kind: TargetKindAPIKey, Page: 1, Size: 10})
	if err != nil {
		t.Fatalf("page 1: %v", err)
	}
	if p1.Total != 17 || len(p1.Items) != 10 || !p1.HasMore {
		t.Fatalf("unexpected page 1: total=%d len=%d has_more=%v", p1.Total, len(p1.Items), p1.HasMore)
	}
	p2, err := svc.SearchTargets(ctx, tenantA, TargetFilter{Kind: TargetKindAPIKey, Page: 2, Size: 10})
	if err != nil {
		t.Fatalf("page 2: %v", err)
	}
	if p2.Total != 17 || len(p2.Items) != 7 || p2.HasMore {
		t.Fatalf("unexpected page 2: total=%d len=%d has_more=%v", p2.Total, len(p2.Items), p2.HasMore)
	}
	seenIDs := make(map[string]struct{}, 17)
	for _, it := range append(p1.Items, p2.Items...) {
		if _, dup := seenIDs[it.TargetID]; dup {
			t.Fatalf("duplicate target across pages: %s", it.TargetID)
		}
		seenIDs[it.TargetID] = struct{}{}
		if strings.Contains(it.KeyMasked, "SECRET") || strings.Contains(it.KeyMasked, "HIDDEN") {
			t.Fatalf("leaked plaintext secret in masked field: %+v", it)
		}
	}

	// 2. Multi-token & pasted-mask search matches owner + key + suffix, never middle secret.
	for _, q := range []string{"袁蔚 曹俊涛", "袁蔚 / 曹俊涛 (sk-b1•••••••••8o1)", "sk-b1****8o1", "yuanwei2 8o1"} {
		res, err := svc.SearchTargets(ctx, tenantA, TargetFilter{Kind: TargetKindAPIKey, Search: q})
		if err != nil {
			t.Fatalf("search %q: %v", q, err)
		}
		if res.Total != 1 || res.Items[0].TargetID != keyA1 {
			t.Fatalf("search %q expected keyA1, got %+v", q, res)
		}
	}

	// Security: middle secret substring must NOT match.
	secretProbe, err := svc.SearchTargets(ctx, tenantA, TargetFilter{Kind: TargetKindAPIKey, Search: "SECRET_MID_9999"})
	if err != nil {
		t.Fatalf("secret probe: %v", err)
	}
	if secretProbe.Total != 0 {
		t.Fatalf("middle secret probe must return 0 matches, got %+v", secretProbe)
	}

	// LIKE wildcard escaping: literal "_" in "BatchKey_01" must not act as single-char wildcard for "%".
	wildProbe, err := svc.SearchTargets(ctx, tenantA, TargetFilter{Kind: TargetKindAPIKey, Search: "%"})
	if err != nil {
		t.Fatalf("wildcard probe: %v", err)
	}
	if wildProbe.Total != 0 {
		t.Fatalf("literal %% probe must return 0 matches, got %d", wildProbe.Total)
	}

	// 3. Tenant isolation: tenant B records never leak into tenant A.
	otherRes, err := svc.SearchTargets(ctx, tenantA, TargetFilter{Kind: TargetKindAPIKey, Search: "异租户"})
	if err != nil || otherRes.Total != 0 {
		t.Fatalf("tenant isolation violated: err=%v res=%+v", err, otherRes)
	}

	// 4. Exact target_id lookup resolves disabled items cleanly and ignores invalid UUID for end_user.
	exactKey, err := svc.SearchTargets(ctx, tenantA, TargetFilter{Kind: TargetKindAPIKey, TargetID: disabledKeyID})
	if err != nil || len(exactKey.Items) != 1 || exactKey.Items[0].Active {
		t.Fatalf("expected inactive disabled key on exact lookup, got err=%v res=%+v", err, exactKey)
	}
	exactUser, err := svc.SearchTargets(ctx, tenantA, TargetFilter{Kind: TargetKindEndUser, TargetID: disabledUserID})
	if err != nil || len(exactUser.Items) != 1 || exactUser.Items[0].Active {
		t.Fatalf("expected inactive disabled user on exact lookup, got err=%v res=%+v", err, exactUser)
	}
	badUUID, err := svc.SearchTargets(ctx, tenantA, TargetFilter{Kind: TargetKindEndUser, TargetID: "not-a-uuid"})
	if err != nil || len(badUUID.Items) != 0 {
		t.Fatalf("expected empty result for invalid user uuid, got err=%v res=%+v", err, badUUID)
	}

	// 5. End-user list & search excludes disabled user and isolates tenant.
	euRes, err := svc.SearchTargets(ctx, tenantA, TargetFilter{Kind: TargetKindEndUser, Search: "yuanwei"})
	if err != nil || euRes.Total != 1 || euRes.Items[0].TargetID != userA1 {
		t.Fatalf("unexpected end_user search: err=%v res=%+v", err, euRes)
	}

	// 6. Invalid kind fails with FieldError.
	if _, err := svc.SearchTargets(ctx, tenantA, TargetFilter{Kind: TargetKind("bogus")}); err == nil {
		t.Fatalf("expected error for invalid kind")
	}
}
