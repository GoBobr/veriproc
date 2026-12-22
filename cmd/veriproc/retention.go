package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strings"
	"text/tabwriter"
)

type retentionArchiveEntry struct {
	ArchiveID string `json:"archive_id"`
	Path      string `json:"path"`
	Result    string `json:"result"`
}

type retentionArchiveKept struct {
	ArchiveID string `json:"archive_id"`
	Path      string `json:"path"`
	Reason    string `json:"reason"`
}

type retentionSkippedItem struct {
	StationID string `json:"station_id"`
	TaskID    string `json:"task_id"`
	Reason    string `json:"reason"`
}

type retentionReport struct {
	DryRun         bool                    `json:"dry_run"`
	StationID      string                  `json:"station_id"`
	TasksRemoved   int                     `json:"tasks_removed"`
	RunsRemoved    int                     `json:"runs_removed"`
	WorkingRoots   []string                `json:"working_roots"`
	OrphanRoots    []string                `json:"orphan_roots"`
	ArchiveEntries []retentionArchiveEntry `json:"archive_entries"`
	ArchiveKept    []retentionArchiveKept  `json:"archive_kept"`
	Skipped        []retentionSkippedItem  `json:"skipped"`
	CleanupIntents []string                `json:"cleanup_intents"`
	Errors         []string                `json:"errors"`
}

func (c *client) cmdRetention(sub string, args []string) int {
	if sub != "run" {
		if sub == "" || sub == "help" || sub == "--help" || sub == "-h" {
			printRetentionHelp(c.stdout)
			if sub == "" {
				return ExitUsage
			}
			return ExitOK
		}
		fmt.Fprintf(c.stderr, "veriproc retention: unknown subcommand %q\n", sub)
		printRetentionHelp(c.stderr)
		return ExitUsage
	}
	return c.cmdRetentionRun(args)
}

func (c *client) cmdRetentionRun(args []string) int {
	fs := flag.NewFlagSet("retention run", flag.ContinueOnError)
	fs.SetOutput(c.stderr)
	dryRun := fs.Bool("dry-run", false, "report planned cleanup without changing anything")
	station := fs.String("station", "", "restrict the sweep to this station's working-root tasks")
	force := fs.Bool("force", false, "skip the confirmation prompt")
	if err := fs.Parse(args); err != nil {
		return ExitUsage
	}
	if fs.NArg() > 0 {
		fmt.Fprintln(c.stderr, "veriproc retention run: unexpected arguments")
		return ExitUsage
	}
	body := map[string]any{}
	if *station != "" {
		body["station_id"] = *station
	}
	if *dryRun {
		rep, raw, err := c.retentionCall(body, true)
		if err != nil {
			return c.reportErr(err)
		}
		c.renderRetentionReport(rep, raw)
		return ExitOK
	}
	preview, raw, err := c.retentionCall(body, true)
	if err != nil {
		return c.reportErr(err)
	}
	c.renderRetentionReport(preview, raw)
	if !retentionHasWork(preview) {
		fmt.Fprintln(c.stdout, "nothing to clean up")
		return ExitOK
	}
	if !*force {
		if !c.confirm("Run retention cleanup on the listed items? [y/N] ") {
			fmt.Fprintln(c.stderr, "veriproc: aborted")
			return ExitOK
		}
	}
	rep, raw, err := c.retentionCall(body, false)
	if err != nil {
		var ae *apiError
		if !errors.As(err, &ae) {
			fmt.Fprintln(c.stderr, "veriproc retention run: "+err.Error()+" (outcome indeterminate)")
			return ExitIndeterminate
		}
		return c.reportErr(err)
	}
	c.renderRetentionReport(rep, raw)
	return ExitOK
}

func retentionHasWork(rep *retentionReport) bool {
	if rep == nil {
		return false
	}
	return rep.TasksRemoved > 0 || rep.RunsRemoved > 0 || len(rep.WorkingRoots) > 0 ||
		len(rep.OrphanRoots) > 0 || len(rep.ArchiveEntries) > 0
}

func (c *client) retentionCall(body map[string]any, dryRun bool) (*retentionReport, []byte, error) {
	payload := map[string]any{}
	for k, v := range body {
		payload[k] = v
	}
	payload["dry_run"] = dryRun
	_, raw, err := c.do(http.MethodPost, "/api/v1/maintenance/retention", payload)
	if err != nil {
		return nil, nil, err
	}
	var rep retentionReport
	if err := json.Unmarshal(raw, &rep); err != nil {
		return nil, raw, fmt.Errorf("decode retention report: %w", err)
	}
	return &rep, raw, nil
}

