package management

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/config"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/enduser"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/usage"
	"github.com/router-for-me/CLIProxyAPI/v6/sdk/cliproxy/routetrace"
)

func insertPortalTestSession(t *testing.T, tenantID, endUserID, username, token string) {
	t.Helper()
	if _, err := usage.RuntimeDB().Exec(`
		INSERT INTO end_users (id, tenant_id, username, username_normalized, display_name, password_hash, status)
		VALUES (?, ?, ?, ?, ?, 'unused', 'active')
	`, endUserID, tenantID, username, strings.ToLower(username), username); err != nil {
		t.Fatalf("insert end user %s: %v", username, err)
	}
	sum := sha256.Sum256([]byte(token))
	if _, err := usage.RuntimeDB().Exec(`
		INSERT INTO end_user_sessions (
			id, end_user_id, tenant_id, access_token_hash, refresh_token_hash, access_expires_at, refresh_expires_at
		) VALUES (?, ?, ?, ?, ?, ?, ?)
	`, uuid.NewString(), endUserID, tenantID, hex.EncodeToString(sum[:]), uuid.NewString(),
		time.Now().UTC().Add(time.Hour), time.Now().UTC().Add(2*time.Hour)); err != nil {
		t.Fatalf("insert session for %s: %v", username, err)
	}
}

func querySingleLogID(t *testing.T, tenantID, apiKeyID string) int64 {
	t.Helper()
	res, err := usage.QueryLogs(usage.LogQueryParams{
		TenantID:  tenantID,
		APIKeyIDs: []string{apiKeyID},
		Days:      7,
		Page:      1,
		Size:      10,
	})
	if err != nil {
		t.Fatalf("QueryLogs(%s): %v", apiKeyID, err)
	}
	if len(res.Items) != 1 {
		t.Fatalf("QueryLogs(%s) count = %d, want 1", apiKeyID, len(res.Items))
	}
	return res.Items[0].ID
}

