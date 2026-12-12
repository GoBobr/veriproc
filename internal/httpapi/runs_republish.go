package httpapi

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/gobobr/veriproc/internal/auth"
	"github.com/gobobr/veriproc/internal/httpapi/apierr"
	"github.com/gobobr/veriproc/internal/runs"
)

type republishRequestWire struct {
	PublicationIDs []string `json:"publication_ids"`
	OnExisting     string   `json:"on_existing"`
	Force          bool     `json:"force"`
	Reason         string   `json:"reason"`
	Actor          string   `json:"actor"`
	Operator       string   `json:"operator"`
}

type republishedPublicationWire struct {
	PublicationID string     `json:"publication_id"`
	State         string     `json:"state"`
	OnExisting    string     `json:"on_existing"`
	AttemptCount  int        `json:"attempt_count"`
	RequestedAt   *time.Time `json:"requested_at,omitempty"`
	RequestedBy   string     `json:"requested_by,omitempty"`
	RequestReason string     `json:"request_reason,omitempty"`
	RequestForce  bool       `json:"request_force,omitempty"`
}

// republish enqueues publication work and returns 202 without waiting for
// filesystem effects or claiming completion.
func (h *runHandler) republish(w http.ResponseWriter, r *http.Request) {
	var body republishRequestWire
	if r.Body != nil {
		dec := json.NewDecoder(r.Body)
		dec.DisallowUnknownFields()
		if err := dec.Decode(&body); err != nil && !errors.Is(err, io.EOF) {
			apierr.Write(w, r, http.StatusBadRequest, apierr.CodeInvalidRequest, err.Error())
			return
		}
	}
	actor := strings.TrimSpace(body.Actor)
	if actor == "" {
		actor = strings.TrimSpace(body.Operator)
	}
	if p := auth.PrincipalFromContext(r.Context()); p != nil && p.Subject != "" {
		actor = p.Subject
	}
	out, err := h.svc.Republish(r.Context(), r.PathValue("run_id"), runs.RepublishRequest{
		PublicationIDs: body.PublicationIDs,
		OnExisting:     body.OnExisting,
		Actor:          actor,
		Reason:         body.Reason,
		Force:          body.Force,
	})
	if err != nil {
		writeRunErr(w, r, err)
		return
	}
	run, err := h.svc.GetRun(r.Context(), out.Run.RunID)
	if err != nil {
		writeRunErr(w, r, err)
		return
	}
	pubs := make([]republishedPublicationWire, 0, len(out.Publications))
	for _, p := range out.Publications {
		pubs = append(pubs, republishedPublicationWire{
			PublicationID: p.PublicationID,
			State:         p.State,
			OnExisting:    p.OnExisting,
			AttemptCount:  p.AttemptCount,
		})
	}
	resp := map[string]any{
		"run_id":             run.RunID,
		"run_ref":            runRef(run.TaskID, run.RetryIndex),
		"task_id":            run.TaskID,
		"state":              publicState(run.State),
		"internal_state":     run.State,
		"finalization_stage": run.FinalizationStage,
		"failure_stage":      run.FailureStage,
		"accepted":           true,
		"publications":       pubs,
	}
	writeJSON(w, http.StatusAccepted, resp)
}