func (c *client) renderRetentionReport(rep *retentionReport, raw []byte) {
	if c.out == "json" {
		c.writeJSON(raw)
		return
	}
	if c.out == "yaml" {
		var m map[string]any
		if json.Unmarshal(raw, &m) == nil {
			c.writeYAML(m)
			return
		}
	}
	tw := tabwriter.NewWriter(c.stdout, 0, 4, 2, ' ', 0)
	if rep.DryRun {
		fmt.Fprintf(tw, "tasks to remove\t%d\n", rep.TasksRemoved)
		fmt.Fprintf(tw, "runs to remove\t%d\n", rep.RunsRemoved)
		fmt.Fprintf(tw, "working roots to remove\t%d\n", len(rep.WorkingRoots))
		fmt.Fprintf(tw, "orphan roots to remove\t%d\n", len(rep.OrphanRoots))
		fmt.Fprintf(tw, "archive entries to remove\t%d\n", len(rep.ArchiveEntries))
	} else {
		fmt.Fprintf(tw, "tasks removed\t%d\n", rep.TasksRemoved)
		fmt.Fprintf(tw, "runs removed\t%d\n", rep.RunsRemoved)
		fmt.Fprintf(tw, "working roots queued\t%d\n", len(rep.WorkingRoots))
		fmt.Fprintf(tw, "orphan roots queued\t%d\n", len(rep.OrphanRoots))
		fmt.Fprintf(tw, "archive entries queued\t%d\n", len(rep.ArchiveEntries))
		fmt.Fprintf(tw, "cleanup intents\t%d\n", len(rep.CleanupIntents))
	}
	if len(rep.ArchiveKept) > 0 {
		fmt.Fprintf(tw, "archive entries kept\t%d\n", len(rep.ArchiveKept))
	}
	if len(rep.Skipped) > 0 {
		fmt.Fprintf(tw, "skipped\t%d\n", len(rep.Skipped))
	}
	tw.Flush()
	if len(rep.WorkingRoots) > 0 {
		fmt.Fprintln(c.stdout, "\nworking roots:")
		for _, p := range rep.WorkingRoots {
			fmt.Fprintf(c.stdout, "  %s\n", p)
		}
	}
	if len(rep.OrphanRoots) > 0 {
		fmt.Fprintln(c.stdout, "\norphan roots:")
		for _, p := range rep.OrphanRoots {
			fmt.Fprintf(c.stdout, "  %s\n", p)
		}
	}
	if len(rep.ArchiveEntries) > 0 {
		fmt.Fprintln(c.stdout, "\narchive entries:")
		entries := append([]retentionArchiveEntry(nil), rep.ArchiveEntries...)
		sort.SliceStable(entries, func(i, j int) bool {
			if entries[i].ArchiveID == entries[j].ArchiveID {
				return entries[i].Path < entries[j].Path
			}
			return entries[i].ArchiveID < entries[j].ArchiveID
		})
		for _, e := range entries {
			fmt.Fprintf(c.stdout, "  %s\t%s\n", e.ArchiveID, e.Path)
		}
	}
	if len(rep.ArchiveKept) > 0 {
		fmt.Fprintln(c.stdout, "\narchive entries kept:")
		kept := append([]retentionArchiveKept(nil), rep.ArchiveKept...)
		sort.SliceStable(kept, func(i, j int) bool {
			if kept[i].ArchiveID == kept[j].ArchiveID {
				return kept[i].Path < kept[j].Path
			}
			return kept[i].ArchiveID < kept[j].ArchiveID
		})
		for _, e := range kept {
			fmt.Fprintf(c.stdout, "  %s\t%s\t%s\n", e.ArchiveID, e.Path, e.Reason)
		}
	}
	if len(rep.Skipped) > 0 {
		fmt.Fprintln(c.stdout, "\nskipped:")
		for _, s := range rep.Skipped {
			fmt.Fprintf(c.stdout, "  %s\t%s\t%s\n", s.StationID, s.TaskID, s.Reason)
		}
	}
	for _, e := range rep.Errors {
		fmt.Fprintln(c.stderr, "veriproc: retention error: "+e)
	}
}

func printRetentionHelp(w io.Writer) {
	fmt.Fprint(w, `veriproc retention — run configured retention policies.

Usage:
  veriproc retention run [--dry-run] [--station STATION_ID] [--force]

Runs one immediate retention sweep through POST /api/v1/maintenance/retention.
Without --dry-run the command previews planned work and asks for confirmation
unless --force is supplied. --station restricts the sweep to that station's
working-root tasks and skips orphan-root and rolling-archive scopes.

Options:
  --dry-run        report planned cleanup without DB/filesystem mutation
  --station ID     restrict the sweep to one destination station
  --force          skip the interactive confirmation prompt
`)
}

var _ = strings.TrimSpace
