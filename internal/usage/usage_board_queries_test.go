package usage

import (
	"os"
	"strings"
	"testing"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v6/internal/config"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/testutil/postgrestest"
)

const usageBoardTenant = "aaaaaaaa-0000-0000-0000-0000000000b0"

// What the usage board reads, checked on both databases: SQLite keeps times as
// text and PostgreSQL as timestamptz, and the board compares and orders by them.
var usageBoardChecks = []struct {
	name string
	run  func(*testing.T)
}{
	{"periods split into days", checkQuotaPeriodSplitsIntoDays},
	{"a period ended early", checkQuotaPeriodEndedEarly},
	{"a period after idle days", checkQuotaPeriodAfterIdleDays},
	{"backfill matches live recording", checkQuotaDaysBackfillMatchesLiveRecording},
	{"a merged account keeps its days", checkMergeLegacySubjectMovesQuotaDays},
	{"usage in spans", checkUsageInSpans},
	{"daily and cycle totals", checkDailyAndCycleTotals},
	{"consumer days", checkQueryConsumerDays},
}

func TestUsageBoardQueries(t *testing.T) {
	for _, check := range usageBoardChecks {
		t.Run(check.name, func(t *testing.T) {
			initSharedSubjectTestDB(t)
			check.run(t)
		})
	}
}

func TestPostgresUsageBoardQueries(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("CLIRELAY_POSTGRES_TEST_DSN"))
	if dsn == "" {
		t.Skip("CLIRELAY_POSTGRES_TEST_DSN is not set")
	}
	postgrestest.LockSharedRuntimeDB(t, dsn)
	CloseDB()
	t.Cleanup(CloseDB)
	if err := InitPostgres(config.PostgresConfig{DSN: dsn, MaxOpenConns: 4, MaxIdleConns: 1}, config.RequestLogStorageConfig{}, time.UTC); err != nil {
		t.Fatalf("InitPostgres: %v", err)
	}
	stopRequestLogMaintenance()
	subjects := []string{quotaDaysSubject, quotaDaysLegacySubject, "authsub_a", "authsub_b"}
	clean := func(t *testing.T) {
		t.Helper()
		for _, table := range []string{
			"ai_account_subject_quota_days", "ai_account_subject_quota_points", "ai_account_subject_quota_cycles",
			"ai_account_subject_usage_buckets", "ai_account_subjects",
		} {
			for _, subject := range subjects {
				execTestSQL(t, `DELETE FROM `+table+` WHERE auth_subject_id = ?`, subject)
			}
		}
		execTestSQL(t, `DELETE FROM usage_rollup_buckets WHERE tenant_id = ?`, usageBoardTenant)
	}
	for _, check := range usageBoardChecks {
		t.Run(check.name, func(t *testing.T) {
			clean(t)
			t.Cleanup(func() { clean(t) })
			// PostgreSQL references the account from its readings and totals.
			for _, subject := range subjects {
				if err := UpsertAIAccountSubject(&AuthSubjectIdentity{ID: subject, Provider: "codex", SubjectScope: "tenant", SeedKind: "test", SeedHash: subject}); err != nil {
					t.Fatal(err)
				}
			}
			check.run(t)
		})
	}
}
