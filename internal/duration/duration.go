// Package duration parses retention and scheduling durations. It accepts Go
// duration syntax, ISO-8601 PT durations, and day-suffixed durations such as
// "14d" (optionally followed by a Go duration suffix, e.g. "1d12h").
package duration

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

// Parse parses a duration string. It does not require the result to be
// positive; callers validating retention periods must additionally require a
// positive duration.
func Parse(s string) (time.Duration, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0, fmt.Errorf("duration must not be empty")
	}
	if d, err := time.ParseDuration(s); err == nil {
		return d, nil
	}
	if strings.HasPrefix(s, "PT") {
		return parseISO8601(s)
	}
	if idx := strings.IndexByte(s, 'd'); idx > 0 {
		daysPart := s[:idx]
		days, err := strconv.ParseInt(daysPart, 10, 64)
		if err != nil || days < 0 {
			return 0, fmt.Errorf("expected Go duration, ISO-8601 PT duration, or day-suffixed duration")
		}
		rest := s[idx+1:]
		if strings.HasPrefix(rest, "d") {
			return 0, fmt.Errorf("expected Go duration, ISO-8601 PT duration, or day-suffixed duration")
		}
		var tail time.Duration
		if rest != "" {
			if strings.HasPrefix(rest, "T") || strings.HasPrefix(rest, "P") {
				return 0, fmt.Errorf("expected Go duration, ISO-8601 PT duration, or day-suffixed duration")
			}
			tail, err = time.ParseDuration(rest)
			if err != nil {
				return 0, fmt.Errorf("expected Go duration, ISO-8601 PT duration, or day-suffixed duration")
			}
		}
		return time.Duration(days)*24*time.Hour + tail, nil
	}
	return 0, fmt.Errorf("expected Go duration, ISO-8601 PT duration, or day-suffixed duration")
}

// ParsePositive parses s and requires the result to be strictly positive.
func ParsePositive(s string) (time.Duration, error) {
	d, err := Parse(s)
	if err != nil {
		return 0, err
	}
	if d <= 0 {
		return 0, fmt.Errorf("duration must be positive")
	}
	return d, nil
}

func parseISO8601(s string) (time.Duration, error) {
	if len(s) < 3 || s[0] != 'P' || s[1] != 'T' {
		return 0, fmt.Errorf("expected Go duration, ISO-8601 PT duration, or day-suffixed duration")
	}
	var total time.Duration
	start := 2
	for i := 2; i < len(s); i++ {
		switch s[i] {
		case 'H', 'M', 'S':
			if start == i {
				return 0, fmt.Errorf("missing number before %c", s[i])
			}
			n, err := strconv.Atoi(s[start:i])
			if err != nil {
				return 0, fmt.Errorf("invalid number %q", s[start:i])
			}
			if n < 0 {
				return 0, fmt.Errorf("negative duration component")
			}
			switch s[i] {
			case 'H':
				total += time.Duration(n) * time.Hour
			case 'M':
				total += time.Duration(n) * time.Minute
			case 'S':
				total += time.Duration(n) * time.Second
			}
			start = i + 1
		}
	}
	if start != len(s) || total == 0 {
		return 0, fmt.Errorf("expected Go duration, ISO-8601 PT duration, or day-suffixed duration")
	}
	return total, nil
}