func callPublicLogContent(h *Handler, method, target string, body []byte, bearer string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	parts := strings.Split(strings.TrimPrefix(strings.Split(target, "?")[0], "/v0/management/public/usage/logs/"), "/")
	c.Params = gin.Params{{Key: "id", Value: parts[0]}}
	var req *http.Request
	if body != nil {
		req = httptest.NewRequest(method, target, bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
	} else {
		req = httptest.NewRequest(method, target, nil)
	}
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	c.Request = req
	h.UsageLogs().GetPublicLogContent(c)
	return rec
}

func TestGetPublicLogContent_RouteSummary(t *testing.T) {
	gin.SetMode(gin.TestMode)
	setupOwnedPublicUsageDB(t)
	prevEndUser := enduser.Default()
	t.Cleanup(func() { enduser.SetDefault(prevEndUser) })
	enduser.SetDefault(enduser.NewService(usage.RuntimeDB()))

	tenantID := uuid.NewString()
	if _, err := usage.RuntimeDB().Exec(`
		INSERT INTO tenants (id, status, type) VALUES (?, 'active', 'standard')
	`, tenantID); err != nil {
		t.Fatalf("insert tenant %s: %v", tenantID, err)
	}
	aliceID := uuid.NewString()
	bobID := uuid.NewString()
	aliceToken := "cpt_alice-route-test"
	bobToken := "cpt_bob-route-test"
	insertPortalTestSession(t, tenantID, aliceID, "alice", aliceToken)
	insertPortalTestSession(t, tenantID, bobID, "bob", bobToken)

	aliceKey := usage.APIKeyRow{ID: "key-alice-route", Key: "sk-alice-route-secret", Name: "AliceKey", EndUserID: aliceID}
	aliceLegacyKey := usage.APIKeyRow{ID: "key-alice-legacy", Key: "sk-alice-legacy-secret", Name: "AliceLegacy", EndUserID: aliceID}
	bobKey := usage.APIKeyRow{ID: "key-bob-route", Key: "sk-bob-route-secret", Name: "BobKey", EndUserID: bobID}
	for _, row := range []usage.APIKeyRow{aliceKey, aliceLegacyKey, bobKey} {
		if err := usage.UpsertAPIKeyForTenant(tenantID, row); err != nil {
			t.Fatalf("UpsertAPIKeyForTenant(%s): %v", row.ID, err)
		}
	}

	t0 := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)
	detailBytes, err := json.Marshal(map[string]any{
		"diagnostic": map[string]any{
			"route_trace": routetrace.Trace{
				Steps: []routetrace.Step{
					{
						Kind:       routetrace.KindAttempt,
						Attempt:    1,
						At:         t0,
						DurationMs: 111,
						Group:      "secret-pool-a",
						AuthID:     "secret-auth-id-1",
						AuthLabel:  "secret-owner@example.com",
						Provider:   "codex",
						Model:      "gpt-secret-alias",
						Outcome:    routetrace.OutcomeFailed,
						Status:     429,
						Cause:      "rate_limited",
						Error:      "RAW_UPSTREAM_FAILURE_DETAIL",
					},
					{
						Kind:       routetrace.KindAttempt,
						Attempt:    2,
						At:         t0.Add(200 * time.Millisecond),
						DurationMs: 222,
						Group:      "secret-pool-b",
						AuthID:     "secret-auth-id-2",
						AuthLabel:  "secret-backup@example.com",
						Provider:   "claude",
						Model:      "claude-secret-alias",
						Outcome:    routetrace.OutcomeSuccess,
						Status:     200,
					},
				},
			},
		},
	})
	if err != nil {
		t.Fatalf("marshal detail: %v", err)
	}

	now := time.Now().UTC()
	usage.InsertRequestLog(usage.RequestLogEntry{
		TrustedTenantID: tenantID,
		APIKey:          aliceKey.Key,
		APIKeyID:        aliceKey.ID,
		APIKeyName:      aliceKey.Name,
		Model:           "gpt-5.4",
		Source:          "secret-owner@example.com",
		ChannelName:     "Secret Channel A",
		AuthIndex:       "secret-auth-idx-1",
		Timestamp:       now,
		LatencyMs:       333,
		Tokens:          usage.TokenStats{TotalTokens: 10},
		DetailContent:   string(detailBytes),
	})
	usage.InsertRequestLog(usage.RequestLogEntry{
		TrustedTenantID: tenantID,
		APIKey:          aliceLegacyKey.Key,
		APIKeyID:        aliceLegacyKey.ID,
		APIKeyName:      aliceLegacyKey.Name,
		Model:           "gpt-5.4",
		Timestamp:       now.Add(time.Second),
		LatencyMs:       100,
		Tokens:          usage.TokenStats{TotalTokens: 5},
	})
	usage.InsertRequestLog(usage.RequestLogEntry{
		TrustedTenantID: tenantID,
		APIKey:          bobKey.Key,
		APIKeyID:        bobKey.ID,
		APIKeyName:      bobKey.Name,
		Model:           "gpt-5.4",
		Timestamp:       now.Add(2 * time.Second),
		LatencyMs:       100,
		Tokens:          usage.TokenStats{TotalTokens: 5},
		DetailContent:   string(detailBytes),
	})

	aliceLogID := querySingleLogID(t, tenantID, aliceKey.ID)
	aliceLegacyID := querySingleLogID(t, tenantID, aliceLegacyKey.ID)
	bobLogID := querySingleLogID(t, tenantID, bobKey.ID)
	h := NewHandler(&config.Config{}, "", nil)

	assertRedactedRoute := func(t *testing.T, rec *httptest.ResponseRecorder, wantID int64) {
		t.Helper()
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200, body=%s", rec.Code, rec.Body.String())
		}
		body := rec.Body.String()
		for _, secret := range []string{
			"secret-auth-id-1", "secret-auth-id-2",
			"secret-owner@example.com", "secret-backup@example.com",
			"secret-pool-a", "secret-pool-b", "Secret Channel A",
			"RAW_UPSTREAM_FAILURE_DETAIL", "gpt-secret-alias", "claude-secret-alias",
		} {
			if strings.Contains(body, secret) {
				t.Fatalf("response leaked %q: %s", secret, body)
			}
		}
		var payload struct {
			ID       int64 `json:"id"`
			Attempts []struct {
				N          int    `json:"n"`
				Provider   string `json:"provider"`
				Account    int    `json:"account"`
				Change     string `json:"change"`
				Outcome    string `json:"outcome"`
				Status     int    `json:"status"`
				Reason     string `json:"reason"`
				DurationMs int64  `json:"duration_ms"`
			} `json:"attempts"`
			Stopped string `json:"stopped"`
			Omitted int    `json:"omitted"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
			t.Fatalf("unmarshal route summary: %v (%s)", err, body)
		}
		if payload.ID != wantID || payload.Stopped != "succeeded" || payload.Omitted != 0 || len(payload.Attempts) != 2 {
			t.Fatalf("unexpected payload: %+v", payload)
		}
		if payload.Attempts[0].Provider != "Codex" || payload.Attempts[0].Account != 1 || payload.Attempts[0].Change != "first" || payload.Attempts[0].Reason != "rate_limited" {
			t.Fatalf("attempt[0] = %+v", payload.Attempts[0])
		}
		if payload.Attempts[1].Provider != "Claude" || payload.Attempts[1].Account != 2 || payload.Attempts[1].Change != "switched_provider" || payload.Attempts[1].Outcome != "success" {
			t.Fatalf("attempt[1] = %+v", payload.Attempts[1])
		}
	}

	t.Run("raw_api_key_post", func(t *testing.T) {
		body, _ := json.Marshal(map[string]string{"api_key": aliceKey.Key, "part": "route"})
		rec := callPublicLogContent(h, http.MethodPost, "/v0/management/public/usage/logs/"+strconv.FormatInt(aliceLogID, 10)+"/content", body, "")
		assertRedactedRoute(t, rec, aliceLogID)
	})

	t.Run("portal_get_and_post", func(t *testing.T) {
		recGet := callPublicLogContent(h, http.MethodGet, "/v0/management/public/usage/logs/"+strconv.FormatInt(aliceLogID, 10)+"/content?part=route", nil, aliceToken)
		assertRedactedRoute(t, recGet, aliceLogID)

		recPost := callPublicLogContent(h, http.MethodPost, "/v0/management/public/usage/logs/"+strconv.FormatInt(aliceLogID, 10)+"/content", []byte(`{"part":"route"}`), aliceToken)
		assertRedactedRoute(t, recPost, aliceLogID)
	})

	t.Run("legacy_log_without_trace", func(t *testing.T) {
		rec := callPublicLogContent(h, http.MethodGet, "/v0/management/public/usage/logs/"+strconv.FormatInt(aliceLegacyID, 10)+"/content?part=route", nil, aliceToken)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200, body=%s", rec.Code, rec.Body.String())
		}
		if !strings.Contains(rec.Body.String(), `"attempts":[]`) || !strings.Contains(rec.Body.String(), `"stopped":"unknown"`) {
			t.Fatalf("legacy body = %s, want empty attempts", rec.Body.String())
		}
	})

	t.Run("other_users_log_and_missing_id", func(t *testing.T) {
		body, _ := json.Marshal(map[string]string{"api_key": aliceKey.Key, "part": "route"})
		recOtherKey := callPublicLogContent(h, http.MethodPost, "/v0/management/public/usage/logs/"+strconv.FormatInt(bobLogID, 10)+"/content", body, "")
		if recOtherKey.Code != http.StatusNotFound {
			t.Fatalf("other key log status = %d, want 404, body=%s", recOtherKey.Code, recOtherKey.Body.String())
		}

		recOtherPortal := callPublicLogContent(h, http.MethodGet, "/v0/management/public/usage/logs/"+strconv.FormatInt(bobLogID, 10)+"/content?part=route", nil, aliceToken)
		if recOtherPortal.Code != http.StatusNotFound {
			t.Fatalf("other portal log status = %d, want 404, body=%s", recOtherPortal.Code, recOtherPortal.Body.String())
		}

		recMissing := callPublicLogContent(h, http.MethodGet, "/v0/management/public/usage/logs/999999/content?part=route", nil, aliceToken)
		if recMissing.Code != http.StatusNotFound {
			t.Fatalf("missing log status = %d, want 404, body=%s", recMissing.Code, recMissing.Body.String())
		}
	})

	t.Run("details_still_forbidden_and_text_rejected", func(t *testing.T) {
		recDetails := callPublicLogContent(h, http.MethodGet, "/v0/management/public/usage/logs/"+strconv.FormatInt(aliceLogID, 10)+"/content?part=details", nil, aliceToken)
		if recDetails.Code != http.StatusForbidden {
			t.Fatalf("details status = %d, want 403, body=%s", recDetails.Code, recDetails.Body.String())
		}

		recText := callPublicLogContent(h, http.MethodGet, "/v0/management/public/usage/logs/"+strconv.FormatInt(aliceLogID, 10)+"/content?part=route&format=text", nil, aliceToken)
		if recText.Code != http.StatusBadRequest {
			t.Fatalf("route text format status = %d, want 400, body=%s", recText.Code, recText.Body.String())
		}
	})
}
