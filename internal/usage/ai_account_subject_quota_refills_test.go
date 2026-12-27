package usage

import (
	"testing"
	"time"
)

func TestQueryAIAccountQuotaRefills(t *testing.T) {
	initSharedSubjectTestDB(t)
	now := time.Now().UTC().Truncate(time.Second)
	ago := func(hours int) time.Time { return now.Add(-time.Duration(hours) * time.Hour) }
	due := now.Add(4 * 24 * time.Hour)
	next := now.Add(7 * 24 * time.Hour)

	// Refilled early: back to full, against a reset days later than the old one.
	recordReading(t, "authsub_a", "code_week", ago(6), 70, &due)
	recordReading(t, "authsub_a", "code_week", ago(5), 55, &due)
	recordReading(t, "authsub_a", "code_week", ago(4), 100, &next)
	recordReading(t, "authsub_a", "code_week", ago(3), 97, &next)
	// The percentage wobbles within one period: not a refill.
	recordReading(t, "authsub_b", "code_week", ago(5), 40, &due)
	recordReading(t, "authsub_b", "code_week", ago(3), 41, &due)
	// Another window, and an account nobody asked for.
	recordReading(t, "authsub_a", "code_5h", ago(5), 10, &due)
	recordReading(t, "authsub_a", "code_5h", ago(3), 100, &next)
	recordReading(t, "authsub_c", "code_week", ago(5), 10, &due)
	recordReading(t, "authsub_c", "code_week", ago(3), 100, &next)

	got, err := QueryAIAccountQuotaRefills([]string{"authsub_a", "authsub_b"}, []string{"code_week"}, ago(24))
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].AuthSubjectID != "authsub_a" || !got[0].At.Equal(ago(4)) || !got[0].DueAt.Equal(due) {
		t.Fatalf("refills = %+v, want one of authsub_a at %v that was due %v", got, ago(4), due)
	}
	// The reading before it is outside the range: there is nothing to compare.
	if got, err = QueryAIAccountQuotaRefills([]string{"authsub_a"}, []string{"code_week"}, ago(4)); err != nil || len(got) != 0 {
		t.Fatalf("refills since the refill itself = %+v, %v", got, err)
	}
	if got, err = QueryAIAccountQuotaRefills(nil, []string{"code_week"}, ago(24)); err != nil || got != nil {
		t.Fatalf("refills of nobody = %+v, %v", got, err)
	}
}
