package retention

import (
	"time"
)

// Report is the structured result of a retention sweep.
type Report struct {
	DryRun         bool                 `json:"dry_run"`
	StationID      string               `json:"station_id,omitempty"`
	TasksRemoved   int                  `json:"tasks_removed"`
	RunsRemoved    int                  `json:"runs_removed"`
	WorkingRoots   []string             `json:"working_roots,omitempty"`
	OrphanRoots    []string             `json:"orphan_roots,omitempty"`
	ArchiveEntries []ArchiveEntryReport `json:"archive_entries,omitempty"`
	ArchiveKept    []ArchiveKeptReport  `json:"archive_kept,omitempty"`
	Stations       []StationReport      `json:"stations,omitempty"`
	Skipped        []SkippedItem        `json:"skipped,omitempty"`
	CleanupIntents []string             `json:"cleanup_intents,omitempty"`
	Errors         []string             `json:"errors,omitempty"`
}

// StationReport summarizes one station's working-root retention pass.
type StationReport struct {
	StationID     string   `json:"station_id"`
	Period        string   `json:"period,omitempty"`
	TasksSelected int      `json:"tasks_selected"`
	TasksRemoved  int      `json:"tasks_removed"`
	RunsRemoved   int      `json:"runs_removed"`
	WorkingRoots  int      `json:"working_roots"`
	Skipped       int      `json:"skipped"`
	Errors        []string `json:"errors,omitempty"`
}

// ArchiveEntryReport describes a planned/queued rolling-archive deletion.
type ArchiveEntryReport struct {
	ArchiveID string    `json:"archive_id"`
	Path      string    `json:"path"`
	Size      int64     `json:"size,omitempty"`
	ModTime   time.Time `json:"mod_time,omitempty"`
	IsDir     bool      `json:"is_dir,omitempty"`
	Result    string    `json:"result,omitempty"`
}

// ArchiveKeptReport describes an expired rolling-archive entry retained by a
// keep_last floor.
type ArchiveKeptReport struct {
	ArchiveID string    `json:"archive_id"`
	Path      string    `json:"path"`
	ModTime   time.Time `json:"mod_time,omitempty"`
	Reason    string    `json:"reason"`
}

// SkippedItem records an expired item skipped because it is not eligible or
// retained by a keep_last floor.
type SkippedItem struct {
	StationID string `json:"station_id,omitempty"`
	TaskID    string `json:"task_id,omitempty"`
	Reason    string `json:"reason"`
}

func (r *Report) addError(err error) {
	if err == nil {
		return
	}
	r.Errors = append(r.Errors, err.Error())
}

func (r *Report) addSkippedTask(stationID, taskID, reason string) {
	r.Skipped = append(r.Skipped, SkippedItem{StationID: stationID, TaskID: taskID, Reason: reason})
}
