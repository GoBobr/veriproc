package triggers

import (
	"fmt"
	"strings"
	"time"

	"github.com/robfig/cron/v3"
)

var cronParser = cron.NewParser(
	cron.SecondOptional | cron.Minute | cron.Hour | cron.Dom | cron.Month | cron.Dow,
)

// Schedule is a parsed UTC cron schedule with 5-field (minute-first) or
// 6-field (seconds-first) syntax.
type Schedule struct {
	expr  string
	inner cron.Schedule
}

// ParseSchedule validates and parses a trigger cron expression. Five fields
// use standard minute/hour/dom/month/dow order with seconds=0; six fields put
// seconds first. Expressions are evaluated in UTC.
func ParseSchedule(expr string) (*Schedule, error) {
	expr = strings.TrimSpace(expr)
	if expr == "" {
		return nil, fmt.Errorf("schedule must not be empty")
	}
	fields := strings.Fields(expr)
	if len(fields) != 5 && len(fields) != 6 {
		return nil, fmt.Errorf("schedule must have 5 or 6 fields, got %d", len(fields))
	}
	inner, err := cronParser.Parse(expr)
	if err != nil {
		return nil, fmt.Errorf("parse cron %q: %w", expr, err)
	}
	return &Schedule{expr: expr, inner: inner}, nil
}

// Next returns the next slot strictly after t in UTC. A zero time is returned
// when no slot exists within the cron parser's search horizon.
func (s *Schedule) Next(after time.Time) time.Time {
	next := s.inner.Next(after.UTC())
	if next.IsZero() {
		return time.Time{}
	}
	return next.UTC()
}

// Prev returns the latest slot strictly before t in UTC. It locates the slot
// boundary by binary-searching the monotonic predicate "next slot is still
// before t" at second resolution.
func (s *Schedule) Prev(before time.Time) (time.Time, bool) {
	before = before.UTC().Truncate(time.Second)
	if before.IsZero() {
		return time.Time{}, false
	}
	pred := func(unix int64) bool {
		next := s.inner.Next(time.Unix(unix, 0).UTC())
		return !next.IsZero() && next.UTC().Before(before)
	}

	hi := before.Unix() - 1
	if pred(hi) {
		return time.Time{}, false
	}
	const maxBack = int64(10 * 366 * 24 * 3600) // ~10 years lookback horizon
	step := int64(1)
	lo := hi - step
	for !pred(lo) {
		step *= 2
		if step > maxBack {
			return time.Time{}, false
		}
		lo = hi - step
	}
	for hi-lo > 1 {
		mid := lo + (hi-lo)/2
		if pred(mid) {
			lo = mid
		} else {
			hi = mid
		}
	}
	// pred(hi) is false at the previous slot boundary; because slots have
	// second resolution, the slot timestamp is hi.
	return time.Unix(hi, 0).UTC(), true
}

// String returns the normalized schedule expression.
func (s *Schedule) String() string {
	if s == nil {
		return ""
	}
	return s.expr
}
