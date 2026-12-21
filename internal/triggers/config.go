package triggers

import (
	"fmt"
	"strings"
	"time"
)

// Window describes the generic task-window derivation for a triggered slot.
// When both fields are empty the window is the interval since the previous
// schedule slot. Otherwise the window is
// [slot - EndOffset - Span, slot - EndOffset).
type Window struct {
	Span      string `yaml:"span,omitempty" json:"span,omitempty"`
	EndOffset string `yaml:"end_offset,omitempty" json:"end_offset,omitempty"`
}

// Trigger is a station-declared schedule trigger.
type Trigger struct {
	ID          string            `yaml:"id" json:"id"`
	Schedule    string            `yaml:"schedule" json:"schedule"`
	Window      Window            `yaml:"window,omitempty" json:"window,omitempty"`
	Force       *bool             `yaml:"force,omitempty" json:"force,omitempty"`
	Concurrency string            `yaml:"concurrency,omitempty" json:"concurrency,omitempty"`
	Missed      string            `yaml:"missed,omitempty" json:"missed,omitempty"`
	Args        []string          `yaml:"args,omitempty" json:"args,omitempty"`
	Env         map[string]string `yaml:"env,omitempty" json:"env,omitempty"`
}

// ForceEnabled reports whether triggered tasks should set force=true.
// Absent force defaults to true.
func (t Trigger) ForceEnabled() bool {
	return t.Force == nil || *t.Force
}

// EffectiveConcurrency returns the normalized concurrency policy.
func (t Trigger) EffectiveConcurrency() string {
	if t.Concurrency == "" {
		return "skip"
	}
	return t.Concurrency
}

// EffectiveMissed returns the normalized missed-slot policy.
func (t Trigger) EffectiveMissed() string {
	if t.Missed == "" {
		return "skip"
	}
	return t.Missed
}

// NormalizeTrigger trims and lowercases trigger fields for stable hashing and
// comparison.
func NormalizeTrigger(t Trigger) Trigger {
	t.ID = strings.TrimSpace(t.ID)
	t.Schedule = strings.TrimSpace(t.Schedule)
	t.Window.Span = strings.TrimSpace(t.Window.Span)
	t.Window.EndOffset = strings.TrimSpace(t.Window.EndOffset)
	t.Concurrency = strings.ToLower(strings.TrimSpace(t.Concurrency))
	t.Missed = strings.ToLower(strings.TrimSpace(t.Missed))
	if len(t.Args) > 0 {
		args := make([]string, len(t.Args))
		copy(args, t.Args)
		t.Args = args
	}
	if len(t.Env) > 0 {
		env := make(map[string]string, len(t.Env))
		for k, v := range t.Env {
			env[k] = v
		}
		t.Env = env
	}
	return t
}

// ValidateTrigger validates a single station trigger definition.
func ValidateTrigger(t Trigger) error {
	if t.ID == "" {
		return fmt.Errorf("trigger id must not be empty")
	}
	if _, err := ParseSchedule(t.Schedule); err != nil {
		return fmt.Errorf("trigger %s: schedule: %w", t.ID, err)
	}
	if err := ValidateWindow(t.Window); err != nil {
		return fmt.Errorf("trigger %s: window: %w", t.ID, err)
	}
	switch t.Concurrency {
	case "", "skip", "allow":
	default:
		return fmt.Errorf("trigger %s: concurrency %q invalid; must be skip or allow", t.ID, t.Concurrency)
	}
	switch t.Missed {
	case "", "skip", "once":
	default:
		return fmt.Errorf("trigger %s: missed %q invalid; must be skip or once", t.ID, t.Missed)
	}
	for i, a := range t.Args {
		if strings.TrimSpace(a) == "" {
			return fmt.Errorf("trigger %s: args[%d] must not be empty", t.ID, i)
		}
	}
	for key := range t.Env {
		if key == "" {
			return fmt.Errorf("trigger %s: env key must not be empty", t.ID)
		}
		if strings.HasPrefix(key, "VERIPROC_") {
			return fmt.Errorf("trigger %s: env key %q uses reserved VERIPROC_ prefix", t.ID, key)
		}
		if strings.ContainsAny(key, "=\x00") || strings.ContainsAny(key, " \t\n") {
			return fmt.Errorf("trigger %s: env key %q invalid", t.ID, key)
		}
	}
	return nil
}

// ValidateWindow validates a trigger window rule.
func ValidateWindow(w Window) error {
	if w.Span == "" && w.EndOffset == "" {
		return nil
	}
	if w.Span == "" {
		return fmt.Errorf("span is required when window is declared")
	}
	span, err := parseDuration(w.Span)
	if err != nil {
		return fmt.Errorf("span %q: %w", w.Span, err)
	}
	if span <= 0 {
		return fmt.Errorf("span must be positive")
	}
	if span%time.Second != 0 {
		return fmt.Errorf("span must have second resolution")
	}
	if w.EndOffset != "" {
		offset, err := parseDuration(w.EndOffset)
		if err != nil {
			return fmt.Errorf("end_offset %q: %w", w.EndOffset, err)
		}
		if offset < 0 {
			return fmt.Errorf("end_offset must be non-negative")
		}
		if offset%time.Second != 0 {
			return fmt.Errorf("end_offset must have second resolution")
		}
	}
	return nil
}

// WindowForSlot derives the task window for a slot. The returned bounds are
// UTC and have second resolution.
func WindowForSlot(t Trigger, slot time.Time) (time.Time, time.Time, error) {
	slot = slot.UTC().Truncate(time.Second)
	if t.Window.Span == "" && t.Window.EndOffset == "" {
		sched, err := ParseSchedule(t.Schedule)
		if err != nil {
			return time.Time{}, time.Time{}, err
		}
		prev, ok := sched.Prev(slot)
		if !ok {
			return time.Time{}, time.Time{}, fmt.Errorf("no previous slot for schedule %q", t.Schedule)
		}
		return prev, slot, nil
	}
	if err := ValidateWindow(t.Window); err != nil {
		return time.Time{}, time.Time{}, err
	}
	span, _ := parseDuration(t.Window.Span)
	var offset time.Duration
	if t.Window.EndOffset != "" {
		offset, _ = parseDuration(t.Window.EndOffset)
	}
	end := slot.Add(-offset)
	start := end.Add(-span)
	if !end.After(start) {
		return time.Time{}, time.Time{}, fmt.Errorf("derived window end must be after start")
	}
	return start.UTC(), end.UTC(), nil
}

func parseDuration(s string) (time.Duration, error) {
	if d, err := time.ParseDuration(s); err == nil {
		return d, nil
	}
	if len(s) < 3 || s[0] != 'P' || s[1] != 'T' {
		return 0, fmt.Errorf("expected Go duration or ISO-8601 PT duration")
	}
	var total time.Duration
	start := 2
	for i := 2; i < len(s); i++ {
		switch s[i] {
		case 'H', 'M', 'S':
			if start == i {
				return 0, fmt.Errorf("missing number before %c", s[i])
			}
			var n int
			if _, err := fmt.Sscanf(s[start:i], "%d", &n); err != nil {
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
		return 0, fmt.Errorf("expected Go duration or ISO-8601 PT duration")
	}
	return total, nil
}
