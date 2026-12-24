package api

import (
	"net/http"

	"mlbb-draft/internal/draft"
	"mlbb-draft/internal/herosource"
)

// cmdSwapSides implements POST /api/teams/swap-sides.
// Body: {"moveScores":true,"movePlayers":true} (both default to true).
func (s *Server) cmdSwapSides(w http.ResponseWriter, r *http.Request) {
	req := struct {
		MoveScores  *bool `json:"moveScores"`
		MovePlayers *bool `json:"movePlayers"`
	}{}
	if r.ContentLength != 0 && !readJSON(w, r, &req) {
		return
	}
	moveScores := req.MoveScores == nil || *req.MoveScores
	movePlayers := req.MovePlayers == nil || *req.MovePlayers
	rev, err := s.svc.TeamsSwap(moveScores, movePlayers)
	if err != nil {
		writeServiceError(w, err, s.log)
		return
	}
	msg := "Sides swapped"
	if !moveScores || !movePlayers {
		msg = "Sides swapped (kept " + keptParts(moveScores, movePlayers) + ")"
	}
	s.svc.broadcastSwapToast(rev, msg, true)
	writeJSON(w, http.StatusOK, map[string]any{
		"ok": true, "revision": s.svc.Revision(),
		"blue": s.svc.Read().Blue.Name, "red": s.svc.Read().Red.Name,
	})
}

func keptParts(moveScores, movePlayers bool) string {
	out := ""
	if !moveScores {
		out = "scores on their side"
	}
	if !movePlayers {
		if out != "" {
			out += ", "
		}
		out += "players on their side"
	}
	return out
}

// cmdSwapSidesUndo implements POST /api/teams/swap-sides/undo.
func (s *Server) cmdSwapSidesUndo(w http.ResponseWriter, r *http.Request) {
	rev, err := s.svc.TeamsSwapUndo()
	if err != nil {
		writeServiceError(w, err, s.log)
		return
	}
	s.svc.broadcastSwapToast(rev, "Swap undone", false)
	s.writeOK(w)
}

// cmdNextGame implements POST /api/teams/next-game.
// Body: {"winner":"blue|red|none","swap":true,"increment":true}.
func (s *Server) cmdNextGame(w http.ResponseWriter, r *http.Request) {
	req := struct {
		Winner    string `json:"winner"`
		Swap      *bool  `json:"swap"`
		Increment *bool  `json:"increment"`
	}{}
	if !readJSON(w, r, &req) {
		return
	}
	switch req.Winner {
	case "", draft.SideBlue, draft.SideRed, "none", "no-result", "noresult", "draw":
	default:
		writeError(w, http.StatusBadRequest, "BAD_REQUEST", "winner must be blue, red or none")
		return
	}
	swap := req.Swap == nil || *req.Swap
	increment := req.Increment == nil || *req.Increment
	rev, err := s.svc.TeamsNextGame(req.Winner, swap, increment)
	if err != nil {
		writeServiceError(w, err, s.log)
		return
	}
	if swap {
		s.svc.broadcastSwapToast(rev, "Next game ready", true)
	}
	s.writeOK(w)
}

// cmdStartHeroSync implements POST /api/heroes/sync. It returns the job id.
func (s *Server) cmdStartHeroSync(w http.ResponseWriter, r *http.Request) {
	req := HeroSyncRequest{}
	if r.ContentLength != 0 {
		if !readJSON(w, r, &req) {
			return
		}
	}
	if req.Source == "" {
		req.Source = herosource.KindOfficial
		if !s.svc.sources.OfficialConfigured() {
			req.Source = herosource.KindFandom
		}
	}
	if req.Source != herosource.KindOfficial && req.Source != herosource.KindFandom {
		writeError(w, http.StatusBadRequest, "BAD_REQUEST", "source must be official or fandom")
		return
	}
	id, err := s.svc.StartHeroSync(req.Source, req.FetchImages, req.OverwriteEdits)
	if err != nil {
		writeServiceError(w, err, s.log)
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]any{"ok": true, "jobId": id})
}

// cmdHeroCheck implements POST /api/heroes/check (the manual "Check for
// updates" button when a job is not used).
func (s *Server) cmdHeroCheck(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Source herosource.SourceKind `json:"source"`
	}
	if r.ContentLength != 0 {
		if !readJSON(w, r, &req) {
			return
		}
	}
	kind := req.Source
	if kind == "" {
		kind = herosource.KindOfficial
		if !s.svc.sources.OfficialConfigured() {
			kind = herosource.KindFandom
		}
	}
	diff, err := s.svc.CheckHeroes(r.Context(), kind)
	if err != nil {
		writeServiceError(w, err, s.log)
		return
	}
	s.svc.storeDiff(diff)
	n, u, un, l := diff.Counts()
	writeJSON(w, http.StatusOK, map[string]any{
		"ok": true, "diff": diff,
		"counts": map[string]int{"new": n, "updated": u, "unchanged": un, "localOnly": l},
	})
}

// handleHeroImport implements POST /api/heroes/import (import selected rows
// from a previously computed diff).
func (s *Server) handleHeroImport(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Source         herosource.SourceKind `json:"source"`
		Only           []string              `json:"only"`
		OverwriteEdits bool                  `json:"overwriteEdits"`
		FetchImages    *bool                 `json:"fetchImages"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	kind := req.Source
	if kind == "" {
		kind = herosource.KindOfficial
		if !s.svc.sources.OfficialConfigured() {
			kind = herosource.KindFandom
		}
	}
	diff, ok := s.svc.HeroDiffFor(kind)
	if !ok {
		writeError(w, http.StatusConflict, "CHECK_REQUIRED", "run a hero check first")
		return
	}
	fetch := true
	if req.FetchImages != nil {
		fetch = *req.FetchImages
	}
	res, err := s.svc.ApplyHeroDiff(diff, req.Only, req.OverwriteEdits, fetch, true)
	if err != nil {
		writeServiceError(w, err, s.log)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "result": res, "revision": s.svc.Revision()})
}

// handleJob implements GET /api/jobs/{id}.
func (s *Server) handleJob(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	j, ok := s.svc.Jobs().Get(id)
	if !ok {
		writeError(w, http.StatusNotFound, "NOT_FOUND", "unknown job")
		return
	}
	writeJSON(w, http.StatusOK, j)
}

// handleAssetsStats implements GET /api/assets/stats.
func (s *Server) handleAssetsStats(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"stats":   s.svc.AssetStats(),
		"encoder": s.svc.EncoderName(),
	})
}

// handleOptimize implements POST /api/assets/optimize?dryRun=1.
func (s *Server) handleOptimize(w http.ResponseWriter, r *http.Request) {
	dry := r.URL.Query().Get("dryRun") == "1" || r.URL.Query().Get("dryRun") == "true"
	res, err := s.svc.Optimize(r.Context(), dry)
	if err != nil {
		writeServiceError(w, err, s.log)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "result": res, "revision": s.svc.Revision()})
}

// handleHeroesAvailable implements GET /api/heroes/check for the admin badge.
func (s *Server) handleHeroesAvailable(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"heroesAvailable": s.svc.HeroAvailability()})
}
