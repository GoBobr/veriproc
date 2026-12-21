package executor

import (
	"testing"
	"time"
)

func TestRuntimeEnv_TriggerProvenanceAndPrecedence(t *testing.T) {
	start := time.Date(2026, 12, 21, 16, 0, 0, 0, time.UTC)
	end := time.Date(2026, 12, 21, 16, 0, 10, 0, time.UTC)
	slot := end
	desc := JobDescription{
		WorkingRoot:       "/work/root",
		TaskID:            "watch-task",
		RetryIndex:        0,
		RunRef:            "watch-task/r0",
		StationID:         "watch",
		WindowStart:       start,
		WindowEnd:         end,
		Environment:       map[string]string{"VERIPROC_WINDOW_START": "operator-override", "CUSTOM": "x"},
		ScheduleTriggerID: "tick",
		ScheduledSlot:     slot,
	}
	env := map[string]string{}
	for _, kv := range runtimeEnv(desc) {
		env[kv[0]] = kv[1]
	}
	if env["VERIPROC_WINDOW_START"] != "20261221T160000" {
		t.Fatalf("runtime window start = %q, want reserved runtime value", env["VERIPROC_WINDOW_START"])
	}
	if env["VERIPROC_TRIGGER_ID"] != "tick" {
		t.Fatalf("VERIPROC_TRIGGER_ID = %q", env["VERIPROC_TRIGGER_ID"])
	}
	if env["VERIPROC_TRIGGER_SLOT"] != "2026-12-21T16:00:10Z" {
		t.Fatalf("VERIPROC_TRIGGER_SLOT = %q", env["VERIPROC_TRIGGER_SLOT"])
	}
	if env["CUSTOM"] != "x" {
		t.Fatalf("CUSTOM = %q", env["CUSTOM"])
	}

	desc.ScheduleTriggerID = ""
	desc.ScheduledSlot = time.Time{}
	env = map[string]string{}
	for _, kv := range runtimeEnv(desc) {
		env[kv[0]] = kv[1]
	}
	if _, ok := env["VERIPROC_TRIGGER_ID"]; ok {
		t.Fatal("non-triggered env unexpectedly contains VERIPROC_TRIGGER_ID")
	}
	if _, ok := env["VERIPROC_TRIGGER_SLOT"]; ok {
		t.Fatal("non-triggered env unexpectedly contains VERIPROC_TRIGGER_SLOT")
	}
}
