package httpapi

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"github.com/gobobr/veriproc/internal/httpapi/apierr"
	"github.com/gobobr/veriproc/internal/retention"
)

type retentionHandler struct {
	svc *retention.Service
}

type retentionRequest struct {
	DryRun    bool   `json:"dry_run,omitempty"`
	StationID string `json:"station_id,omitempty"`
}

func (h *retentionHandler) run(w http.ResponseWriter, r *http.Request) {
	var req retentionRequest
	if r.Body != nil {
		defer r.Body.Close()
		dec := json.NewDecoder(r.Body)
		dec.DisallowUnknownFields()
		if err := dec.Decode(&req); err != nil && !errors.Is(err, io.EOF) {
			apierr.Write(w, r, http.StatusBadRequest, apierr.CodeInvalidRequest, "malformed JSON: "+err.Error())
			return
		}
	}
	rep, err := h.svc.RunNow(r.Context(), retention.RunOptions{
		DryRun:    req.DryRun,
		StationID: req.StationID,
	})
	if err != nil {
		if errors.Is(err, retention.ErrInfrastructure) {
			apierr.Write(w, r, http.StatusServiceUnavailable, apierr.CodeDependencyUnavailable, err.Error())
			return
		}
		apierr.Write(w, r, http.StatusInternalServerError, apierr.CodeInternal, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, rep)
}
