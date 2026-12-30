package quota

import (
	"fmt"
	"math"
	"slices"
	"time"
)

// 分时段的倍率：平时一个数，某些钟点另一个数，例如工作日白天 1.2 倍、每天夜里 0.5 倍。
// 钟点按服务器的时区算，和「今天用了多少」是同一个时区。

const (
	// MaxRateWindows 是一条倍率最多几个时段。
	MaxRateWindows = 12
	minutesPerDay  = 24 * 60
	// rateLookahead 是往后找「下次变化」找多久：时段每周重复，一周内必有结论。
	rateLookahead = 8
)

// RateWindow 是一段钟点和这段时间里的倍率。
type RateWindow struct {
	// Days 是星期几，1 是周一、7 是周日；空是每天。跨过午夜的一段算在它开始的那天。
	Days []int `json:"days,omitempty"`
	// From 与 To 写成 "09:00"，含头不含尾；To 可以是 "24:00"。To 比 From 早就是到第二天。
	From string  `json:"from"`
	To   string  `json:"to"`
	Rate float64 `json:"rate"`
}

// parseClock 读 "09:30"，返回零点起的分钟数。
func parseClock(raw string) (int, bool) {
	if raw == "24:00" {
		return minutesPerDay, true
	}
	at, err := time.Parse("15:04", raw)
	if err != nil || len(raw) != len("15:04") {
		return 0, false
	}
	return at.Hour()*60 + at.Minute(), true
}

func isoWeekday(at time.Time) int {
	if day := int(at.Weekday()); day != 0 {
		return day
	}
	return 7
}

func (w RateWindow) on(day int) bool {
	if day == 0 {
		day = 7
	}
	return len(w.Days) == 0 || slices.Contains(w.Days, day)
}

// covers 报告 at 落在这一段里。
func (w RateWindow) covers(at time.Time) bool {
	from, okFrom := parseClock(w.From)
	to, okTo := parseClock(w.To)
	if !okFrom || !okTo {
		return false
	}
	minute, day := at.Hour()*60+at.Minute(), isoWeekday(at)
	if from < to {
		return w.on(day) && minute >= from && minute < to
	}
	return (w.on(day) && minute >= from) || (w.on(day-1) && minute < to)
}

func scheduledRate(base float64, schedule []RateWindow, at time.Time) float64 {
	for _, window := range schedule {
		if window.covers(at) {
			return window.Rate
		}
	}
	return base
}

// normalizeSchedule 校验并规范化时段。两段不能重叠：重叠时哪个算数只看先后，写的人
// 看不出来。
func normalizeSchedule(field string, schedule []RateWindow) ([]RateWindow, error) {
	if len(schedule) == 0 {
		return nil, nil
	}
	if len(schedule) > MaxRateWindows {
		return nil, policyError(field, "at most %d time windows", MaxRateWindows)
	}
	out := make([]RateWindow, 0, len(schedule))
	owner := make([]int, 7*minutesPerDay)
	for i, window := range schedule {
		at := fmt.Sprintf("%s[%d]", field, i)
		from, okFrom := parseClock(window.From)
		to, okTo := parseClock(window.To)
		if !okFrom || from == minutesPerDay {
			return nil, policyError(at+".from", "must be a time like 09:00")
		}
		if !okTo {
			return nil, policyError(at+".to", "must be a time like 18:00, or 24:00")
		}
		if from == to {
			return nil, policyError(at+".to", "must differ from the start; use 00:00 to 24:00 for the whole day")
		}
		days := slices.Compact(slices.Sorted(slices.Values(window.Days)))
		if slices.ContainsFunc(days, func(day int) bool { return day < 1 || day > 7 }) {
			return nil, policyError(at+".days", "must be 1 (Monday) to 7 (Sunday)")
		}
		if len(days) == 7 {
			days = nil
		}
		rate, err := NormalizeBillingRate(window.Rate)
		if err != nil {
			return nil, policyError(at+".rate", "%s", err.Error())
		}
		normalized := RateWindow{Days: days, From: window.From, To: window.To, Rate: rate}
		length := to - from
		if length < 0 {
			length += minutesPerDay
		}
		for day := 1; day <= 7; day++ {
			if !normalized.on(day) {
				continue
			}
			for minute := range length {
				slot := ((day-1)*minutesPerDay + from + minute) % len(owner)
				if owner[slot] != 0 && owner[slot] != i+1 {
					return nil, policyError(at, "overlaps time window %d", owner[slot])
				}
				owner[slot] = i + 1
			}
		}
		out = append(out, normalized)
	}
	return out, nil
}

// RateChange 是倍率下次变成多少、什么时候变。
type RateChange struct {
	Rate float64   `json:"rate"`
	At   time.Time `json:"at"`
}

// nextRateChange 找出 at 之后倍率第一次变成别的数的时刻，没有分时段就是 nil。
func nextRateChange(base float64, schedule []RateWindow, at time.Time) *RateChange {
	if len(schedule) == 0 {
		return nil
	}
	now := scheduledRate(base, schedule, at)
	var moments []time.Time
	for offset := range rateLookahead + 1 {
		// 用日历日加，不用 24 小时：换夏令时那天不会差一小时。
		for _, window := range schedule {
			for _, raw := range []string{window.From, window.To} {
				minute, ok := parseClock(raw)
				if !ok {
					continue
				}
				moment := time.Date(at.Year(), at.Month(), at.Day()+offset, minute/60, minute%60, 0, 0, at.Location())
				if moment.After(at) {
					moments = append(moments, moment)
				}
			}
		}
	}
	slices.SortFunc(moments, time.Time.Compare)
	for _, moment := range moments {
		if rate := scheduledRate(base, schedule, moment); math.Abs(rate-now) > 1e-9 {
			return &RateChange{Rate: rate, At: moment}
		}
	}
	return nil
}
