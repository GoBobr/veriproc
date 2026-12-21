package triggers

import (
	"testing"
	"time"
)

func TestSchedule_SecondsFirstSubMinute(t *testing.T) {
	s, err := ParseSchedule("*/10 * * * * *")
	if err != nil {
		t.Fatalf("ParseSchedule: %v", err)
	}
	after := time.Date(2026, 12, 21, 16, 0, 10, 0, time.UTC)
	got := s.Next(after)
	want := time.Date(2026, 12, 21, 16, 0, 20, 0, time.UTC)
	if !got.Equal(want) {
		t.Fatalf("Next = %v, want %v", got, want)
	}
}

func TestSchedule_FiveFieldDefaultsSecondsZero(t *testing.T) {
	s, err := ParseSchedule("0 16 * * *")
	if err != nil {
		t.Fatalf("ParseSchedule: %v", err)
	}
	after := time.Date(2026, 12, 21, 15, 0, 0, 0, time.UTC)
	got := s.Next(after)
	want := time.Date(2026, 12, 21, 16, 0, 0, 0, time.UTC)
	if !got.Equal(want) {
		t.Fatalf("Next = %v, want %v", got, want)
	}
}

func TestSchedule_InvalidRejected(t *testing.T) {
	for _, expr := range []string{
		"",
		"* * * *",
		"* * * * * * *",
		"60 * * * * *",
		"* * * * * 99",
		"not a cron",
	} {
		if _, err := ParseSchedule(expr); err == nil {
			t.Errorf("ParseSchedule(%q) succeeded, want error", expr)
		}
	}
}

func TestSchedule_PrevHourly(t *testing.T) {
	s, err := ParseSchedule("0 0 * * * *")
	if err != nil {
		t.Fatalf("ParseSchedule: %v", err)
	}
	slot := time.Date(2026, 12, 21, 16, 0, 0, 0, time.UTC)
	got, ok := s.Prev(slot)
	if !ok {
		t.Fatal("Prev returned !ok")
	}
	want := time.Date(2026, 12, 21, 15, 0, 0, 0, time.UTC)
	if !got.Equal(want) {
		t.Fatalf("Prev = %v, want %v", got, want)
	}
}

func TestWindowForSlot_DefaultPreviousInterval(t *testing.T) {
	tr := Trigger{ID: "hourly", Schedule: "0 0 * * * *"}
	slot := time.Date(2026, 12, 21, 16, 0, 0, 0, time.UTC)
	start, end, err := WindowForSlot(tr, slot)
	if err != nil {
		t.Fatalf("WindowForSlot: %v", err)
	}
	if !start.Equal(time.Date(2026, 12, 21, 15, 0, 0, 0, time.UTC)) ||
		!end.Equal(slot) {
		t.Fatalf("window = %v..%v", start, end)
	}
}

func TestWindowForSlot_DeclaredSpanAndOffset(t *testing.T) {
	tr := Trigger{ID: "scan", Schedule: "0 0 16 * * *", Window: Window{Span: "336h", EndOffset: "24h"}}
	slot := time.Date(2026, 12, 21, 16, 0, 0, 0, time.UTC)
	start, end, err := WindowForSlot(tr, slot)
	if err != nil {
		t.Fatalf("WindowForSlot: %v", err)
	}
	if !start.Equal(time.Date(2026, 12, 6, 16, 0, 0, 0, time.UTC)) ||
		!end.Equal(time.Date(2026, 12, 20, 16, 0, 0, 0, time.UTC)) {
		t.Fatalf("window = %v..%v", start, end)
	}
}

func TestValidateWindow_Invalid(t *testing.T) {
	for _, w := range []Window{
		{Span: "0s"},
		{Span: "-1h"},
		{Span: "1h", EndOffset: "-1h"},
		{EndOffset: "1h"},
		{Span: "1h500ms"},
		{Span: "nope"},
	} {
		if err := ValidateWindow(w); err == nil {
			t.Errorf("ValidateWindow(%+v) succeeded, want error", w)
		}
	}
	if err := ValidateWindow(Window{Span: "PT1H", EndOffset: "PT1M"}); err != nil {
		t.Errorf("ValidateWindow ISO PT: %v", err)
	}
}

func TestValidateTrigger_PoliciesAndEnv(t *testing.T) {
	base := Trigger{ID: "scan", Schedule: "*/5 * * * * *"}
	if err := ValidateTrigger(base); err != nil {
		t.Fatalf("valid trigger rejected: %v", err)
	}
	bad := []Trigger{
		{ID: "", Schedule: "*/5 * * * * *"},
		{ID: "x", Schedule: "bad"},
		{ID: "x", Schedule: "*/5 * * * * *", Concurrency: "serialize"},
		{ID: "x", Schedule: "*/5 * * * * *", Missed: "all"},
		{ID: "x", Schedule: "*/5 * * * * *", Env: map[string]string{"VERIPROC_WINDOW_START": "x"}},
		{ID: "x", Schedule: "*/5 * * * * *", Args: []string{" "}},
	}
	for _, tr := range bad {
		if err := ValidateTrigger(tr); err == nil {
			t.Errorf("ValidateTrigger(%+v) succeeded, want error", tr)
		}
	}
	f := false
	if !base.ForceEnabled() {
		t.Error("absent force should be enabled")
	}
	base.Force = &f
	if base.ForceEnabled() {
		t.Error("explicit force=false should disable")
	}
}
