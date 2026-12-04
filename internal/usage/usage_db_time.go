package usage

import (
	"strings"
	"time"
)

type storedTime struct {
	Time  time.Time
	Valid bool
}

func (t *storedTime) Scan(value any) error {
	parsed, ok := parseStoredTimeValue(value)
	t.Time = parsed
	t.Valid = ok
	return nil
}

func parseStoredTimeValue(value any) (time.Time, bool) {
	switch v := value.(type) {
	case nil:
		return time.Time{}, false
	case time.Time:
		return v.UTC(), true
	case string:
		return parseStoredTimeString(v)
	case []byte:
		return parseStoredTimeString(string(v))
	default:
		return time.Time{}, false
	}
}

func parseStoredTimeString(value string) (time.Time, bool) {
	value = strings.TrimSpace(value)
	if value == "" {
		return time.Time{}, false
	}
	// Include Postgres text forms of timestamptz (space separator, +00 / -07 offsets).
	for _, layout := range []string{
		time.RFC3339Nano,
		time.RFC3339,
		"2006-01-02 15:04:05.999999999Z07:00",
		"2006-01-02 15:04:05.999999999-07",
		"2006-01-02 15:04:05Z07:00",
		"2006-01-02 15:04:05-07",
		"2006-01-02 15:04:05.999999999",
		"2006-01-02 15:04:05",
	} {
		if parsed, err := time.Parse(layout, value); err == nil {
			return parsed.UTC(), true
		}
	}
	return time.Time{}, false
}
