package apikey

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"fmt"
	"strings"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v6/internal/configsync"
)

// stripOwnedKeyAccountManagedFields clears fields owned keys inherit from their account.
// The four period spending limits remain key-scoped sub-quotas.
func stripOwnedKeyAccountManagedFields(entry *APIKeyRow) {
	if entry == nil || strings.TrimSpace(entry.EndUserID) == "" {
		return
	}
	entry.PermissionProfileID = ""
	entry.DailyLimit = 0
	entry.TotalQuota = 0
	entry.SpendingLimit = 0
	entry.ConcurrencyLimit = 0
	entry.RPMLimit = 0
	entry.TPMLimit = 0
	entry.AllowedModels = nil
	entry.AllowedChannels = nil
	entry.AllowedChannelGroups = nil
	entry.SystemPrompt = ""
}

func lockOwnedEndUser(tx *sql.Tx, ownerID string) error {
	if tx == nil || strings.TrimSpace(ownerID) == "" {
		return nil
	}
	if _, err := tx.Exec(`SELECT id FROM end_users WHERE id = ? FOR UPDATE`, ownerID); err != nil {
		msg := strings.ToLower(err.Error())
		if strings.Contains(msg, "syntax") || strings.Contains(msg, "for update") {
			return nil
		}
		return err
	}
	return nil
}

// EnsureOwnedActiveKeyAndDefault 保证账号至少有一把启用的 Key 且恰好一把是默认 Key；
// 账号服务暂停/恢复 Key 时复用这份规则。
func EnsureOwnedActiveKeyAndDefault(tx *sql.Tx, tenantID, ownerID, now string) error {
	return ensureOwnedActiveKeyAndDefault(tx, tenantID, ownerID, now)
}

func ensureOwnedActiveKeyAndDefault(tx *sql.Tx, tenantID, ownerID, now string) error {
	var activeCount int
	if err := tx.QueryRow(`
		SELECT COUNT(*) FROM api_keys
		WHERE tenant_id = ? AND end_user_id = ? AND disabled = 0
	`, tenantID, ownerID).Scan(&activeCount); err != nil {
		return err
	}
	if activeCount < 1 {
		return fmt.Errorf("cannot disable last active api key for end user %s", ownerID)
	}
	if _, err := tx.Exec(`
		UPDATE api_keys SET is_default = false, updated_at = ?
		WHERE tenant_id = ? AND end_user_id = ? AND disabled != 0 AND is_default
	`, now, tenantID, ownerID); err != nil {
		return err
	}

	var keepID string
	err := tx.QueryRow(`
		SELECT id FROM api_keys
		WHERE tenant_id = ? AND end_user_id = ? AND disabled = 0 AND is_default
		ORDER BY created_at ASC, id ASC LIMIT 1
	`, tenantID, ownerID).Scan(&keepID)
	if err == sql.ErrNoRows {
		if err = tx.QueryRow(`
			SELECT id FROM api_keys
			WHERE tenant_id = ? AND end_user_id = ? AND disabled = 0
			ORDER BY created_at ASC, id ASC LIMIT 1
		`, tenantID, ownerID).Scan(&keepID); err != nil {
			return err
		}
		if _, err = tx.Exec(`
			UPDATE api_keys SET is_default = true, updated_at = ?
			WHERE tenant_id = ? AND id = ?
		`, now, tenantID, keepID); err != nil {
			return err
		}
	} else if err != nil {
		return err
	}
	_, err = tx.Exec(`
		UPDATE api_keys SET is_default = false, updated_at = ?
		WHERE tenant_id = ? AND end_user_id = ? AND disabled = 0 AND is_default AND id <> ?
	`, now, tenantID, ownerID, keepID)
	return err
}

func (s Store) deleteOwnedGuarded(where string, arg string) error {
	if s.db == nil {
		return fmt.Errorf("database not initialised")
	}
	arg = strings.TrimSpace(arg)
	if arg == "" {
		return fmt.Errorf("key is required")
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	var endUserID sql.NullString
	var keyID string
	var disabledInt int
	q := `SELECT id, end_user_id, disabled FROM api_keys WHERE tenant_id = ? AND ` + where + ` LIMIT 1`
	if err = tx.QueryRow(q, s.tenantID, arg).Scan(&keyID, &endUserID, &disabledInt); err != nil {
		if err == sql.ErrNoRows {
			return nil
		}
		return err
	}
	ownerID := ""
	if endUserID.Valid {
		ownerID = strings.TrimSpace(endUserID.String)
	}
	if ownerID != "" {
		if err = lockOwnedEndUser(tx, ownerID); err != nil {
			return err
		}
	}
	now := time.Now().UTC().Format(time.RFC3339)
	if ownerID != "" {
		// Soft-delete keeps the row (stable id → request_logs ownership) but
		// permanently invalidates the secret so the deleted key can never auth
		// again, including via accidental re-enable. Also covers "disabled then
		// deleted" so a prior toggle-disable cannot leave a reusable secret.
		tombstone, genErr := newTombstoneSecret()
		if genErr != nil {
			return genErr
		}
		if _, err = tx.Exec(`
			UPDATE api_keys SET key = ?, disabled = 1, is_default = false, updated_at = ?
			WHERE tenant_id = ? AND id = ?
		`, tombstone, now, s.tenantID, keyID); err != nil {
			return err
		}
		if err = ensureOwnedActiveKeyAndDefault(tx, s.tenantID, ownerID, now); err != nil {
			return err
		}
	} else if _, err = tx.Exec(`DELETE FROM api_keys WHERE tenant_id = ? AND id = ?`, s.tenantID, keyID); err != nil {
		return err
	}
	return configsync.BumpAndCommit(context.Background(), tx, configsync.DomainAPIKeys, s.tenantID)
}

// newTombstoneSecret returns a unique unusable secret for soft-deleted owned keys.
// api_keys.key is globally UNIQUE, so each tombstone must differ.
func newTombstoneSecret() (string, error) {
	raw := make([]byte, 24)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	return "sk-deleted-" + hex.EncodeToString(raw), nil
}
